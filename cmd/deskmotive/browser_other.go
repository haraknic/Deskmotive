//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

// openBrowser opens url in the default browser, best effort.
func openBrowser(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return exec.Command(name, url).Start()
}
