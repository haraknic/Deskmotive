package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/protocol"
	"github.com/haraknic/Deskmotive/internal/video"
)

// Game mode streams hardware-encoded H.264 over WebRTC instead of image
// tiles over a WebSocket. WebRTC runs on UDP: a lost packet is re-sent on
// its own (NACK) instead of stalling everything behind it the way TCP does,
// and the browser decodes video in hardware and shows each frame as soon as
// it is complete (playout delay 0).

const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

// h264 is the only codec offered: Constrained Baseline, packetization mode 1,
// which every browser's WebRTC stack can decode.
var h264 = webrtc.RTPCodecCapability{
	MimeType:    webrtc.MimeTypeH264,
	ClockRate:   90000,
	SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	RTCPFeedback: []webrtc.RTCPFeedback{
		{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"},
		{Type: "goog-remb"}, {Type: "transport-cc"},
	},
}

type gameEngine struct {
	api    *webrtc.API
	udp    net.PacketConn
	ffmpeg string
}

func (s *Server) gameEngine() (*gameEngine, error) {
	s.gameOnce.Do(func() { s.game, s.gameErr = s.newGameEngine() })
	return s.game, s.gameErr
}

// GameAvailable reports whether Game mode can run (FFmpeg found or a test
// encoder injected).
func (s *Server) GameAvailable() bool {
	if s.cfg.StartVideo != nil {
		return true
	}
	_, err := video.FindFFmpeg(s.cfg.FFmpeg)
	return err == nil
}

func (s *Server) newGameEngine() (*gameEngine, error) {
	eng := &gameEngine{}
	if s.cfg.StartVideo == nil {
		ff, err := video.FindFFmpeg(s.cfg.FFmpeg)
		if err != nil {
			return nil, err
		}
		eng.ffmpeg = ff
	}

	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: h264, PayloadType: 96}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}

	addr := s.cfg.GameUDP
	if addr == "" {
		addr = fmt.Sprintf(":%d", s.cfg.Port)
	}
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("game mode needs UDP %s: %w", addr, err)
	}
	if uc, ok := udp.(*net.UDPConn); ok {
		uc.SetWriteBuffer(8 << 20)
		uc.SetReadBuffer(1 << 20)
	}
	eng.udp = udp

	se := webrtc.SettingEngine{}
	// One fixed UDP port (same number as the TCP port) keeps firewalls simple.
	se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, udp))
	// ICE-lite: the host only answers connectivity checks from the browser.
	se.SetLite(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetIncludeLoopbackCandidate(true)
	se.SetIPFilter(func(ip net.IP) bool {
		return ip.IsLoopback() || ip.IsPrivate()
	})
	eng.api = webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se))
	return eng, nil
}

func (s *Server) closeGame() {
	if s.game != nil && s.game.udp != nil {
		s.game.udp.Close()
	}
}

// rewriter fixes up the encoder's RTP headers before they go to the viewer:
//
//   - Sequence numbers stay continuous across encoder restarts, so a restart
//     never looks like thousands of lost packets.
//   - Timestamps are re-stamped from the wall clock at the moment each frame
//     arrives. Browsers schedule frames by RTP time; FFmpeg's capture clock
//     can drift from real time, and any drift turns into queued-up delay.
type rewriter struct {
	started bool
	rebase  bool
	seqOff  uint16
	lastSeq uint16
	origTS  uint32 // encoder timestamp of the frame being forwarded
	outTS   uint32 // timestamp it was given
	haveTS  bool
	epoch   time.Time
}

func (r *rewriter) restart() { r.rebase, r.haveTS = true, false }

func (r *rewriter) apply(p *rtp.Packet, now time.Time) {
	switch {
	case !r.started:
		r.started = true
		r.epoch = now
	case r.rebase:
		r.seqOff = r.lastSeq + 1 - p.SequenceNumber
	}
	r.rebase = false
	p.SequenceNumber += r.seqOff
	r.lastSeq = p.SequenceNumber

	if !r.haveTS || p.Timestamp != r.origTS {
		// First packet of a new frame: 90 kHz ticks since the session began,
		// always moving forward.
		ts := uint32(now.Sub(r.epoch).Microseconds() * 9 / 100)
		if r.started && ts <= r.outTS && (r.haveTS || r.outTS != 0) {
			ts = r.outTS + 1
		}
		r.origTS, r.outTS, r.haveTS = p.Timestamp, ts, true
	}
	p.Timestamp = r.outTS
}

func (v *session) sendError(code string, err error) {
	v.writeJSON(protocol.ErrorMessage{Type: "error", Code: code, Message: err.Error()})
}

func (v *session) gameHello(d capture.Display, idx int, enc string) error {
	return v.writeJSON(protocol.Hello{
		Type: "hello", Version: protocol.Version, App: AppName,
		Width: d.Width, Height: d.Height, Display: idx, ViewerID: v.id,
		Mode: "game", Encoder: enc,
	})
}

