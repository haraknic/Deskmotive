//go:build windows

package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// DetectKind: the installer leaves Uninstall.exe next to Deskmotive.exe.
func DetectKind() Kind {
	exe, err := os.Executable()
	if err != nil {
		return KindManual
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "Uninstall.exe")); err == nil {
		return KindInstaller
	}
	return KindPortable
}

func applyPlatform(kind Kind, path string) (func() error, error) {
	switch kind {
	case KindInstaller:
		// The installer needs administrator rights (Program Files), so
		// Windows shows one UAC prompt. /RELAUNCH starts Deskmotive again,
		// unelevated, once the files are replaced.
		verb, _ := windows.UTF16PtrFromString("runas")
		file, _ := windows.UTF16PtrFromString(path)
		args, _ := windows.UTF16PtrFromString("/S /RELAUNCH")
		dir, _ := windows.UTF16PtrFromString(filepath.Dir(path))
		if err := windows.ShellExecute(0, verb, file, args, dir, windows.SW_SHOWNORMAL); err != nil {
			if errors.Is(err, windows.ERROR_CANCELLED) {
				return nil, errors.New("the update was cancelled at the Windows permission prompt")
			}
			return nil, fmt.Errorf("starting the installer: %w", err)
		}
		return nil, nil
	case KindPortable:
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		if err := ReplaceExecutable(exe, path); err != nil {
			return nil, fmt.Errorf("replacing %s: %w", exe, err)
		}
		return func() error {
			cmd := exec.Command(exe, os.Args[1:]...)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			return cmd.Start()
		}, nil
	}
	return nil, errNoSelfInstall
}
