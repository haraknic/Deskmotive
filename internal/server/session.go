package server

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/encoder"
	"github.com/haraknic/Deskmotive/internal/protocol"
)

// maxInFlight is how many frames may be on the wire before the viewer acks.
// Keeping this tiny is the single most important latency trick: frames never
// queue up in socket buffers, so what you see is always the newest frame.
const maxInFlight = 2

// ackTimeout recovers the pipeline if a viewer stops acknowledging (for
// example a backgrounded tab). The next frame is then a full keyframe.
const ackTimeout = 2 * time.Second

const writeTimeout = 5 * time.Second

var errSessionDone = errors.New("session finished")

type session struct {
	id     int
	srv    *Server
	conn   *websocket.Conn
	remote string
	since  time.Time
	start  time.Time // reference for frame timestamps

	writeMu sync.Mutex
	tokens  chan struct{}

	keyframe atomic.Bool
	quality  atomic.Int32
	fps      atomic.Int32
	backend  atomic.Value // string

	statsMu  sync.Mutex
	frames   int
	bytes    int64
	latency  float64 // EWMA, ms
	encodeMs float64 // EWMA
	snapshot protocol.Stats

	mode   string // "desktop" or "game"
	offers chan string
	client protocol.ClientStats // Game mode: the viewer's own measurements
}

func newSession(s *Server, id int, conn *websocket.Conn, remote, mode string) *session {
	sess := &session{
		id:     id,
		srv:    s,
		conn:   conn,
		remote: remote,
		since:  time.Now(),
		start:  time.Now(),
		tokens: make(chan struct{}, maxInFlight),
		mode:   mode,
		offers: make(chan string, 1),
	}
	for i := 0; i < maxInFlight; i++ {
		sess.tokens <- struct{}{}
	}
	sess.quality.Store(int32(s.cfg.Quality))
	sess.fps.Store(int32(s.cfg.FPS))
	sess.backend.Store("")
	return sess
}

func (v *session) info() ViewerInfo {
	v.statsMu.Lock()
	defer v.statsMu.Unlock()
	return ViewerInfo{
		ID:        v.id,
		Remote:    v.remote,
		Since:     v.since.Format(time.RFC3339),
		FPS:       v.snapshot.FPS,
		Kbps:      v.snapshot.Kbps,
		LatencyMs: v.snapshot.LatencyMs,
		EncodeMs:  v.snapshot.EncodeMs,
		Backend:   v.backend.Load().(string),
		Mode:      v.mode,
	}
}

func (v *session) nowMs() uint32 { return uint32(time.Since(v.start).Milliseconds()) }

func (v *session) write(kind int, b []byte) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	v.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return v.conn.WriteMessage(kind, b)
}

func (v *session) writeJSON(x any) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	return v.write(websocket.TextMessage, b)
}

// run drives the session until the viewer leaves or something breaks.
func (v *session) run() error {
	defer v.conn.Close()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(errSessionDone)

	go func() { cancel(v.readLoop()) }()
	go v.cursorLoop(ctx)
	go v.statsLoop(ctx)

	var err error
	if v.mode == "game" {
		err = v.gameLoop(ctx)
	} else {
		err = v.streamLoop(ctx)
	}
	cancel(err)
	if c := context.Cause(ctx); c != nil && !errors.Is(c, errSessionDone) {
		return c
	}
	return err
}

