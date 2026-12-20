package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]Version{
		"1.2.3":        {1, 2, 3, ""},
		"v0.10.0":      {0, 10, 0, ""},
		"2.0.0-rc.1":   {2, 0, 0, "rc.1"},
		"1.0.0+build7": {1, 0, 0, ""},
	} {
		got, err := ParseVersion(in)
		if err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "dev", "1.2", "1.2.3.4", "01.2.3", "1.2.x", "1.2.3-"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q) accepted", bad)
		}
	}
}

func TestVersionOrder(t *testing.T) {
	// Each version must sort before the next (SemVer 2.0 precedence).
	order := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "2.0.0"}
	for i := 1; i < len(order); i++ {
		a, _ := ParseVersion(order[i-1])
		b, _ := ParseVersion(order[i])
		if !a.Less(b) || b.Less(a) {
			t.Errorf("want %s < %s", order[i-1], order[i])
		}
	}
	v, _ := ParseVersion("1.2.3")
	if v.Less(v) {
		t.Error("a version is not less than itself")
	}
}

// fakeGitHub serves a latest release with the given assets.
type fakeGitHub struct {
	*httptest.Server
	tag        string
	files      map[string][]byte
	sums       string
	prerelease bool
	foreignURL bool
	downloads  atomic.Int32
	apiCalls   atomic.Int32
}

func newFakeGitHub(t *testing.T, tag string, files map[string][]byte) *fakeGitHub {
	f := &fakeGitHub{tag: tag, files: files}
	var sums strings.Builder
	for name, b := range files {
		h := sha256.Sum256(b)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}
	f.sums = sums.String()
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/haraknic/Deskmotive/releases/latest":
			f.apiCalls.Add(1)
			if !strings.HasPrefix(r.Header.Get("User-Agent"), "Deskmotive/") {
				http.Error(w, "no UA", 400)
				return
			}
			type asset struct {
				Name string `json:"name"`
				URL  string `json:"browser_download_url"`
			}
			base := f.URL + "/dl/" + f.tag + "/"
			if f.foreignURL {
				base = "https://evil.example/"
			}
			assets := []asset{{SumsAsset, f.URL + "/dl/" + f.tag + "/" + SumsAsset}}
			for name := range f.files {
				assets = append(assets, asset{name, base + name})
			}
			json.NewEncoder(w).Encode(map[string]any{
				"tag_name": f.tag, "html_url": f.URL + "/notes", "prerelease": f.prerelease, "assets": assets,
			})
		case strings.HasSuffix(r.URL.Path, "/"+SumsAsset):
			fmt.Fprint(w, f.sums)
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			f.downloads.Add(1)
			b, ok := f.files[filepath.Base(r.URL.Path)]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func newTestUpdater(t *testing.T, gh *fakeGitHub, current string, kind Kind) (*Updater, *[]string) {
	var applied []string
	u := New(Config{
		Current: current, API: gh.URL, Prefix: gh.URL + "/dl/", Dir: t.TempDir(), Kind: kind,
		Logf: t.Logf,
		Apply: func(k Kind, path string) (func() error, error) {
			applied = append(applied, path)
			return nil, nil
		},
	})
	return u, &applied
}

var payload = []byte("new deskmotive build")

func TestDownloadsVerifiesAndApplies(t *testing.T) {
	gh := newFakeGitHub(t, "v0.2.0", map[string][]byte{"Deskmotive-windows-amd64.exe": payload, "Deskmotive-x86_64.AppImage": []byte("other")})
	u, applied := newTestUpdater(t, gh, "0.1.1", KindPortable)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := u.Status()
	if st.State != StateReady || !st.CanApply || st.Latest != "0.2.0" || st.NotesURL == "" || st.Progress != 1 {
		t.Fatalf("status = %+v", st)
	}
	got, err := os.ReadFile(u.file)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded %q, %v", got, err)
	}
	// A second check reuses the verified file instead of downloading again.
	before := gh.downloads.Load()
	u.Check(context.Background())
	if gh.downloads.Load() != before {
		t.Fatal("verified download was fetched again")
	}
	if _, err := u.Apply(); err != nil {
		t.Fatal(err)
	}
	if len(*applied) != 1 || filepath.Base((*applied)[0]) != "Deskmotive-windows-amd64.exe" {
		t.Fatalf("applied %v", *applied)
	}
	if u.Status().State != StateInstalling {
		t.Fatalf("state after apply = %s", u.Status().State)
	}
}

