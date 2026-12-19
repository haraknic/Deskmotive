package video

import (
	"fmt"
	"runtime"
)

func autoOrder(all []Encoder, cpus int) []Encoder {
	if cpus < 8 {
		return all
	}
	out := make([]Encoder, 0, len(all))
	for _, e := range all {
		if e.ID == "x264" {
			out = append(out, e)
		}
	}
	for _, e := range all {
		if e.ID != "x264" {
			out = append(out, e)
		}
	}
	return out
}

// Encoder is one H.264 encoder FFmpeg can drive.
type Encoder struct {
	ID    string // flag value: amf, nvenc, qsv, x264, mf, vaapi
	Label string
	Args  func(Spec) []string
}

// rate: constant bitrate with a buffer of about two frames, which keeps
// frame sizes even so no frame waits on the network behind a giant one.
func rate(s Spec) []string {
	b := fmt.Sprintf("%dk", s.BitrateKbps)
	buf := fmt.Sprintf("%dk", max(s.BitrateKbps*2/max(s.FPS, 1), 200))
	return []string{"-b:v", b, "-maxrate", b, "-bufsize", buf}
}

func gop(s Spec) []string {
	g := fmt.Sprint(GOP(s.FPS))
	return []string{"-g", g, "-keyint_min", g, "-bf", "0"}
}

func join(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// Every encoder runs with B-frames off, no look-ahead, the shallowest queue
// it supports and the Constrained Baseline profile, which every browser's
// WebRTC H.264 decoder accepts. The settings below were tuned against
// measurements (see TestEncodeOnlyLatency): for AMF, "-latency 1" and no
// pre-analysis took 120 fps encode from an unstable 76 ms to a steady 11 ms.

func amfEncoder(s Spec) []string {
	g := fmt.Sprint(GOP(s.FPS))
	return join([]string{
		"-c:v", "h264_amf", "-usage", "ultralowlatency", "-quality", "speed",
		"-profile:v", "constrained_baseline", "-rc", "cbr", "-latency", "1",
		"-async_depth", "1", "-header_spacing", g, "-preanalysis", "0",
		"-pa_lookahead_buffer_depth", "0", "-frame_skipping", "0",
	}, rate(s), gop(s))
}

func nvencEncoder(s Spec) []string {
	return join([]string{
		"-c:v", "h264_nvenc", "-preset", "p1", "-tune", "ull",
		"-profile:v", "baseline", "-rc", "cbr", "-zerolatency", "1",
		"-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1",
	}, rate(s), gop(s))
}

func qsvEncoder(s Spec) []string {
	return join([]string{
		"-c:v", "h264_qsv", "-preset", "veryfast", "-profile:v", "baseline",
		"-async_depth", "1", "-low_delay_brc", "1", "-look_ahead", "0",
	}, rate(s), gop(s))
}

func mfEncoder(s Spec) []string {
	return join([]string{
		"-c:v", "h264_mf", "-hw_encoding", "1", "-scenario", "display_remoting",
		"-rate_control", "cbr",
	}, rate(s), gop(s))
}

func x264Encoder(s Spec) []string {
	return join([]string{
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-profile:v", "baseline",
	}, rate(s), gop(s))
}

func vaapiEncoder(s Spec) []string {
	return join([]string{
		"-vaapi_device", "/dev/dri/renderD128", "-vf", "format=nv12,hwupload",
		"-c:v", "h264_vaapi", "-profile:v", "constrained_baseline", "-rc_mode", "CBR",
		"-async_depth", "1",
	}, rate(s), gop(s))
}

// InputArgs read raw NV12 frames from stdin. Colour tags match ToNV12
// (BT.709, limited range) so decoders show the right colours.
func InputArgs(s Spec) []string {
	return []string{
		// No -thread_queue_size here: measured, a 1-frame queue made x264
		// p90 latency 30x worse. Deskmotive drops stale frames itself.
		"-f", "rawvideo", "-pix_fmt", "nv12",
		"-video_size", fmt.Sprintf("%dx%d", s.Width, s.Height),
		"-framerate", fmt.Sprint(s.FPS), "-i", "-",
		"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-color_range", "tv",
	}
}

// AutoHardware is "auto" without the CPU encoder; Game mode switches to it
// when x264 cannot keep up with the screen.
const AutoHardware = "auto-hardware"

// Pick returns the encoders to try for a preference: one specific encoder,
// or all of them for "auto". Auto puts x264 first on CPUs with 8 or more
// threads: measured on a Ryzen 5 4650G it encodes 1080p in ~4 ms against
// ~11 ms for the GPU encoder at 120 fps (~17 ms at 60), for about 3-4 cores.
// Weaker CPUs keep the GPU encoders first.
func Pick(all []Encoder, pref string) []Encoder {
	if pref == "" || pref == "auto" {
		return autoOrder(all, runtime.NumCPU())
	}
	if pref == AutoHardware {
		var hw []Encoder
		for _, e := range all {
			if e.ID != "x264" {
				hw = append(hw, e)
			}
		}
		return hw
	}
	for _, e := range all {
		if e.ID == pref {
			return []Encoder{e}
		}
	}
	return nil
}
