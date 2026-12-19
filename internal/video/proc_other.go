//go:build !windows

package video

import "os/exec"

func prepareCmd(cmd *exec.Cmd) { setPdeathsig(cmd) }

func bindToParent(*exec.Cmd) {}

// Encoders lists the Linux encoders, in the order "auto" tries them.
func Encoders() []Encoder {
	return []Encoder{
		{"vaapi", "VA-API", vaapiEncoder},
		{"nvenc", "NVIDIA NVENC", nvencEncoder},
		{"x264", "x264 (CPU)", x264Encoder},
	}
}