func TestUpToDate(t *testing.T) {
	gh := newFakeGitHub(t, "v0.2.0", map[string][]byte{"Deskmotive-windows-amd64.exe": payload})
	u, _ := newTestUpdater(t, gh, "0.2.0", KindPortable)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.State != StateUpToDate || st.CanApply {
		t.Fatalf("status = %+v", st)
	}
	if gh.downloads.Load() != 0 {
		t.Fatal("downloaded although up to date")
	}
	if _, err := u.Apply(); err == nil {
		t.Fatal("Apply without a ready update should fail")
	}
}

func TestChecksumMismatchIsRejected(t *testing.T) {
	gh := newFakeGitHub(t, "v0.2.0", map[string][]byte{"Deskmotive-windows-amd64.exe": payload})
	gh.sums = strings.Repeat("0", 64) + "  Deskmotive-windows-amd64.exe\n"
	u, _ := newTestUpdater(t, gh, "0.1.1", KindPortable)
	if err := u.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
	if st := u.Status(); st.State != StateError || st.CanApply {
		t.Fatalf("status = %+v", st)
	}
	left, _ := filepath.Glob(filepath.Join(u.cfg.Dir, "*", "*"))
	if len(left) != 0 {
		t.Fatalf("rejected download left files behind: %v", left)
	}
}

func TestForeignDownloadURLIsRefused(t *testing.T) {
	gh := newFakeGitHub(t, "v0.2.0", map[string][]byte{"Deskmotive-windows-amd64.exe": payload})
	gh.foreignURL = true
	u, _ := newTestUpdater(t, gh, "0.1.1", KindPortable)
	if err := u.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("err = %v, want refusal", err)
	}
}

func TestManualInstallOnlyAnnounces(t *testing.T) {
	gh := newFakeGitHub(t, "v0.2.0", map[string][]byte{"Deskmotive-windows-amd64.exe": payload})
	u, _ := newTestUpdater(t, gh, "0.1.1", KindManual)
	u.Check(context.Background())
	if st := u.Status(); st.State != StateAvailable || st.CanApply || st.Latest != "0.2.0" {
		t.Fatalf("status = %+v", st)
	}
	if gh.downloads.Load() != 0 {
		t.Fatal("manual installs must not download")
	}
}

func TestPrereleaseAndDevBuilds(t *testing.T) {
	gh := newFakeGitHub(t, "v0.3.0-rc.1", map[string][]byte{"Deskmotive-windows-amd64.exe": payload})
	gh.prerelease = true
	u, _ := newTestUpdater(t, gh, "0.2.0", KindPortable)
	if err := u.Check(context.Background()); err == nil {
		t.Fatal("pre-releases must not be offered")
	}
	dev, _ := newTestUpdater(t, gh, "dev", KindPortable)
	if dev.Status().State != StateDisabled {
		t.Fatal("dev builds must not update")
	}
	calls := gh.apiCalls.Load()
	dev.Check(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	dev.Run(ctx)
	if gh.apiCalls.Load() != calls {
		t.Fatal("a dev build contacted GitHub")
	}
}

func TestReplaceExecutable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Deskmotive.exe")
	src := filepath.Join(dir, "new.exe")
	os.WriteFile(target, []byte("old"), 0o755)
	os.WriteFile(src, []byte("new"), 0o644)
	if err := ReplaceExecutable(target, src); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("target = %q", b)
	}
	if b, _ := os.ReadFile(target + ".old"); string(b) != "old" {
		t.Fatalf("backup = %q", b)
	}
	// A missing source leaves the original untouched.
	if err := ReplaceExecutable(target, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing source accepted")
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("failed replace damaged the target: %q", b)
	}
}

func TestResumeIsUsedOnce(t *testing.T) {
	dir := t.TempDir()
	if err := SaveResume(dir, Resume{Code: "123456", Display: 1, Mode: "game"}); err != nil {
		t.Fatal(err)
	}
	r, ok := LoadResume(dir, time.Minute)
	if !ok || r.Code != "123456" || r.Display != 1 || r.Mode != "game" {
		t.Fatalf("resume = %+v, %v", r, ok)
	}
	if _, ok := LoadResume(dir, time.Minute); ok {
		t.Fatal("resume record must be consumed")
	}
	SaveResume(dir, Resume{Code: "1"})
	if _, ok := LoadResume(dir, -time.Second); ok {
		t.Fatal("an expired resume record was used")
	}
}

func TestParseSums(t *testing.T) {
	h := strings.Repeat("ab", 32)
	m, err := parseSums(strings.NewReader(h + "  a.exe\n" + strings.ToUpper(h) + " *b.AppImage\ngarbage\n"))
	if err != nil || m["a.exe"] != h || m["b.AppImage"] != h {
		t.Fatalf("sums = %v, %v", m, err)
	}
	if _, err := parseSums(strings.NewReader("nothing here")); err == nil {
		t.Fatal("empty checksum file accepted")
	}
}
