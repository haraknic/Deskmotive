package video

import (
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/haraknic/Deskmotive/internal/capture"
)

// TestCaptureBaseline reads the timestamp strip straight from captured
// pixels: paint → compositor → DXGI capture, with no encoding. Subtract it
// from TestLatencyProbe to get what Deskmotive's encode path adds.
func TestCaptureBaseline(t *testing.T) {
	if os.Getenv("DESKMOTIVE_LATENCY_TEST") != "1" {
		t.Skip("opt-in latency measurement")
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
	capt, err := capture.Open(d.Index)
	if err != nil {
		t.Fatal(err)
	}
	defer capt.Close()
	var samples []float64
	last := -1
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		f, err := capt.Capture()
		if err != nil {
			continue
		}
		now := time.Now().UnixMilli()
		px := func(x, y int) (r, g, b int) {
			i := y*f.Stride + x*4
			if f.BGRA {
				return int(f.Pix[i+2]), int(f.Pix[i+1]), int(f.Pix[i])
			}
			return int(f.Pix[i]), int(f.Pix[i+1]), int(f.Pix[i+2])
		}
		if r, g, b := px(700, 144); r < 200 || g < 90 || g > 150 || b > 100 {
			continue
		}
		v := 0
		for i := 0; i < 24; i++ {
			r, g, b := px(i*64+32, 64)
			v <<= 1
			if (r+g+b)/3 > 128 {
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
		t.Fatal("no readable strip")
	}
	sort.Float64s(samples)
	q := func(p float64) float64 { return samples[min(len(samples)-1, int(p*float64(len(samples))))] }
	t.Logf("%s: %d frames, paint→screen→capture: min %.0f p50 %.0f p90 %.0f p99 %.0f max %.0f ms",
		capture.Backend(capt), len(samples), samples[0], q(0.5), q(0.9), q(0.99), samples[len(samples)-1])
}
