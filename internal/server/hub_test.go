package server

import (
	"bytes"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haraknic/Deskmotive/internal/capture"
)

// countingCapturer wraps a capturer and counts opens/closes.
type countingCapturer struct {
	capture.Capturer
	closes *atomic.Int32
}

func (c *countingCapturer) Backend() string { return capture.Backend(c.Capturer) }

func (c *countingCapturer) Close() error {
	c.closes.Add(1)
	return c.Capturer.Close()
}

type hubFixture struct {
	opens, closes atomic.Int32
	hub           *captureHub
}

func newHubFixture(make func() capture.Capturer) *hubFixture {
	f := &hubFixture{}
	f.hub = newCaptureHub(func(int) (capture.Capturer, error) {
		f.opens.Add(1)
		return &countingCapturer{Capturer: make(), closes: &f.closes}, nil
	}, 240)
	return f
}

func waitFrame(t *testing.T, c capture.Capturer) *capture.Frame {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fr, err := c.Capture()
		if err == nil {
			return fr
		}
		if !errors.Is(err, capture.ErrNoChange) {
			t.Fatal(err)
		}
	}
	t.Fatal("no frame")
	return nil
}

func TestHubSharesOneCapture(t *testing.T) {
	f := newHubFixture(func() capture.Capturer { return capture.NewSynthetic(64, 32) })
	a, err := f.hub.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := f.hub.Open(0)
	fa, fb := waitFrame(t, a), waitFrame(t, b)
	if fa.Width != 64 || fb.Height != 32 {
		t.Fatalf("bad frame size %dx%d", fa.Width, fb.Height)
	}
	if n := f.opens.Load(); n != 1 {
		t.Fatalf("display opened %d times for two viewers, want 1", n)
	}
	if capture.Backend(a) != "synthetic" {
		t.Fatalf("backend = %q", capture.Backend(a))
	}
	a.Close()
	if f.closes.Load() != 0 {
		t.Fatal("capture closed while a viewer remains")
	}
	b.Close()
	if f.closes.Load() != 1 {
		t.Fatal("capture not closed after the last viewer left")
	}
	c, _ := f.hub.Open(0)
	defer c.Close()
	waitFrame(t, c)
	if f.opens.Load() != 2 {
		t.Fatal("reopening after everyone left should open a fresh capture")
	}
}

func TestHubSnapshotsAreStable(t *testing.T) {
	f := newHubFixture(func() capture.Capturer { return capture.NewSynthetic(128, 64) })
	slow, _ := f.hub.Open(0)
	defer slow.Close()
	fast, _ := f.hub.Open(0)
	defer fast.Close()
	held := waitFrame(t, slow)
	before := append([]byte(nil), held.Pix...)
	// The fast viewer drives many new frames while the slow one holds its.
	for i := 0; i < 20; i++ {
		waitFrame(t, fast)
	}
	if !bytes.Equal(before, held.Pix) {
		t.Fatal("a held frame changed underneath its viewer")
	}
	next := waitFrame(t, slow)
	if bytes.Equal(before, next.Pix) {
		t.Fatal("the slow viewer should get the newest frame on its next call")
	}
}

// staticCapturer returns one frame, then reports no change forever.
type staticCapturer struct {
	once  sync.Once
	frame *capture.Frame
}

func (s *staticCapturer) Capture() (*capture.Frame, error) {
	var fr *capture.Frame
	s.once.Do(func() { fr = s.frame })
	if fr != nil {
		return fr, nil
	}
	time.Sleep(5 * time.Millisecond)
	return nil, capture.ErrNoChange
}
func (s *staticCapturer) Display() capture.Display { return capture.Display{Width: 4, Height: 2} }
func (s *staticCapturer) Close() error             { return nil }

func TestHubNoChangeTimesOut(t *testing.T) {
	f := newHubFixture(func() capture.Capturer { return &staticCapturer{frame: capture.NewFrame(4, 2)} })
	c, _ := f.hub.Open(0)
	defer c.Close()
	waitFrame(t, c)
	start := time.Now()
	if _, err := c.Capture(); !errors.Is(err, capture.ErrNoChange) {
		t.Fatalf("got %v, want ErrNoChange", err)
	}
	if d := time.Since(start); d < waitTimeout/2 || d > 10*waitTimeout {
		t.Fatalf("ErrNoChange after %v, want about %v", d, waitTimeout)
	}
	// A viewer that joins late still gets the current picture at once.
	late, _ := f.hub.Open(0)
	defer late.Close()
	if _, err := late.Capture(); err != nil {
		t.Fatalf("late viewer: %v", err)
	}
}

func TestHubCloseTwiceIsSafe(t *testing.T) {
	f := newHubFixture(func() capture.Capturer { return capture.NewSynthetic(8, 8) })
	c, _ := f.hub.Open(0)
	c.Close()
	c.Close()
	if _, err := c.Capture(); err == nil {
		t.Fatal("capture after close should fail")
	}
}
