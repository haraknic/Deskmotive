package update

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// CacheDir is where downloads and the resume file live.
func CacheDir() string {
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "Deskmotive")
	}
	return filepath.Join(os.TempDir(), "Deskmotive")
}

// ReplaceExecutable swaps target for src: target moves aside to
// target.old (allowed even while it runs, on Windows too) and a copy of src
// takes its place. On any failure the original is put back.
func ReplaceExecutable(target, src string) error {
	old := target + ".old"
	tmp := target + ".new"
	os.Remove(old)
	os.Remove(tmp)
	if err := copyFile(src, tmp, 0o755); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(target, old); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Rename(old, target)
		os.Remove(tmp)
		return err
	}
	return nil
}

// CleanupOld removes the previous version left behind by ReplaceExecutable.
func CleanupOld() {
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
		if app := os.Getenv("APPIMAGE"); app != "" {
			os.Remove(app + ".old")
		}
	}
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Resume carries the session across an update restart, so viewers
// reconnect with the same pairing code to the same display.
type Resume struct {
	Code    string    `json:"code"`
	Display int       `json:"display"`
	Mode    string    `json:"mode"`
	At      time.Time `json:"at"`
}

func resumePath(dir string) string { return filepath.Join(dir, "resume.json") }

// SaveResume records r for the next start.
func SaveResume(dir string, r Resume) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	r.At = time.Now()
	b, _ := json.Marshal(r)
	return os.WriteFile(resumePath(dir), b, 0o600)
}

// LoadResume returns a resume record younger than maxAge and deletes it,
// so it is used at most once.
func LoadResume(dir string, maxAge time.Duration) (Resume, bool) {
	p := resumePath(dir)
	b, err := os.ReadFile(p)
	if err != nil {
		return Resume{}, false
	}
	os.Remove(p)
	var r Resume
	if json.Unmarshal(b, &r) != nil || time.Since(r.At) > maxAge || r.At.After(time.Now().Add(time.Minute)) {
		return Resume{}, false
	}
	return r, true
}

var errNoSelfInstall = errors.New("this copy of Deskmotive cannot update itself; download the new version from the release page")