// gameLoop negotiates WebRTC and forwards the encoder's RTP packets.
func (v *session) gameLoop(ctx context.Context) error {
	eng, err := v.srv.gameEngine()
	if err != nil {
		v.sendError("game-unavailable", err)
		return err
	}
	ds, err := v.srv.displays()
	idx := v.srv.Display()
	if err != nil || idx >= len(ds) {
		return fmt.Errorf("display %d unavailable", idx)
	}
	if err := v.gameHello(ds[idx], idx, ""); err != nil {
		return err
	}

	var offer string
	select {
	case offer = <-v.offers:
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(20 * time.Second):
		return errors.New("viewer never sent a WebRTC offer")
	}

	pc, err := eng.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer pc.Close()
	track, err := webrtc.NewTrackLocalStaticRTP(h264, "video", "deskmotive")
	if err != nil {
		return err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		return err
	}
	keyframeWanted := make(chan struct{}, 1)
	go func() {
		// Reading RTCP drives the NACK/report interceptors; PLI and FIR mean
		// the viewer's decoder needs a fresh keyframe.
		for {
			pkts, _, err := sender.ReadRTCP()
			if err != nil {
				return
			}
			for _, p := range pkts {
				switch p.(type) {
				case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
					select {
					case keyframeWanted <- struct{}{}:
					default:
					}
				}
			}
		}
	}()

	connected := make(chan struct{})
	failed := make(chan struct{})
	var once1, once2 sync.Once
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		switch st {
		case webrtc.PeerConnectionStateConnected:
			once1.Do(func() { close(connected) })
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			once2.Do(func() { close(failed) })
		}
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		v.sendError("webrtc", err)
		return err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return err
	}
	<-gathered
	if err := v.writeJSON(protocol.Answer{Type: "webrtc-answer", SDP: pc.LocalDescription().SDP}); err != nil {
		return err
	}
	select {
	case <-connected:
	case <-failed:
		err := errors.New("WebRTC connection failed (is UDP blocked by a firewall?)")
		v.sendError("webrtc", err)
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(15 * time.Second):
		err := errors.New("WebRTC did not connect within 15s (is UDP blocked by a firewall?)")
		v.sendError("webrtc", err)
		return err
	}

	var extID uint8
	for _, h := range sender.GetParameters().HeaderExtensions {
		if h.URI == playoutDelayURI {
			extID = uint8(h.ID)
		}
	}
	// min = max = 0: show every frame the moment it is decoded.
	playout, _ := (&rtp.PlayoutDelayExtension{}).Marshal()

	fps := v.srv.cfg.GameFPS
	rw := &rewriter{}
	failures := 0
	encPref := v.srv.cfg.GameEncoder
	for {
		idx := v.srv.Display()
		ds, err := v.srv.displays()
		if err != nil || idx >= len(ds) {
			return fmt.Errorf("display %d unavailable", idx)
		}
		d := ds[idx]
		capt, err := v.srv.cfg.Open(idx)
		if err != nil {
			v.sendError("capture", err)
			return err
		}
		first, w, h, err := firstNV12(ctx, capt)
		if err != nil {
			capt.Close()
			v.sendError("capture", err)
			return err
		}
		spec := video.Spec{
			FFmpeg: eng.ffmpeg, Width: w, Height: h, FPS: fps,
			BitrateKbps: v.srv.cfg.GameBitrateKbps, Encoder: encPref,
		}
		src, err := v.srv.startVideo(ctx, spec, first)
		if err != nil {
			capt.Close()
			v.srv.cfg.Logf("viewer #%d: game mode encoder: %v", v.id, err)
			v.sendError("encoder", err)
			return err
		}
		v.backend.Store(capture.Backend(capt) + " → " + src.Name())
		d.Width, d.Height = w, h
		if err := v.gameHello(d, idx, src.Name()); err != nil {
			src.Close()
			capt.Close()
			return err
		}
		rw.restart()
		feedCtx, stopFeed := context.WithCancel(ctx)
		resized := make(chan struct{})
		go feed(feedCtx, capt, src, w, h, fps, resized)
		reason := v.forward(ctx, src, track, rw, extID, playout, idx, keyframeWanted, failed, resized)
		stopFeed()
		src.Close()
		capt.Close()
		switch reason {
		case stopDone:
			return context.Cause(ctx)
		case stopFailed:
			return errors.New("WebRTC connection lost")
		case stopEncoderSlow:
			v.srv.cfg.Logf("viewer #%d: CPU encoder cannot keep up (>%.0f ms); switching to the GPU encoder", v.id, slowEncodeMs)
			encPref = video.AutoHardware
		case stopEncoderDied:
			if failures++; failures > 5 {
				err := fmt.Errorf("encoder keeps stopping: %s", lastLine(src.Err()))
				v.sendError("encoder", err)
				return err
			}
			v.srv.cfg.Logf("viewer #%d: encoder stopped (%s), restarting", v.id, lastLine(src.Err()))
			sleepCtx(ctx, 300*time.Millisecond)
		default:
			failures = 0 // display switch or keyframe request
		}
	}
}

