package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Kind is how this copy of Deskmotive was installed, which decides what to
// download and how to apply it.
type Kind string

const (
	KindInstaller Kind = "installer" // Windows, installed with the setup program
	KindPortable  Kind = "portable"  // Windows, a loose .exe
	KindAppImage  Kind = "appimage"  // Linux AppImage
	KindManual    Kind = "manual"    // anything else: announce, don't install
)

// Asset returns the release file a kind updates from ("" for manual).
func (k Kind) Asset() string {
	switch k {
	case KindInstaller:
		return "Deskmotive-Setup-windows-amd64.exe"
	case KindPortable:
		return "Deskmotive-windows-amd64.exe"
	case KindAppImage:
		return "Deskmotive-x86_64.AppImage"
	}
	return ""
}

// SumsAsset is the checksum file every release carries.
const SumsAsset = "SHA256SUMS.txt"

// State of the updater, as shown on the dashboard.
type State string

const (
	StateDisabled    State = "disabled"
	StateIdle        State = "idle"
	StateChecking    State = "checking"
	StateUpToDate    State = "up-to-date"
	StateAvailable   State = "available" // newer release, but cannot self-install (manual)
	StateDownloading State = "downloading"
	StateReady       State = "ready"
	StateInstalling  State = "installing"
	StateError       State = "error"
)