func (v *session) readLoop() error {
	v.conn.SetReadLimit(64 << 10)
	for {
		_, data, err := v.conn.ReadMessage()
		if err != nil {
			return err
		}
		var msg protocol.ClientMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "ack":
			if msg.TimestampMs != 0 {
				v.recordLatency(float64(v.nowMs() - msg.TimestampMs))
			}
			v.giveBack()
		case "keyframe":
			v.keyframe.Store(true)
		case "webrtc-offer":
			select {
			case v.offers <- msg.SDP:
			default:
			}
		case "selftest":
			mode := "desktop"
			if msg.Report["mode"] == 1 {
				mode = "game"
			}
			r := msg.Report
			if r["progress"] == 1 {
				v.srv.cfg.Logf("viewer #%d self-test progress (%s): %v samples, %v frame callbacks, %v unreadable; so far p50 %.0f ms p90 %.0f ms",
					v.id, mode, r["n"], r["calls"], r["misses"], r["p50"], r["p90"])
				break
			}
			v.srv.cfg.Logf("viewer #%d self-test (%s, %v frames): glass-to-glass p50 %.0f ms, p90 %.0f ms, p99 %.0f ms, min %.0f, max %.0f, mean %.1f",
				v.id, mode, r["n"], r["p50"], r["p90"], r["p99"], r["min"], r["max"], r["mean"])
		case "client-stats":
			if msg.Stats != nil {
				v.statsMu.Lock()
				v.client = *msg.Stats
				v.statsMu.Unlock()
			}
		case "settings":
			if msg.Quality > 0 {
				v.quality.Store(int32(max(10, min(msg.Quality, 100))))
			}
			if msg.FPS > 0 {
				v.fps.Store(int32(max(5, min(msg.FPS, 240))))
			}
		}
	}
}

// latencyEstimate is the measured capture-to-screen latency in Desktop
// mode. In Game mode the browser owns decoding and display, so it is the
// viewer's estimate of the network and receive side: half the round trip,
// jitter buffer, decode, and the wait until the frame is on screen. Encoder
// time (a few ms on a GPU) is not included. Caller holds statsMu.
func (v *session) latencyEstimate() float64 {
	if v.mode != "game" {
		return v.latency
	}
	c := v.client
	return c.RTTMs/2 + c.JitterMs + c.DecodeMs + c.DisplayMs
}

// giveBack returns a flow-control token without ever blocking.
func (v *session) giveBack() {
	select {
	case v.tokens <- struct{}{}:
	default:
	}
}

func ewma(old, sample float64) float64 {
	if old == 0 {
		return sample
	}
	return old*0.85 + sample*0.15
}

func (v *session) recordLatency(ms float64) {
	v.statsMu.Lock()
	v.latency = ewma(v.latency, ms)
	v.statsMu.Unlock()
}

func (v *session) statsLoop(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			dt := now.Sub(last).Seconds()
			last = now
			v.statsMu.Lock()
			v.snapshot = protocol.Stats{
				Type:      "stats",
				FPS:       round1(float64(v.frames) / dt),
				Kbps:      round1(float64(v.bytes*8) / 1000 / dt),
				LatencyMs: round1(v.latencyEstimate()),
				EncodeMs:  round1(v.encodeMs),
			}
			v.frames, v.bytes = 0, 0
			snap := v.snapshot
			v.statsMu.Unlock()
			if err := v.writeJSON(snap); err != nil {
				return
			}
		}
	}
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

// cursorLoop polls the pointer at 125 Hz and forwards changes. Sending the
// cursor separately from pixels makes pointer motion feel instant even while
// a large region is being re-encoded.
func (v *session) cursorLoop(ctx context.Context) {
	t := time.NewTicker(8 * time.Millisecond)
	defer t.Stop()
	var last protocol.Cursor
	first := true
	fails := 0
	buf := make([]byte, 0, 8)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c, err := v.srv.cfg.Cursor()
		if err != nil {
			if fails++; fails > 50 {
				return // no pointer source on this machine; stop polling
			}
			continue
		}
		fails = 0
		ds, err := v.srv.displays()
		idx := v.srv.Display()
		if err != nil || idx >= len(ds) {
			continue
		}
		d := ds[idx]
		rel := protocol.Cursor{
			X:     int16(max(-32768, min(c.X-d.X, 32767))),
			Y:     int16(max(-32768, min(c.Y-d.Y, 32767))),
			Shape: byte(c.Shape),
			Visible: c.Visible &&
				c.X >= d.X && c.X < d.X+d.Width && c.Y >= d.Y && c.Y < d.Y+d.Height,
		}
		if !first && rel == last {
			continue
		}
		first = false
		last = rel
		if err := v.write(websocket.BinaryMessage, protocol.AppendCursor(buf[:0], rel)); err != nil {
			return
		}
	}
}

