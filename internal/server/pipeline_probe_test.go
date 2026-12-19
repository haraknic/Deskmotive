package server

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
	"github.com/haraknic/Deskmotive/internal/video"
)

// TestPipelineProbe measures Game mode's production host pipeline (shared
// capture hub → firstNV12 → feed → encoder) against a page painting a
// timestamp strip (see web/static/selftest.js) on the display, decoding the
// RTP output with a low-delay FFmpeg. Opt in with DESKMOTIVE_LATENCY_TEST=1;
// DESKMOTIVE_LATENCY_DISPLAY and DESKMOTIVE_CODEC select display and encoder.
func TestPipelineProbe(t *testing.T) {
	if os.Getenv("DESKMOTIVE_LATENCY_TEST") != "1" {
		t.Skip("opt-in latency measurement")
	}
	ff, err := video.FindFFmpeg("")
	if err != nil {
		t.Skip(err)
	}
	ds, err := capture.Displays()
	if err != nil {
		t.Skip(err)
	}
	idx := len(ds) - 1
	if s := os.Getenv("DESKMOTIVE_LATENCY_DISPLAY"); s != "" {
		idx, _ = strconv.Atoi(s)
	}
	const fps = 120
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := newCaptureHub(capture.Open, fps)
	capt, err := hub.Open(idx)
	if err != nil {
		t.Fatal(err)
	}
	defer capt.Close()
	first, w, h, err := firstNV12(ctx, capt)
	if err != nil {
		t.Fatal(err)
	}
	spec := video.Spec{FFmpeg: ff, Width: w, Height: h, FPS: fps, BitrateKbps: 30000, Encoder: os.Getenv("DESKMOTIVE_CODEC")}
	src, err := video.Start(ctx, spec, video.Pick(video.Encoders(), spec.Encoder), first, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	go feed(ctx, capt, src, w, h, fps, make(chan struct{}))

	l, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := l.LocalAddr().(*net.UDPAddr).Port
	l.Close()
	sdp := filepath.Join(t.TempDir(), "probe.sdp")
	os.WriteFile(sdp, []byte(fmt.Sprintf("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=p\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=video %d RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1\r\n", port)), 0o644)
	dec := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "file,udp,rtp", "-fflags", "nobuffer", "-flags", "low_delay",
		"-probesize", "32", "-analyzeduration", "0", "-reorder_queue_size", "0", "-max_delay", "0", "-threads", "1",
		"-i", sdp, "-vf", "crop=1536:160:0:0,format=gray", "-fps_mode", "passthrough", "-flush_packets", "1", "-f", "rawvideo", "-")
	out, _ := dec.StdoutPipe()
	if err := dec.Start(); err != nil {
		t.Fatal(err)
	}
	defer dec.Process.Kill()
	time.Sleep(300 * time.Millisecond)
	fwd, _ := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	go func() {
		for p := range src.Packets() {
			fwd.Write(p)
		}
	}()

	const sw = 1536
	frame := make([]byte, sw*160)
	var samples []float64
	last := -1
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := io.ReadFull(out, frame); err != nil {
			t.Fatalf("decoder stopped: %v", err)
		}
		now := time.Now().UnixMilli()
		if mk := frame[144*sw+700]; mk < 110 || mk > 200 {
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
		ms := now%(1<<24) - int64(v)
		if ms < 0 {
			ms += 1 << 24
		}
		if ms < 2000 {
			samples = append(samples, float64(ms))
		}
	}
	if len(samples) == 0 {
		t.Fatal("no readable timestamps: is the strip on screen?")
	}
	sort.Float64s(samples)
	q := func(p float64) float64 { return samples[min(len(samples)-1, int(p*float64(len(samples))))] }
	t.Logf("%s → %s: %d frames, encoder %.1f ms; paint→decode p50 %.0f p90 %.0f p99 %.0f ms",
		capture.Backend(capt), src.Name(), len(samples), src.EncodeMs(), q(0.5), q(0.9), q(0.99))
}
