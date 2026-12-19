package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/encoder"
	"github.com/haraknic/Deskmotive/internal/protocol"
)

type fakeHost struct {
	mu       sync.Mutex
	displays []capture.Display
	cursor   capture.Cursor
}

func newTestServer(t *testing.T, mutate func(*Config)) (*Server, *httptest.Server, *fakeHost) {
	t.Helper()
	fh := &fakeHost{
		displays: []capture.Display{
			{Index: 0, Width: 320, Height: 200, Primary: true},
			{Index: 1, X: 320, Width: 256, Height: 160},
		},
		cursor: capture.Cursor{X: 340, Y: 10, Shape: capture.CursorText, Visible: true},
	}
	cfg := Config{
		Code:    "123456",
		Display: 0,
		FPS:     120,
		Mode:    encoder.ModeAuto,
		Version: "test",
		Displays: func() ([]capture.Display, error) {
			fh.mu.Lock()
			defer fh.mu.Unlock()
			return append([]capture.Display(nil), fh.displays...), nil
		},
		Open: func(i int) (capture.Capturer, error) {
			fh.mu.Lock()
			d := fh.displays[i]
			fh.mu.Unlock()
			return capture.NewSynthetic(d.Width, d.Height), nil
		},
		Cursor: func() (capture.Cursor, error) {
			fh.mu.Lock()
			defer fh.mu.Unlock()
			return fh.cursor, nil
		},
		Logf: t.Logf,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	s := New(cfg)
	ts := httptest.NewServer(s.Handler())
	// Cleanups run last-in first-out: viewers are gone (and done logging)
	// before the test ends.
	t.Cleanup(ts.Close)
	t.Cleanup(s.Close)
	return s, ts, fh
}

func dial(t *testing.T, ts *httptest.Server, code string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?code=" + code
	return websocket.DefaultDialer.Dial(url, nil)
}

type stream struct {
	t    *testing.T
	conn *websocket.Conn
}

// next returns the next message, failing the test after a timeout.
func (s *stream) next() (int, []byte) {
	s.t.Helper()
	s.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, data, err := s.conn.ReadMessage()
	if err != nil {
		s.t.Fatalf("read: %v", err)
	}
	return kind, data
}

// until skips messages until pick returns true.
func (s *stream) until(pick func(kind int, data []byte) bool) []byte {
	s.t.Helper()
	for i := 0; i < 500; i++ {
		kind, data := s.next()
		if pick(kind, data) {
			return data
		}
	}
	s.t.Fatal("expected message never arrived")
	return nil
}

func isText(typ string) func(int, []byte) bool {
	return func(kind int, data []byte) bool {
		if kind != websocket.TextMessage {
			return false
		}
		var m struct{ Type string }
		json.Unmarshal(data, &m)
		return m.Type == typ
	}
}

func isBinary(msgType byte) func(int, []byte) bool {
	return func(kind int, data []byte) bool {
		return kind == websocket.BinaryMessage && len(data) > 0 && data[0] == msgType
	}
}

func (s *stream) ack(f protocol.Frame) {
	s.t.Helper()
	b, _ := json.Marshal(protocol.ClientMessage{Type: "ack", ID: f.ID, TimestampMs: f.TimestampMs})
	if err := s.conn.WriteMessage(websocket.TextMessage, b); err != nil {
		s.t.Fatal(err)
	}
}

func decodeTile(t *testing.T, tile protocol.Tile) image.Image {
	t.Helper()
	var img image.Image
	var err error
	if tile.Codec == protocol.CodecPNG {
		img, err = png.Decode(bytes.NewReader(tile.Data))
	} else {
		img, err = jpeg.Decode(bytes.NewReader(tile.Data))
	}
	if err != nil {
		t.Fatalf("tile does not decode: %v", err)
	}
	return img
}

func TestWrongCodeIsRejected(t *testing.T) {
	_, ts, _ := newTestServer(t, nil)
	_, resp, err := dial(t, ts, "000000")
	if err == nil {
		t.Fatal("connected with a wrong code")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("want 401, got %v", resp)
	}
}

func TestStreamingSession(t *testing.T) {
	srv, ts, _ := newTestServer(t, nil)
	conn, _, err := dial(t, ts, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st := &stream{t: t, conn: conn}

	var hello protocol.Hello
	json.Unmarshal(st.until(isText("hello")), &hello)
	if hello.Width != 320 || hello.Height != 200 || hello.Version != protocol.Version || hello.App != AppName {
		t.Fatalf("bad hello %+v", hello)
	}

	// First frame is a keyframe covering the whole display.
	f, err := protocol.ParseFrame(st.until(isBinary(protocol.MsgFrame)))
	if err != nil {
		t.Fatal(err)
	}
	area := 0
	for _, tile := range f.Tiles {
		img := decodeTile(t, tile)
		if img.Bounds().Dx() != int(tile.W) || img.Bounds().Dy() != int(tile.H) {
			t.Fatalf("tile %+v decodes to %v", tile, img.Bounds())
		}
		area += int(tile.W) * int(tile.H)
	}
	if area != 320*200 {
		t.Fatalf("keyframe covers %d px, want %d", area, 320*200)
	}
	st.ack(f)

	// Subsequent frames only carry the moving square.
	f2, err := protocol.ParseFrame(st.until(isBinary(protocol.MsgFrame)))
	if err != nil {
		t.Fatal(err)
	}
	if f2.ID <= f.ID {
		t.Fatalf("frame ids not increasing: %d then %d", f.ID, f2.ID)
	}
	delta := 0
	for _, tile := range f2.Tiles {
		delta += int(tile.W) * int(tile.H)
	}
	if delta == 0 || delta >= 320*200 {
		t.Fatalf("delta frame covers %d px; want a partial update", delta)
	}
	st.ack(f2)

	// The viewer shows up on the dashboard.
	if vs := srv.Viewers(); len(vs) != 1 || vs[0].Backend != "synthetic" {
		t.Fatalf("viewers = %+v", vs)
	}
}

func TestCursorIsRelativeToSharedDisplay(t *testing.T) {
	srv, ts, _ := newTestServer(t, nil)
	if err := srv.SetDisplay(1); err != nil {
		t.Fatal(err)
	}
	conn, _, err := dial(t, ts, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st := &stream{t: t, conn: conn}
	c, err := protocol.ParseCursor(st.until(isBinary(protocol.MsgCursor)))
	if err != nil {
		t.Fatal(err)
	}
	// Desktop (340,10) is (20,10) on display 1, which starts at x=320.
	if c.X != 20 || c.Y != 10 || !c.Visible || c.Shape != byte(capture.CursorText) {
		t.Fatalf("cursor = %+v", c)
	}
}

func TestFlowControlCapsFramesInFlight(t *testing.T) {
	_, ts, _ := newTestServer(t, nil)
	conn, _, err := dial(t, ts, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	frames := 0
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		conn.SetReadDeadline(deadline)
		kind, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		if kind == websocket.BinaryMessage && data[0] == protocol.MsgFrame {
			frames++
		}
	}
	if frames != maxInFlight {
		t.Fatalf("received %d frames without acking; want exactly %d", frames, maxInFlight)
	}
}

func TestDisplaySwitchSendsNewHello(t *testing.T) {
	srv, ts, _ := newTestServer(t, nil)
	conn, _, err := dial(t, ts, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st := &stream{t: t, conn: conn}
	st.until(isText("hello"))
	f, _ := protocol.ParseFrame(st.until(isBinary(protocol.MsgFrame)))
	if err := srv.SetDisplay(1); err != nil {
		t.Fatal(err)
	}
	st.ack(f)
	var hello protocol.Hello
	json.Unmarshal(st.until(isText("hello")), &hello)
	if hello.Display != 1 || hello.Width != 256 || hello.Height != 160 {
		t.Fatalf("hello after switch = %+v", hello)
	}
	if err := srv.SetDisplay(7); err == nil {
		t.Fatal("switching to a missing display should fail")
	}
}

func TestStatsAreSent(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 1s stats tick")
	}
	_, ts, _ := newTestServer(t, nil)
	conn, _, err := dial(t, ts, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st := &stream{t: t, conn: conn}
	var stats protocol.Stats
	json.Unmarshal(st.until(func(kind int, data []byte) bool {
		if kind == websocket.BinaryMessage && data[0] == protocol.MsgFrame {
			f, _ := protocol.ParseFrame(data)
			st.ack(f)
			return false
		}
		return isText("stats")(kind, data)
	}), &stats)
	if stats.FPS <= 0 || stats.Kbps <= 0 {
		t.Fatalf("stats look empty: %+v", stats)
	}
}

func TestNoAuthAllowsAnyCode(t *testing.T) {
	_, ts, _ := newTestServer(t, func(c *Config) { c.NoAuth = true })
	conn, _, err := dial(t, ts, "")
	if err != nil {
		t.Fatalf("no-auth server rejected viewer: %v", err)
	}
	conn.Close()
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestPairEndpoint(t *testing.T) {
	_, ts, _ := newTestServer(t, nil)
	if r := post(t, ts.URL+"/api/pair", `{"code":"123456"}`); r.StatusCode != 200 {
		t.Fatalf("right code: %d", r.StatusCode)
	}
	if r := post(t, ts.URL+"/api/pair", `{"code":"1"}`); r.StatusCode != 401 {
		t.Fatalf("wrong code: %d", r.StatusCode)
	}
	if r := post(t, ts.URL+"/api/pair", `not json`); r.StatusCode != 400 {
		t.Fatalf("bad body: %d", r.StatusCode)
	}
	var last int
	for i := 0; i < maxFailures; i++ {
		last = post(t, ts.URL+"/api/pair", `{"code":"2"}`).StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("lockout: got %d", last)
	}
}

func TestInfoAndStaticFiles(t *testing.T) {
	_, ts, _ := newTestServer(t, nil)
	resp, err := http.Get(ts.URL + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		App          string
		Version      string
		AuthRequired bool
	}
	json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if info.App != AppName || info.Version != "test" || !info.AuthRequired {
		t.Fatalf("info = %+v", info)
	}
	// The pairing code must never leak through public endpoints.
	for _, path := range []string{"/", "/api/info", "/viewer.js"} {
		r, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		buf.ReadFrom(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("%s: status %d", path, r.StatusCode)
		}
		if strings.Contains(buf.String(), "123456") {
			t.Fatalf("%s leaks the pairing code", path)
		}
		if path == "/" && r.Header.Get("Content-Security-Policy") == "" {
			t.Fatal("viewer page has no CSP")
		}
	}
}

func TestDashboardIsLoopbackOnly(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	h := srv.Handler()
	for _, tc := range []struct {
		remote, host string
		want         int
	}{
		{"127.0.0.1:5000", "127.0.0.1:7777", 200},
		{"[::1]:5000", "localhost:7777", 200},
		{"192.168.1.50:5000", "192.168.1.10:7777", 403},
		{"127.0.0.1:5000", "evil.example:7777", 403}, // DNS rebinding
	} {
		for _, path := range []string{"/host", "/api/host/state"} {
			req := httptest.NewRequest("GET", path, nil)
			req.RemoteAddr = tc.remote
			req.Host = tc.host
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("%s from %s (Host %s): got %d want %d", path, tc.remote, tc.host, rec.Code, tc.want)
			}
		}
	}

	req := httptest.NewRequest("GET", "/api/host/state", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Host = "127.0.0.1"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var state struct {
		Code     string
		Display  int
		Displays []capture.Display
	}
	json.Unmarshal(rec.Body.Bytes(), &state)
	if state.Code != "123456" || len(state.Displays) != 2 {
		t.Fatalf("state = %+v", state)
	}

	switchTo := func(index string, withHeader bool) int {
		req := httptest.NewRequest("POST", "/api/host/display", strings.NewReader(`{"index":`+index+`}`))
		req.RemoteAddr = "127.0.0.1:1"
		req.Host = "127.0.0.1"
		if withHeader {
			req.Header.Set(csrfHeader, "1")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	// A cross-site form post cannot add the custom header: refused.
	if code := switchTo("1", false); code != http.StatusForbidden || srv.Display() != 0 {
		t.Fatalf("CSRF request: status %d, display=%d", code, srv.Display())
	}
	if code := switchTo("1", true); code != 200 || srv.Display() != 1 {
		t.Fatalf("display switch: %d, display=%d", code, srv.Display())
	}
	if code := switchTo("9", true); code != http.StatusBadRequest {
		t.Fatalf("missing display: %d", code)
	}
}

func TestQuitFromDashboard(t *testing.T) {
	quit := make(chan struct{})
	srv, _, _ := newTestServer(t, func(c *Config) { c.OnQuit = func() { close(quit) } })
	req := httptest.NewRequest("POST", "/api/host/quit", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Host = "localhost"
	req.Header.Set(csrfHeader, "1")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("quit: %d", rec.Code)
	}
	select {
	case <-quit:
	case <-time.After(time.Second):
		t.Fatal("OnQuit was not called")
	}
}

func TestAdvertiseOverridesURLs(t *testing.T) {
	srv, _, _ := newTestServer(t, func(c *Config) { c.Advertise = "192.168.1.42"; c.Port = 7777 })
	if urls := srv.URLs(); len(urls) != 1 || urls[0] != "http://192.168.1.42:7777/" {
		t.Fatalf("URLs = %v", urls)
	}
}

func TestCloseDisconnectsViewers(t *testing.T) {
	srv, ts, _ := newTestServer(t, nil)
	conn, _, err := dial(t, ts, "123456")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st := &stream{t: t, conn: conn}
	st.until(isText("hello"))
	done := make(chan struct{})
	go func() { srv.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not return")
	}
	if n := len(srv.Viewers()); n != 0 {
		t.Fatalf("%d viewers still registered after Close", n)
	}
	if _, _, err := dial(t, ts, "123456"); err == nil {
		t.Fatal("a closed server accepted a new viewer")
	}
}

func TestShareURL(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	if got := srv.ShareURL("http://192.168.1.2:7777/"); got != "http://192.168.1.2:7777/#code=123456" {
		t.Fatalf("ShareURL = %q", got)
	}
	open, _, _ := newTestServer(t, func(c *Config) { c.NoAuth = true })
	if got := open.ShareURL("http://x/"); got != "http://x/" {
		t.Fatalf("no-auth ShareURL = %q", got)
	}
}
