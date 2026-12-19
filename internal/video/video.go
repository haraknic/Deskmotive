// Package video runs Game mode's H.264 encoder.
//
// Deskmotive captures the display itself (event-driven DXGI on Windows),
// converts each frame to NV12 on all cores, and feeds it to an FFmpeg child
// process that encodes with the GPU (AMD AMF, NVIDIA NVENC, Intel Quick
// Sync) or x264, tuned for latency. FFmpeg emits RTP packets on a loopback
// UDP socket; Deskmotive forwards them to the viewer over WebRTC.
//
// Deskmotive, not FFmpeg, decides when a frame enters the encoder: only the
// newest frame is ever written, so no queue can build up anywhere.
package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Spec describes what to encode.
type Spec struct {
	FFmpeg        string
	Width, Height int // even
	FPS           int
	BitrateKbps   int
	Encoder       string // "auto" or an Encoder ID
}

// ErrNoFFmpeg means Game mode cannot run because FFmpeg was not found.
var ErrNoFFmpeg = errors.New("FFmpeg was not found: install it, or put ffmpeg next to deskmotive, or pass --ffmpeg")

// FindFFmpeg locates the FFmpeg executable: an explicit path, the
// DESKMOTIVE_FFMPEG variable, a copy next to the Deskmotive executable (how
// the installer ships it), then PATH.
func FindFFmpeg(explicit string) (string, error) {
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name = "ffmpeg.exe"
	}
	var candidates []string
	if explicit != "" {
		candidates = append(candidates, explicit)
	}
	if env := os.Getenv("DESKMOTIVE_FFMPEG"); env != "" {
		candidates = append(candidates, env)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, name), filepath.Join(dir, "ffmpeg", "bin", name))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	if explicit != "" {
		return "", fmt.Errorf("ffmpeg not found at %s", explicit)
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", ErrNoFFmpeg
}

// OutputArgs are appended to every encoder: raw RTP to a loopback port.
// passthrough never duplicates or holds frames; dump_extra repeats SPS/PPS
// before every keyframe; flush_packets stops FFmpeg batching output.
func OutputArgs(port int) []string {
	return []string{
		"-fps_mode", "passthrough",
		"-an", "-sn", "-dn",
		"-bsf:v", "dump_extra",
		"-flush_packets", "1",
		"-f", "rtp", "-payload_type", "96",
		fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", port),
	}
}

// GOP is the keyframe interval: short enough that a viewer recovers within
// two seconds after heavy packet loss, long enough to keep bitrate smooth.
func GOP(fps int) int { return max(fps*2, 30) }

// Source is a running encoder as consumers see it.
type Source interface {
	// Packets carries raw RTP packets; it is closed when the encoder stops.
	Packets() <-chan []byte
	Done() <-chan struct{}
	Name() string
	Err() string
	// Buffer returns an NV12 frame buffer to fill and pass to Submit.
	Buffer() []byte
	// Submit hands a filled frame to the encoder (newest frame wins).
	Submit(frame []byte)
	// EncodeMs is the smoothed time from a frame entering the encoder to
	// its last RTP packet coming out.
	EncodeMs() float64
	Close()
}

// Stream is a running FFmpeg encoder fed with NV12 frames.
type Stream struct {
	encoder string
	packets chan []byte
	stdin   io.WriteCloser
	conn    *net.UDPConn
	cancel  context.CancelFunc
	done    chan struct{}
	stderr  *tail
	once    sync.Once

	frameSize int
	interval  time.Duration
	free      chan []byte
	mu        sync.Mutex
	pending   []byte
	wake      chan struct{}

	inflight chan time.Time // write times of frames not yet out
	latMu    sync.Mutex
	encodeMs float64
}

// EncodeMs is the smoothed encoder latency in milliseconds.
func (s *Stream) EncodeMs() float64 {
	s.latMu.Lock()
	defer s.latMu.Unlock()
	return s.encodeMs
}

func (s *Stream) frameOut(now time.Time) {
	select {
	case t := <-s.inflight:
		ms := float64(now.Sub(t).Microseconds()) / 1000
		s.latMu.Lock()
		if s.encodeMs == 0 {
			s.encodeMs = ms
		} else {
			s.encodeMs = s.encodeMs*0.9 + ms*0.1
		}
		s.latMu.Unlock()
	default:
	}
}

func (s *Stream) write(frame []byte) error {
	select {
	case s.inflight <- time.Now():
	default:
		// Bookkeeping overflow (encoder dropping frames): resynchronise.
		for len(s.inflight) > 0 {
			<-s.inflight
		}
	}
	_, err := s.stdin.Write(frame)
	return err
}

func (s *Stream) Packets() <-chan []byte { return s.packets }
func (s *Stream) Done() <-chan struct{}  { return s.done }
func (s *Stream) Name() string           { return s.encoder }
func (s *Stream) Err() string            { return s.stderr.String() }

// Close stops the encoder.
func (s *Stream) Close() {
	s.once.Do(func() {
		s.cancel()
		s.stdin.Close()
		s.conn.Close()
		<-s.done
	})
}

// Buffer returns a frame buffer to fill and pass to Submit.
func (s *Stream) Buffer() []byte {
	select {
	case b := <-s.free:
		return b
	default:
		return make([]byte, s.frameSize)
	}
}

