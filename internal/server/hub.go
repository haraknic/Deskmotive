package server

import (
	"errors"
	"sync"
	"time"

	"github.com/haraknic/Deskmotive/internal/capture"
)

// Windows lets a process duplicate each display only once: a second viewer
// opening its own DXGI capture silently falls back to GDI (~20 ms a frame).
// The hub runs one capture loop per display and hands every viewer the same
// frames, so any number of viewers costs one capture.

// snapshot is an immutable captured frame shared by the hub's clients.
type snapshot struct {
	frame capture.Frame
	seq   uint64
	refs  int // owners: the hub (while latest) plus clients holding it
}

type displayFeed struct {
	hub     *captureHub
	idx     int
	capt    capture.Capturer
	backend string

	mu      sync.Mutex
	changed *sync.Cond
	latest  *snapshot
	free    []*snapshot
	clients int
	stop    chan struct{}
	stopped chan struct{}
}

type captureHub struct {
	open     func(int) (capture.Capturer, error)
	interval time.Duration // fastest the loop samples a polling capturer

	mu    sync.Mutex
	feeds map[int]*displayFeed
}

func newCaptureHub(open func(int) (capture.Capturer, error), maxFPS int) *captureHub {
	return &captureHub{
		open:     open,
		interval: time.Second / time.Duration(max(maxFPS, 1)),
		feeds:    map[int]*displayFeed{},
	}
}

// Open returns a capturer for display idx that shares one capture loop
// with every other client of that display.
func (h *captureHub) Open(idx int) (capture.Capturer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.feeds[idx]
	if f == nil {
		c, err := h.open(idx)
		if err != nil {
			return nil, err
		}
		f = &displayFeed{hub: h, idx: idx, capt: c, backend: capture.Backend(c),
			stop: make(chan struct{}), stopped: make(chan struct{})}
		f.changed = sync.NewCond(&f.mu)
		h.feeds[idx] = f
		go f.run()
	}
	f.mu.Lock()
	f.clients++
	f.mu.Unlock()
	return &hubClient{feed: f}, nil
}

// leave drops one client; the last one out stops the loop. The hub lock is
// held until the capturer is closed, so a viewer reconnecting right away
// cannot open a second capture of the display while the first still holds
// it (Windows would hand the newcomer the slow GDI fallback).
func (h *captureHub) leave(f *displayFeed) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f.mu.Lock()
	f.clients--
	last := f.clients == 0
	if last {
		close(f.stop)
		f.changed.Broadcast()
	}
	f.mu.Unlock()
	if last {
		delete(h.feeds, f.idx)
		<-f.stopped
	}
}

func (f *displayFeed) run() {
	defer close(f.stopped)
	defer f.capt.Close()
	var last time.Time
	failures := 0
	for {
		select {
		case <-f.stop:
			return
		default:
		}
		if wait := time.Until(last.Add(f.hub.interval)); wait > 0 {
			time.Sleep(wait)
		}
		fr, err := f.capt.Capture()
		if err != nil {
			if !errors.Is(err, capture.ErrNoChange) {
				if failures++; failures%20 == 0 {
					time.Sleep(250 * time.Millisecond)
				}
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		failures = 0
		last = time.Now()
		f.publish(fr)
	}
}

// publish copies fr into a snapshot nobody holds and makes it the latest.
func (f *displayFeed) publish(fr *capture.Frame) {
	f.mu.Lock()
	var s *snapshot
	for i, c := range f.free {
		if c.refs == 0 {
			s = c
			f.free = append(f.free[:i], f.free[i+1:]...)
			break
		}
	}
	f.mu.Unlock()

	size := fr.Height * fr.Stride
	if s == nil || cap(s.frame.Pix) < size {
		s = &snapshot{frame: capture.Frame{Pix: make([]byte, size)}}
	}
	s.frame.Width, s.frame.Height, s.frame.Stride, s.frame.BGRA = fr.Width, fr.Height, fr.Stride, fr.BGRA
	s.frame.Pix = s.frame.Pix[:size]
	copy(s.frame.Pix, fr.Pix[:size])

	f.mu.Lock()
	var seq uint64 = 1
	if old := f.latest; old != nil {
		seq = old.seq + 1
		f.release(old)
	}
	s.seq, s.refs = seq, 1
	f.latest = s
	f.changed.Broadcast()
	f.mu.Unlock()
}

// release drops one owner of s; caller holds f.mu.
func (f *displayFeed) release(s *snapshot) {
	s.refs--
	if s.refs == 0 && len(f.free) < 4 {
		f.free = append(f.free, s)
	}
}

// hubClient is one viewer's view of a shared display capture.
type hubClient struct {
	feed   *displayFeed
	held   *snapshot
	seen   uint64
	closed bool
}

// waitTimeout matches DXGI's own wait: Capture returns ErrNoChange after
// this long without a new frame, so callers can check for shutdown.
const waitTimeout = 50 * time.Millisecond

// Capture returns the newest frame this client has not seen yet, or
// ErrNoChange. The frame stays valid until the next Capture or Close.
func (c *hubClient) Capture() (*capture.Frame, error) {
	f := c.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.closed {
		return nil, errors.New("capture closed")
	}
	if c.held != nil {
		f.release(c.held)
		c.held = nil
	}
	deadline := time.Now().Add(waitTimeout)
	for f.latest == nil || f.latest.seq <= c.seen {
		select {
		case <-f.stop:
			return nil, errors.New("capture stopped")
		default:
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, capture.ErrNoChange
		}
		// sync.Cond has no timed wait; a timer broadcasts to bound it.
		t := time.AfterFunc(remaining, func() {
			f.mu.Lock()
			f.changed.Broadcast()
			f.mu.Unlock()
		})
		f.changed.Wait()
		t.Stop()
	}
	s := f.latest
	s.refs++
	c.held, c.seen = s, s.seq
	return &s.frame, nil
}

func (c *hubClient) Display() capture.Display { return c.feed.capt.Display() }
func (c *hubClient) Backend() string          { return c.feed.backend }

func (c *hubClient) Close() error {
	f := c.feed
	f.mu.Lock()
	if c.closed {
		f.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.held != nil {
		f.release(c.held)
		c.held = nil
	}
	f.mu.Unlock()
	f.hub.leave(f)
	return nil
}
