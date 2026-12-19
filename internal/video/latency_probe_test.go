package video

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/haraknic/Deskmotive/internal/capture"
)

// TestLatencyProbe measures capture → encode → RTP → decode latency of the
// real pipelines. It needs a page painting a timestamp strip (24 blocks of
// Date.now() bits, see web/static/selftest.js) in the top-left corner of the
// display under test. Opt in with DESKMOTIVE_LATENCY_TEST=1 and pick the
// display with DESKMOTIVE_LATENCY_DISPLAY (default: last).
func TestLatencyProbe(t *testing.T) {
	if os.Getenv("DESKMOTIVE_LATENCY_TEST") != "1" {
		t.Skip("set DESKMOTIVE_LATENCY_TEST=1 with a timestamp strip on screen")
	}
	ff, err := FindFFmpeg("")
	if err != nil {
		t.Skip(err)
	}
	ds, err := capture.Displays()
	if err != nil {
		t.Skip(err)
	}
	d := ds[len(ds)-1]
	if s := os.Getenv("DESKMOTIVE_LATENCY_DISPLAY"); s != "" {
		i, _ := strconv.Atoi(s)
		d = ds[i]
	}
	fps := 120
	if v := os.Getenv("DESKMOTIVE_FPS"); v != "" {
		fps, _ = strconv.Atoi(v)
	}
	w, h := EvenSize(d.Width, d.Height)
	spec := Spec{FFmpeg: ff, Width: w, Height: h, FPS: fps, BitrateKbps: 30000, Encoder: os.Getenv("DESKMOTIVE_CODEC")}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	capt, err := capture.Open(d.Index)
	if err != nil {
		t.Fatal(err)
	}
	defer capt.Close()
	first := make([]byte, NV12Size(w, h))
	for {
		f, err := capt.Capture()
		if err == nil {
			ToNV12(first, f.Pix, f.Stride, w, h, f.BGRA)
			break
		}
	}
	src, err := Start(ctx, spec, Pick(Encoders(), spec.Encoder), first, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	t.Logf("capture %s → encoder %s @%d fps", capture.Backend(capt), src.Name(), fps)
	go func() {
		interval := time.Second / time.Duration(fps)
		last := time.Now()
		for ctx.Err() == nil {
			if wait := time.Until(last.Add(interval)); wait > 0 {
				time.Sleep(wait)
			}
			f, err := capt.Capture()
			if err != nil {
				continue
			}
			last = time.Now()
			b := src.Buffer()
			ToNV12(b, f.Pix, f.Stride, w, h, f.BGRA)
			src.Submit(b)
		}
	}()

	// Decoder: FFmpeg reading the same RTP stream, every buffer disabled,
	// emitting only the 1536x160 strip as 8-bit gray.
	dec, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := dec.LocalAddr().(*net.UDPAddr).Port
	dec.Close()
	sdp := filepath.Join(t.TempDir(), "probe.sdp")
	os.WriteFile(sdp, []byte(fmt.Sprintf("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=probe\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=video %d RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1\r\n", port)), 0o644)
	cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "file,udp,rtp", "-fflags", "nobuffer", "-flags", "low_delay",
		"-probesize", "32", "-analyzeduration", "0", "-reorder_queue_size", "0", "-max_delay", "0",
		"-threads", "1",
		"-i", sdp, "-vf", "crop=1536:160:0:0,format=gray", "-fps_mode", "passthrough", "-flush_packets", "1", "-f", "rawvideo", "-")
	prepareCmd(cmd)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	bindToParent(cmd)
	defer cmd.Process.Kill()
	time.Sleep(300 * time.Millisecond) // decoder socket up

	fwd, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for p := range src.Packets() {
			fwd.Write(p)
		}
	}()

	const sw = 1536
	frame := make([]byte, sw*160)
	var samples []float64
	last := -1
	frames, unreadable := 0, 0
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := io.ReadFull(out, frame); err != nil {
			t.Fatalf("decoder stopped: %v", err)
		}
		now := time.Now().UnixMilli()
		frames++
		if mk := frame[144*sw+700]; mk < 110 || mk > 200 { // orange marker in gray
			unreadable++
			continue
		}
		v := 0
		for i := 0; i < 24; i++ {
			v <<= 1
			if frame[64*sw+i*64+32] > 128 {
				v |= 1
			}
		}
		if v == last {
			continue
		}
		last = v
		ms := (now % (1 << 24)) - int64(v)
		if ms < 0 {
			ms += 1 << 24
		}
		if ms < 2000 {
			samples = append(samples, float64(ms))
		}
	}
	if len(samples) == 0 {
		t.Fatalf("no readable timestamps (%d frames, %d unreadable): is the strip on display %v?", frames, unreadable, d)
	}
	sort.Float64s(samples)
	q := func(p float64) float64 { return samples[min(len(samples)-1, int(p*float64(len(samples))))] }
	sum := 0.0
	for _, s := range samples {
		sum += s
	}
	t.Logf("%d decoded frames, %d distinct timestamps, %d unreadable; encoder latency (write→RTP) %.1f ms", frames, len(samples), unreadable, src.EncodeMs())
	t.Logf("paint→capture→encode→RTP→decode: min %.0f  p50 %.0f  p90 %.0f  p99 %.0f  max %.0f  mean %.1f ms",
		samples[0], q(0.5), q(0.9), q(0.99), samples[len(samples)-1], sum/float64(len(samples)))
}
