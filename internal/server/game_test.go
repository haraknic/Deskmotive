package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"github.com/haraknic/Deskmotive/internal/protocol"
	"github.com/haraknic/Deskmotive/internal/video"
)

// fakeSource stands in for FFmpeg: it emits one tiny RTP "frame" every few
// milliseconds with its own (arbitrary) sequence numbers and timestamps.
type fakeSource struct {
	packets chan []byte
	done    chan struct{}
	once    sync.Once
	spec    video.Spec
	frames  sync.WaitGroup
}

func startFakeSource(spec video.Spec, seqBase uint16) *fakeSource {
	f := &fakeSource{packets: make(chan []byte, 64), done: make(chan struct{}), spec: spec}
	f.frames.Add(1)
	go func() {
		defer f.frames.Done()
		defer close(f.packets)
		seq := seqBase
		ts := uint32(123456)
		for {
			select {
			case <-f.done:
				return
			case <-time.After(5 * time.Millisecond):
			}
			p := rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: seq, Timestamp: ts, Marker: true, SSRC: 42},
				Payload: []byte{0x65, 0x88, 0x84, 0x00, 0x33}, // an IDR slice NAL header + bytes
			}
			b, _ := p.Marshal()
			select {
			case f.packets <- b:
			case <-f.done:
				return
			}
			seq++
			ts += 3000
		}
	}()
	return f
}

func (f *fakeSource) Packets() <-chan []byte { return f.packets }
func (f *fakeSource) Done() <-chan struct{}  { return f.done }
func (f *fakeSource) Name() string           { return "fake encoder" }
func (f *fakeSource) Err() string            { return "" }
func (f *fakeSource) Buffer() []byte {
	return make([]byte, video.NV12Size(f.spec.Width, f.spec.Height))
}
func (f *fakeSource) Submit([]byte)     {}
func (f *fakeSource) EncodeMs() float64 { return 4.2 }
func (f *fakeSource) Close() {
	f.once.Do(func() { close(f.done) })
	f.frames.Wait()
}

func gameServer(t *testing.T, start func(context.Context, video.Spec, []byte) (video.Source, error)) (*Server, string) {
	t.Helper()
	srv, ts, _ := newTestServer(t, func(c *Config) {
		c.GameUDP = "127.0.0.1:0"
		c.StartVideo = start
	})
	return srv, ts.URL
}

func dialGame(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+base[len("http"):]+"/ws?code=123456&mode=game", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// readJSON returns the next text message of the given type.
func readJSON(t *testing.T, conn *websocket.Conn, typ string, into any) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %q: %v", typ, err)
		}
		if kind != websocket.TextMessage {
			continue
		}
		var m struct{ Type string }
		json.Unmarshal(data, &m)
		if m.Type == typ {
			json.Unmarshal(data, into)
			return
		}
		if m.Type == "error" && typ != "error" {
			t.Fatalf("server error while waiting for %q: %s", typ, data)
		}
	}
}

// browserPeer is a pion PeerConnection configured like a browser viewer.
func browserPeer(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	return pc
}

