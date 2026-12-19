//go:build !linux && !windows

package video

import "os/exec"

func setPdeathsig(*exec.Cmd) {}