// Submit queues a filled frame. If the encoder has not taken the previous
// one yet, that one is dropped: the encoder always gets the newest frame.
func (s *Stream) Submit(frame []byte) {
	s.mu.Lock()
	if s.pending != nil {
		s.recycle(s.pending)
	}
	s.pending = frame
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Stream) recycle(b []byte) {
	select {
	case s.free <- b:
	default:
	}
}

// writer feeds the encoder. After the screen goes still it writes the last
// frame once more: some encoders (AMF) hold the newest frame until the next
// arrives, and the repeat flushes it out.
func (s *Stream) writer() {
	var cur []byte
	repeated := true
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-s.wake:
			s.mu.Lock()
			next := s.pending
			s.pending = nil
			s.mu.Unlock()
			if next == nil {
				continue
			}
			if err := s.write(next); err != nil {
				return
			}
			if cur != nil {
				s.recycle(cur)
			}
			cur, repeated = next, false
			timer.Reset(2 * s.interval)
		case <-timer.C:
			if cur != nil && !repeated {
				if err := s.write(cur); err != nil {
					return
				}
				repeated = true
			}
		}
	}
}

// Runner starts FFmpeg; tests replace it.
type Runner func(ctx context.Context, ffmpeg string, args []string) *exec.Cmd

func defaultRunner(ctx context.Context, ffmpeg string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	prepareCmd(cmd)
	return cmd
}

// firstPacketTimeout bounds how long an encoder may take to produce output.
var firstPacketTimeout = 5 * time.Second

// Start tries the encoders in order and returns the first one that turns
// frames into packets. first primes the encoder (any valid NV12 frame).
func Start(ctx context.Context, spec Spec, encoders []Encoder, first []byte, run Runner) (*Stream, error) {
	if spec.FFmpeg == "" {
		return nil, ErrNoFFmpeg
	}
	if run == nil {
		run = defaultRunner
	}
	if spec.FPS <= 0 {
		spec.FPS = 120
	}
	if spec.BitrateKbps <= 0 {
		spec.BitrateKbps = 30000
	}
	spec.Width, spec.Height = EvenSize(spec.Width, spec.Height)
	if len(first) != NV12Size(spec.Width, spec.Height) {
		return nil, fmt.Errorf("priming frame is %d bytes, want %d", len(first), NV12Size(spec.Width, spec.Height))
	}
	if len(encoders) == 0 {
		return nil, fmt.Errorf("unknown encoder %q", spec.Encoder)
	}
	var failures []string
	for _, e := range encoders {
		s, err := startOne(ctx, spec, e, first, run)
		if err == nil {
			return s, nil
		}
		failures = append(failures, fmt.Sprintf("%s: %v", e.ID, err))
	}
	return nil, fmt.Errorf("no encoder worked:\n  %s", strings.Join(failures, "\n  "))
}

func startOne(parent context.Context, spec Spec, e Encoder, first []byte, run Runner) (*Stream, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	conn.SetReadBuffer(8 << 20)
	port := conn.LocalAddr().(*net.UDPAddr).Port

	ctx, cancel := context.WithCancel(parent)
	args := join([]string{"-hide_banner", "-loglevel", "error"}, InputArgs(spec), e.Args(spec), OutputArgs(port))
	cmd := run(ctx, spec.FFmpeg, args)
	errTail := &tail{max: 4 << 10}
	cmd.Stderr = errTail
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		conn.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		conn.Close()
		return nil, err
	}
	bindToParent(cmd)

	s := &Stream{
		encoder: e.Label, packets: make(chan []byte, 512), stdin: stdin,
		conn: conn, cancel: cancel, done: make(chan struct{}), stderr: errTail,
		frameSize: NV12Size(spec.Width, spec.Height), interval: time.Second / time.Duration(spec.FPS),
		free: make(chan []byte, 4), wake: make(chan struct{}, 1),
		inflight: make(chan time.Time, 64),
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
		conn.Close() // unblocks the reader
	}()
	firstPacket := make(chan struct{})
	go func() {
		defer close(s.done)
		defer close(s.packets)
		buf := make([]byte, 2048)
		seen := false
		for {
			n, err := conn.Read(buf)
			if err != nil {
				cancel()
				<-exited
				return
			}
			if n < 12 {
				continue
			}
			if !seen {
				seen = true
				close(firstPacket)
			}
			if buf[1]&0x80 != 0 { // RTP marker: last packet of a frame
				s.frameOut(time.Now())
			}
			p := make([]byte, n)
			copy(p, buf[:n])
			select {
			case s.packets <- p:
			default:
				// The consumer is stalled; dropping beats queueing stale
				// video. NACK and keyframes repair the gap.
			}
		}
	}()
	go s.writer()

	// Prime: keep offering the first frame until packets come out.
	prime := time.NewTicker(s.interval)
	defer prime.Stop()
	timeout := time.After(firstPacketTimeout)
	for {
		select {
		case <-firstPacket:
			return s, nil
		case <-prime.C:
			b := s.Buffer()
			copy(b, first)
			s.Submit(b)
		case <-exited:
			s.Close()
			msg := strings.TrimSpace(errTail.String())
			if msg == "" {
				msg = "ffmpeg exited without output"
			}
			return nil, errors.New(lastLine(msg))
		case <-timeout:
			s.Close()
			return nil, errors.New("no video within " + firstPacketTimeout.String())
		case <-parent.Done():
			s.Close()
			return nil, parent.Err()
		}
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if over := t.buf.Len() - t.max; over > 0 {
		t.buf.Next(over)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}