// streamLoop is the capture → diff → encode → send pipeline.
func (v *session) streamLoop(ctx context.Context) error {
	var (
		capt     capture.Capturer
		curIdx   = -1
		differ   = encoder.NewDiffer(encoder.DefaultTileSize)
		enc      = encoder.New(int(v.quality.Load()), v.srv.cfg.Mode)
		frameID  uint32
		lastTry  time.Time
		msg      []byte
		lastW    int
		lastH    int
		failures int
	)
	defer func() {
		if capt != nil {
			capt.Close()
		}
	}()

	for {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}

		// Follow display switches made from the dashboard.
		if idx := v.srv.Display(); idx != curIdx || capt == nil {
			if capt != nil {
				capt.Close()
				capt = nil
			}
			c, err := v.srv.cfg.Open(idx)
			if err != nil {
				if failures++; failures > 20 {
					return err
				}
				v.srv.cfg.Logf("viewer #%d: open display %d: %v", v.id, idx, err)
				sleepCtx(ctx, 500*time.Millisecond)
				continue
			}
			failures = 0
			capt, curIdx = c, idx
			v.backend.Store(capture.Backend(c))
			differ.Reset()
			lastW, lastH = 0, 0
		}

		// Flow control: wait for the viewer to have room.
		select {
		case <-v.tokens:
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(ackTimeout):
			for len(v.tokens) < cap(v.tokens) {
				v.tokens <- struct{}{}
			}
			differ.Reset()
			continue
		}

		// Frame pacing.
		interval := time.Second / time.Duration(max(v.fps.Load(), 1))
		if wait := time.Until(lastTry.Add(interval)); wait > 0 {
			sleepCtx(ctx, wait)
		}
		lastTry = time.Now()

		f, err := capt.Capture()
		if err != nil {
			v.giveBack()
			if errors.Is(err, capture.ErrNoChange) {
				continue
			}
			v.srv.cfg.Logf("viewer #%d: capture: %v", v.id, err)
			capt.Close()
			capt = nil
			sleepCtx(ctx, 250*time.Millisecond)
			continue
		}
		// Timestamp the frame the moment its pixels exist; the viewer echoes
		// it back after drawing, which yields true capture-to-glass latency.
		captured := v.nowMs()

		if f.Width != lastW || f.Height != lastH {
			lastW, lastH = f.Width, f.Height
			differ.Reset()
			hello := protocol.Hello{
				Type: "hello", Version: protocol.Version, App: AppName,
				Width: f.Width, Height: f.Height, Display: curIdx, ViewerID: v.id,
			}
			if err := v.writeJSON(hello); err != nil {
				return err
			}
		}
		if v.keyframe.Swap(false) {
			differ.Reset()
		}

		rects := differ.Diff(f)
		if len(rects) == 0 {
			v.giveBack()
			continue
		}

		enc.Quality = int(v.quality.Load())
		t1 := time.Now()
		tiles, err := enc.Encode(f, rects)
		if err != nil {
			return err
		}
		encodeDur := time.Since(t1)

		frameID++
		msg = protocol.AppendFrame(msg[:0], frameID, captured, tiles)
		if err := v.write(websocket.BinaryMessage, msg); err != nil {
			return err
		}
		sent := len(msg)
		if cap(msg) > 8<<20 {
			msg = nil // do not pin a huge buffer after a burst
		}

		v.statsMu.Lock()
		v.frames++
		v.bytes += int64(sent)
		v.encodeMs = ewma(v.encodeMs, float64(encodeDur.Microseconds())/1000)
		v.statsMu.Unlock()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
