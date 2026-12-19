package video

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestEncodeOnlyLatency times frame written into the encoder → last RTP
// packet of that frame back on a socket. No decoder involved. Opt in with
// DESKMOTIVE_LATENCY_TEST=1; DESKMOTIVE_CODEC, DESKMOTIVE_FPS and
// DESKMOTIVE_EXTRA as in TestCodecLatency.
func TestEncodeOnlyLatency(t *testing.T) {
	if os.Getenv("DESKMOTIVE_LATENCY_TEST") != "1" {
		t.Skip("opt-in latency measurement")
	}
	ff, err := FindFFmpeg("")
	if err != nil {
		t.Skip(err)
	}
	const W, H = 1920, 1080
	FPS := 120
	if v := os.Getenv("DESKMOTIVE_FPS"); v != "" {
		fmt.Sscan(v, &FPS)
	}
	spec := Spec{FPS: FPS, BitrateKbps: 30000}
	enc := map[string][]string{"amf": amfEncoder(spec), "nvenc": nvencEncoder(spec), "qsv": qsvEncoder(spec), "x264": x264Encoder(spec)}
	codec := os.Getenv("DESKMOTIVE_CODEC")
	if codec == "" {
		codec = "amf"
	}
	extra := strings.Fields(os.Getenv("DESKMOTIVE_EXTRA"))

	conn, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer conn.Close()
	conn.SetReadBuffer(8 << 20)
	port := conn.LocalAddr().(*net.UDPAddr).Port

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec.Width, spec.Height = W, H
	args := append([]string{"-hide_banner", "-loglevel", "error"}, InputArgs(spec)...)
	args = append(args, enc[codec]...)
	args = append(args, extra...)
	args = append(args, OutputArgs(port)...)
	ec := exec.CommandContext(ctx, ff, args...)
	prepareCmd(ec)
	in, _ := ec.StdinPipe()
	var errBuf strings.Builder
	ec.Stderr = &errBuf
	if err := ec.Start(); err != nil {
		t.Fatal(err)
	}
	bindToParent(ec)
	defer ec.Process.Kill()

	var mu sync.Mutex
	var written []time.Time
	go func() {
		frame := make([]byte, W*H*3/2)
		tick := time.NewTicker(time.Second / time.Duration(FPS))
		defer tick.Stop()
		for i := 0; ; i++ {
			<-tick.C
			// Change a band every frame so every frame really encodes.
			for y := 0; y < 64; y++ {
				for x := 0; x < W; x++ {
					frame[(y+(i%16)*64)*W+x] = byte(i * 7)
				}
			}
			mu.Lock()
			written = append(written, time.Now())
			mu.Unlock()
			if _, err := in.Write(frame); err != nil {
				return
			}
		}
	}()

	buf := make([]byte, 2048)
	var lat []float64
	frames := 0
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		n, err := conn.Read(buf)
		if err != nil {
			break
		}
		if n < 12 || buf[1]&0x80 == 0 { // marker = last packet of a frame
			continue
		}
		now := time.Now()
		mu.Lock()
		if frames < len(written) {
			lat = append(lat, float64(now.Sub(written[frames]).Microseconds())/1000)
		}
		mu.Unlock()
		frames++
	}
	mu.Lock()
	sent := len(written)
	mu.Unlock()
	if len(lat) < 10 {
		t.Fatalf("only %d frames came back; encoder said: %s", len(lat), errBuf.String())
	}
	lat = lat[len(lat)/5:] // skip warm-up
	sort.Float64s(lat)
	q := func(p float64) float64 { return lat[min(len(lat)-1, int(p*float64(len(lat))))] }
	t.Logf("%s@%dfps %v: sent %d, got %d frames; write→RTP: min %.1f p50 %.1f p90 %.1f p99 %.1f max %.1f ms",
		codec, FPS, extra, sent, frames, lat[0], q(0.5), q(0.9), q(0.99), lat[len(lat)-1])
}