// Status is a snapshot for the dashboard.
type Status struct {
	State     State     `json:"state"`
	Current   string    `json:"current"`
	Latest    string    `json:"latest,omitempty"`
	NotesURL  string    `json:"notesUrl,omitempty"`
	Progress  float64   `json:"progress"` // 0..1 while downloading
	Error     string    `json:"error,omitempty"`
	Kind      Kind      `json:"kind"`
	CanApply  bool      `json:"canApply"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
}

// Config for an Updater. Zero values get production defaults.
type Config struct {
	Current  string // this build's version
	Repo     string // owner/name
	API      string // GitHub API base URL
	Prefix   string // downloads must start with this
	Dir      string // where verified downloads are kept
	Interval time.Duration
	Kind     Kind // detected when empty
	Client   *http.Client
	Logf     func(format string, args ...any)
	// Apply installs a verified file; replaced in tests.
	Apply func(kind Kind, path string) (relaunch func() error, err error)
	// MaxSize caps a download.
	MaxSize int64
}

// Updater checks for, downloads and applies new releases.
type Updater struct {
	cfg     Config
	current Version
	trigger chan struct{}

	mu     sync.Mutex
	status Status
	file   string // verified download, when ready
}

// New creates an updater. Development builds ("dev") never update.
func New(cfg Config) *Updater {
	if cfg.Repo == "" {
		cfg.Repo = "haraknic/Deskmotive"
	}
	if cfg.API == "" {
		// Test hook: point a build at a fake release server.
		cfg.API = os.Getenv("DESKMOTIVE_UPDATE_API")
		cfg.Prefix = os.Getenv("DESKMOTIVE_UPDATE_PREFIX")
	}
	if cfg.API == "" {
		cfg.API = "https://api.github.com"
		cfg.Prefix = ""
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "https://github.com/" + cfg.Repo + "/releases/download/"
	}
	if cfg.Interval == 0 {
		cfg.Interval = 6 * time.Hour
	}
	if cfg.Kind == "" {
		cfg.Kind = DetectKind()
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 10 * time.Minute}
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.Apply == nil {
		cfg.Apply = applyPlatform
	}
	if cfg.MaxSize == 0 {
		cfg.MaxSize = 512 << 20
	}
	u := &Updater{cfg: cfg, trigger: make(chan struct{}, 1)}
	u.status = Status{State: StateIdle, Current: cfg.Current, Kind: cfg.Kind}
	v, err := ParseVersion(cfg.Current)
	if err != nil {
		u.status.State = StateDisabled // "dev" and other non-release builds
		return u
	}
	u.current = v
	return u
}

// Status returns the current state.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

func (u *Updater) set(f func(*Status)) {
	u.mu.Lock()
	f(&u.status)
	u.mu.Unlock()
}

// CheckNow asks Run to check immediately.
func (u *Updater) CheckNow() {
	select {
	case u.trigger <- struct{}{}:
	default:
	}
}

// Run checks at start and then every Interval until ctx ends.
func (u *Updater) Run(ctx context.Context) {
	if u.Status().State == StateDisabled {
		return
	}
	// Let start-up settle (and avoid a request when someone just runs
	// --version or a test).
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
	case <-u.trigger:
	}
	for {
		if err := u.Check(ctx); err != nil && ctx.Err() == nil {
			u.cfg.Logf("update check: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(u.cfg.Interval):
		case <-u.trigger:
		}
	}
}

type release struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// Check looks for a newer release and, when this copy can update itself,
// downloads and verifies it in the background of the caller.
func (u *Updater) Check(ctx context.Context) error {
	st := u.Status()
	switch st.State {
	case StateDisabled, StateInstalling, StateDownloading:
		return nil
	}
	u.set(func(s *Status) { s.State, s.Error = StateChecking, "" })
	rel, err := u.latest(ctx)
	now := time.Now()
	if err != nil {
		u.set(func(s *Status) { s.State, s.Error, s.CheckedAt = StateError, err.Error(), now })
		return err
	}
	latest, err := ParseVersion(rel.TagName)
	if err != nil {
		u.set(func(s *Status) { s.State, s.Error, s.CheckedAt = StateError, "latest release has no version tag", now })
		return err
	}
	if !u.current.Less(latest) {
		u.set(func(s *Status) {
			s.State, s.Latest, s.NotesURL, s.CheckedAt, s.CanApply = StateUpToDate, latest.String(), rel.HTMLURL, now, false
		})
		return nil
	}
	u.set(func(s *Status) { s.Latest, s.NotesURL, s.CheckedAt = latest.String(), rel.HTMLURL, now })
	asset := u.cfg.Kind.Asset()
	if asset == "" {
		u.set(func(s *Status) { s.State = StateAvailable })
		u.cfg.Logf("Deskmotive %s is available: %s", latest, rel.HTMLURL)
		return nil
	}
	path, err := u.download(ctx, rel, latest, asset)
	if err != nil {
		u.set(func(s *Status) { s.State, s.Error, s.Progress = StateError, err.Error(), 0 })
		return err
	}
	u.mu.Lock()
	u.file = path
	u.status.State, u.status.Progress, u.status.CanApply = StateReady, 1, true
	u.mu.Unlock()
	u.cfg.Logf("Deskmotive %s downloaded and verified; install it from the dashboard", latest)
	return nil
}

func (u *Updater) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Deskmotive/"+u.cfg.Current)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := u.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return resp, nil
}

func (u *Updater) latest(ctx context.Context) (*release, error) {
	resp, err := u.get(ctx, u.cfg.API+"/repos/"+u.cfg.Repo+"/releases/latest")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var rel release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("reading release: %w", err)
	}
	if rel.Draft || rel.Prerelease {
		return nil, errors.New("latest release is a draft or pre-release")
	}
	return &rel, nil
}

func (u *Updater) assetURL(rel *release, name string) (string, error) {
	for _, a := range rel.Assets {
		if a.Name == name {
			if !strings.HasPrefix(a.URL, u.cfg.Prefix) {
				return "", fmt.Errorf("refusing to download %s from %s", name, a.URL)
			}
			return a.URL, nil
		}
	}
	return "", fmt.Errorf("release has no %s", name)
}

// download fetches asset into Dir/<version>/, verifying its SHA-256 against
// the release's checksum file. A verified copy already on disk is reused.
func (u *Updater) download(ctx context.Context, rel *release, v Version, asset string) (string, error) {
	sumsURL, err := u.assetURL(rel, SumsAsset)
	if err != nil {
		return "", err
	}
	url, err := u.assetURL(rel, asset)
	if err != nil {
		return "", err
	}
	resp, err := u.get(ctx, sumsURL)
	if err != nil {
		return "", err
	}
	sums, err := parseSums(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		return "", err
	}
	want, ok := sums[asset]
	if !ok {
		return "", fmt.Errorf("%s has no checksum for %s", SumsAsset, asset)
	}

	dir := filepath.Join(u.cfg.Dir, v.String())
	final := filepath.Join(dir, asset)
	if got, err := fileSHA256(final); err == nil && got == want {
		return final, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	u.set(func(s *Status) { s.State, s.Progress = StateDownloading, 0 })
	resp, err = u.get(ctx, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength > u.cfg.MaxSize {
		return "", fmt.Errorf("%s is too large (%d bytes)", asset, resp.ContentLength)
	}
	part := final + ".part"
	out, err := os.Create(part)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	pw := &progressWriter{total: resp.ContentLength, report: func(p float64) {
		u.set(func(s *Status) { s.Progress = p })
	}}
	n, err := io.Copy(io.MultiWriter(out, h, pw), io.LimitReader(resp.Body, u.cfg.MaxSize+1))
	cerr := out.Close()
	if err == nil {
		err = cerr
	}
	if err == nil && n > u.cfg.MaxSize {
		err = fmt.Errorf("%s exceeds %d bytes", asset, u.cfg.MaxSize)
	}
	if err == nil {
		if got := hex.EncodeToString(h.Sum(nil)); got != want {
			err = fmt.Errorf("checksum mismatch for %s: the download was corrupted or tampered with", asset)
		}
	}
	if err != nil {
		os.Remove(part)
		return "", err
	}
	if err := os.Rename(part, final); err != nil {
		return "", err
	}
	if u.cfg.Kind == KindAppImage {
		os.Chmod(final, 0o755)
	}
	return final, nil
}

type progressWriter struct {
	total, done int64
	last        time.Time
	report      func(float64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.total > 0 && time.Since(p.last) > 200*time.Millisecond {
		p.last = time.Now()
		p.report(float64(p.done) / float64(p.total))
	}
	return len(b), nil
}

// parseSums reads "sha256  filename" lines (sha256sum format).
func parseSums(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 || len(f[0]) != 64 {
			continue
		}
		out[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
	}
	if len(out) == 0 {
		return nil, errors.New("checksum file is empty or malformed")
	}
	return out, sc.Err()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Apply installs the downloaded update. On success Deskmotive must shut
// down; relaunch (when not nil) starts the new version once the old one has
// released its ports.
func (u *Updater) Apply() (relaunch func() error, err error) {
	u.mu.Lock()
	if u.status.State != StateReady || u.file == "" {
		u.mu.Unlock()
		return nil, errors.New("no update is ready to install")
	}
	file := u.file
	u.status.State = StateInstalling
	u.mu.Unlock()

	// Never install a file that changed on disk after it was verified.
	if _, err := os.Stat(file); err != nil {
		u.set(func(s *Status) { s.State, s.Error = StateError, "the downloaded update disappeared" })
		return nil, err
	}
	relaunch, err = u.cfg.Apply(u.cfg.Kind, file)
	if err != nil {
		u.set(func(s *Status) { s.State, s.Error = StateReady, err.Error() })
		return nil, err
	}
	return relaunch, nil
}