type stopReason int

const (
	stopDone stopReason = iota
	stopFailed
	stopEncoderDied
	stopDisplayChanged
	stopKeyframe
	stopEncoderSlow
)

// A CPU encoder that stays this slow for slowFor is replaced by the GPU one.
const (
	slowEncodeMs = 30.0
	slowFor      = 2 * time.Second
)

// keyframeRestartGap rate-limits encoder restarts for keyframe requests;
// the regular two-second keyframe interval covers anything more frequent.
const keyframeRestartGap = 3 * time.Second

func (v *session) forward(ctx context.Context, src video.Source, track *webrtc.TrackLocalStaticRTP, rw *rewriter,
	extID uint8, playout []byte, idx int, keyframeWanted <-chan struct{}, failed <-chan struct{}, resized <-chan struct{}) stopReason {
	check := time.NewTicker(250 * time.Millisecond)
	defer check.Stop()
	started := time.Now()
	var slowSince time.Time
	canDowngrade := strings.Contains(src.Name(), "x264") && (v.srv.cfg.GameEncoder == "" || v.srv.cfg.GameEncoder == "auto")
	var p rtp.Packet
	for {
		select {
		case <-ctx.Done():
			return stopDone
		case <-failed:
			return stopFailed
		case <-resized:
			return stopDisplayChanged
		case <-check.C:
			if v.srv.Display() != idx {
				return stopDisplayChanged
			}
			enc := src.EncodeMs()
			v.statsMu.Lock()
			v.encodeMs = enc
			v.statsMu.Unlock()
			if canDowngrade && time.Since(started) > time.Second {
				switch {
				case enc < slowEncodeMs:
					slowSince = time.Time{}
				case slowSince.IsZero():
					slowSince = time.Now()
				case time.Since(slowSince) > slowFor:
					return stopEncoderSlow
				}
			}
		case <-keyframeWanted:
			if time.Since(started) > keyframeRestartGap {
				return stopKeyframe
			}
		case raw, ok := <-src.Packets():
			if !ok {
				return stopEncoderDied
			}
			if err := p.Unmarshal(raw); err != nil {
				continue
			}
			rw.apply(&p, time.Now())
			if extID != 0 {
				p.Header.SetExtension(extID, playout)
			}
			// Write errors surface as a failed connection on the next pass.
			_ = track.WriteRTP(&p)
			v.statsMu.Lock()
			v.bytes += int64(len(raw))
			if p.Marker {
				v.frames++
			}
			v.statsMu.Unlock()
		}
	}
}

func (s *Server) startVideo(ctx context.Context, spec video.Spec, first []byte) (video.Source, error) {
	if s.cfg.StartVideo != nil {
		return s.cfg.StartVideo(ctx, spec, first)
	}
	return video.Start(ctx, spec, video.Pick(video.Encoders(), spec.Encoder), first, nil)
}

// firstNV12 grabs the first frame (event-driven capturers return the full
// screen on the first call) and converts it to prime the encoder.
func firstNV12(ctx context.Context, capt capture.Capturer) ([]byte, int, int, error) {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, 0, 0, err
		}
		f, err := capt.Capture()
		if err != nil {
			if errors.Is(err, capture.ErrNoChange) {
				continue
			}
			return nil, 0, 0, err
		}
		w, h := video.EvenSize(f.Width, f.Height)
		buf := make([]byte, video.NV12Size(w, h))
		video.ToNV12(buf, f.Pix, f.Stride, w, h, f.BGRA)
		return buf, w, h, nil
	}
	return nil, 0, 0, errors.New("no frame from the display within 3s")
}

// feed captures, converts and submits frames until ctx ends. Capture is
// event-driven: an idle screen costs nothing, a moving one is sampled at up
// to fps. It closes resized if the display changes size.
func feed(ctx context.Context, capt capture.Capturer, src video.Source, w, h, fps int, resized chan<- struct{}) {
	interval := time.Second / time.Duration(max(fps, 1))
	var last time.Time
	for ctx.Err() == nil {
		if wait := time.Until(last.Add(interval)); wait > 0 {
			sleepCtx(ctx, wait)
		}
		f, err := capt.Capture()
		if err != nil {
			if !errors.Is(err, capture.ErrNoChange) {
				sleepCtx(ctx, 100*time.Millisecond)
			}
			continue
		}
		if fw, fh := video.EvenSize(f.Width, f.Height); fw != w || fh != h {
			close(resized)
			return
		}
		last = time.Now()
		buf := src.Buffer()
		video.ToNV12(buf, f.Pix, f.Stride, w, h, f.BGRA)
		src.Submit(buf)
	}
}

func lastLine(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\n' {
			return s[i+1:]
		}
	}
	return s
}
