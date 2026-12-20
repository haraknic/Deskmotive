//go:build !windows

package update

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// DetectKind: an AppImage knows its own path; anything else (tarball,
// package manager, go run) updates by hand.
func DetectKind() Kind {
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" && os.Getenv("APPIMAGE") != "" {
		return KindAppImage
	}
	return KindManual
}

func applyPlatform(kind Kind, path string) (func() error, error) {
	if kind != KindAppImage {
		return nil, errNoSelfInstall
	}
	target := os.Getenv("APPIMAGE")
	if target == "" {
		return nil, errNoSelfInstall
	}
	if err := ReplaceExecutable(target, path); err != nil {
		return nil, fmt.Errorf("replacing %s: %w", target, err)
	}
	return func() error {
		cmd := exec.Command(target, os.Args[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Start()
	}, nil
}
