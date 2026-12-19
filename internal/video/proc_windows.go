//go:build windows

package video

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

var (
	jobOnce sync.Once
	job     windows.Handle
)

// bindToParent puts the encoder in a job object that Windows closes, and so
// kills, the moment Deskmotive exits for any reason: crash, Task Manager, or
// an update restart. Without it, FFmpeg would keep encoding on its own.
func bindToParent(cmd *exec.Cmd) {
	jobOnce.Do(func() {
		h, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			windows.CloseHandle(h)
			return
		}
		job = h // intentionally never closed: closing it kills the encoders
	})
	if job == 0 || cmd.Process == nil {
		return
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(p)
	windows.AssignProcessToJobObject(job, p)
}

// Encoders lists the Windows encoders, in the order "auto" tries them.
func Encoders() []Encoder {
	return []Encoder{
		{"amf", "AMD AMF", amfEncoder},
		{"nvenc", "NVIDIA NVENC", nvencEncoder},
		{"qsv", "Intel Quick Sync", qsvEncoder},
		{"x264", "x264 (CPU)", x264Encoder},
		{"mf", "Media Foundation", mfEncoder},
	}
}
