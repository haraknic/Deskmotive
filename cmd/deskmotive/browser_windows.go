//go:build windows

package main

import "golang.org/x/sys/windows"

// openBrowser opens url in the default browser through the shell, the way
// ordinary Windows apps do. Spawning rundll32 for this instead looks like a
// "living off the land" trick and trips Defender's behaviour heuristics.
func openBrowser(url string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}
