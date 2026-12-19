//go:build linux

package video

import (
	"os/exec"
	"syscall"
)

// setPdeathsig makes the kernel kill the encoder if Deskmotive dies.
func setPdeathsig(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