func TestGameModeStreamsOverWebRTC(t *testing.T) {
	var mu sync.Mutex
	var specs []video.Spec
	_, base := gameServer(t, func(ctx context.Context, spec video.Spec, first []byte) (video.Source, error) {
		if len(first) != video.NV12Size(spec.Width, spec.Height) {
			t.Errorf("priming frame is %d bytes for %dx%d", len(first), spec.Width, spec.Height)
		}
		mu.Lock()
		specs = append(specs, spec)
		mu.Unlock()
		return startFakeSource(spec, 60000), nil
	})

	info, err := http.Get(base + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	var meta struct{ GameMode bool }
	json.NewDecoder(info.Body).Decode(&meta)
	info.Body.Close()
	if !meta.GameMode {
		t.Fatal("/api/info should report Game mode as available")
	}

	conn := dialGame(t, base)
	var hello protocol.Hello
	readJSON(t, conn, "hello", &hello)
	if hello.Mode != "game" || hello.Width != 320 || hello.Height != 200 {
		t.Fatalf("hello = %+v", hello)
	}

	pc := browserPeer(t)
	type pkt struct {
		seq      uint16
		ts       uint32
		playout  bool
		received time.Time
	}
	got := make(chan pkt, 256)
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().MimeType != webrtc.MimeTypeH264 {
			t.Errorf("negotiated %s, want H264", track.Codec().MimeType)
		}
		var extID uint8
		for {
			p, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if extID == 0 {
				for _, id := range p.GetExtensionIDs() {
					extID = id
				}
			}
			select {
			case got <- pkt{p.SequenceNumber, p.Timestamp, extID != 0 && p.GetExtension(extID) != nil, time.Now()}:
			default:
			}
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	pc.SetLocalDescription(offer)
	<-gathered
	b, _ := json.Marshal(protocol.ClientMessage{Type: "webrtc-offer", SDP: pc.LocalDescription().SDP})
	conn.WriteMessage(websocket.TextMessage, b)

	var answer protocol.Answer
	readJSON(t, conn, "webrtc-answer", &answer)
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.SDP}); err != nil {
		t.Fatal(err)
	}

	var pkts []pkt
	timeout := time.After(15 * time.Second)
	for len(pkts) < 40 {
		select {
		case p := <-got:
			pkts = append(pkts, p)
		case <-timeout:
			t.Fatalf("received %d video packets over WebRTC, want 40", len(pkts))
		}
	}
	for i := 1; i < len(pkts); i++ {
		if pkts[i].seq != pkts[i-1].seq+1 {
			t.Fatalf("sequence jumps %d → %d", pkts[i-1].seq, pkts[i].seq)
		}
		if pkts[i].ts <= pkts[i-1].ts {
			t.Fatalf("timestamps not increasing: %d → %d", pkts[i-1].ts, pkts[i].ts)
		}
	}
	// Re-stamped from the wall clock: 90 kHz ticks track real elapsed time.
	first, last := pkts[0], pkts[len(pkts)-1]
	ticks := float64(last.ts-first.ts) / 90
	real := float64(last.received.Sub(first.received).Milliseconds())
	if ticks < real*0.5 || ticks > real*1.5+20 {
		t.Fatalf("RTP clock advanced %.0f ms over %.0f ms of real time", ticks, real)
	}
	if !pkts[len(pkts)-1].playout {
		t.Fatal("packets lack the playout-delay header extension")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(specs) == 0 || specs[0].Width != 320 || specs[0].Height != 200 || specs[0].FPS != 120 {
		t.Fatalf("encoder spec = %+v", specs)
	}
}

func TestGameModeEncoderFailureIsReported(t *testing.T) {
	_, base := gameServer(t, func(context.Context, video.Spec, []byte) (video.Source, error) {
		return nil, errors.New("no encoder worked")
	})
	conn := dialGame(t, base)
	var hello protocol.Hello
	readJSON(t, conn, "hello", &hello)

	pc := browserPeer(t)
	offer, _ := pc.CreateOffer(nil)
	gathered := webrtc.GatheringCompletePromise(pc)
	pc.SetLocalDescription(offer)
	<-gathered
	b, _ := json.Marshal(protocol.ClientMessage{Type: "webrtc-offer", SDP: pc.LocalDescription().SDP})
	conn.WriteMessage(websocket.TextMessage, b)
	var answer protocol.Answer
	readJSON(t, conn, "webrtc-answer", &answer)
	pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.SDP})

	var e protocol.ErrorMessage
	readJSON(t, conn, "error", &e)
	if e.Code != "encoder" {
		t.Fatalf("error = %+v, want code encoder", e)
	}
}

func TestRewriterKeepsSequenceAcrossRestarts(t *testing.T) {
	rw := &rewriter{}
	now := time.Unix(1000, 0)
	var out []rtp.Packet
	feed := func(seq uint16, ts uint32, d time.Duration) {
		now = now.Add(d)
		p := rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}}
		rw.apply(&p, now)
		out = append(out, p)
	}
	feed(100, 5000, 0)
	feed(101, 5000, time.Millisecond) // same frame: same timestamp
	feed(102, 8000, 8*time.Millisecond)
	rw.restart() // new encoder, unrelated numbering
	feed(9, 77, 8*time.Millisecond)
	feed(10, 77, time.Millisecond)

	for i := 1; i < len(out); i++ {
		if out[i].SequenceNumber != out[i-1].SequenceNumber+1 {
			t.Fatalf("seq %d → %d", out[i-1].SequenceNumber, out[i].SequenceNumber)
		}
	}
	if out[0].Timestamp != out[1].Timestamp || out[3].Timestamp != out[4].Timestamp {
		t.Fatal("packets of one frame must share a timestamp")
	}
	if !(out[2].Timestamp > out[1].Timestamp && out[3].Timestamp > out[2].Timestamp) {
		t.Fatalf("timestamps must increase across frames and restarts: %v %v %v", out[1].Timestamp, out[2].Timestamp, out[3].Timestamp)
	}
	// 9 ms of wall clock between the first and the 3rd frame = 810 ticks.
	if d := out[2].Timestamp - out[0].Timestamp; d < 800 || d > 830 {
		t.Fatalf("RTP time advanced %d ticks for 9 ms", d)
	}
}
