// Package server streams a display to browser viewers over WebSockets and
// hosts the local control dashboard.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/haraknic/Deskmotive/internal/capture"
	"github.com/haraknic/Deskmotive/internal/encoder"
	"github.com/haraknic/Deskmotive/internal/netinfo"
	"github.com/haraknic/Deskmotive/internal/update"
	"github.com/haraknic/Deskmotive/internal/video"
	"github.com/haraknic/Deskmotive/web"
)

// AppName is shown in UIs and protocol hellos.
const AppName = "Deskmotive"

// Config controls a Server. Zero values get sensible defaults.
type Config struct {
	Port    int
	Display int
	FPS     int
	Quality int
	Mode    encoder.Mode
	Code    string
	NoAuth  bool
	Version string
	// Advertise overrides the auto-detected LAN address shown to users
	// (an IP or host name, without scheme or port).
	Advertise string
	// TLS marks that the listener encrypts LAN traffic; plain HTTP from
	// other machines is then redirected to https. CertFingerprint is shown
	// on the dashboard so the certificate can be checked in the browser.
	TLS             bool
	CertFingerprint string

	// Game mode (hardware H.264 over WebRTC).
	DefaultMode     string // "desktop" (default) or "game"
	FFmpeg          string // explicit FFmpeg path; found automatically if empty
	GameFPS         int
	GameBitrateKbps int
	GameUDP         string // UDP listen address; ":<Port>" if empty
	GameEncoder     string // "auto" or amf, nvenc, qsv, x264, mf, vaapi

	// Hooks, replaceable for tests and demo mode.
	Open     func(index int) (capture.Capturer, error)
	Displays func() ([]capture.Display, error)
	Cursor   func() (capture.Cursor, error)
	Logf     func(format string, args ...any)
	// OnQuit is called when "Stop" is pressed on the dashboard.
	OnQuit func()
	// Updater, when set, is shown on the dashboard; OnUpdate installs a
	// downloaded update (and restarts Deskmotive).
	Updater  Updater
	OnUpdate func() error
	// StartVideo replaces the FFmpeg encoder (tests).
	StartVideo func(ctx context.Context, spec video.Spec, first []byte) (video.Source, error)
}

// Server is the Deskmotive host.
type Server struct {
	cfg      Config
	pairing  *Pairing
	display  atomic.Int32
	upgrader websocket.Upgrader
	mux      *http.ServeMux
	started  time.Time

	mu      sync.Mutex
	viewers map[int]*session
	nextID  int
	closed  bool
	active  sync.WaitGroup // one per running viewer session

	hub *captureHub

	gameOnce sync.Once
	game     *gameEngine
	gameErr  error

	dispMu   sync.Mutex
	dispList []capture.Display
	dispErr  error
	dispAt   time.Time
}

// displays returns the monitor list, cached briefly because the cursor loop
// asks for it 125 times a second.
func (s *Server) displays() ([]capture.Display, error) {
	s.dispMu.Lock()
	defer s.dispMu.Unlock()
	if time.Since(s.dispAt) > time.Second {
		s.dispList, s.dispErr = s.cfg.Displays()
		s.dispAt = time.Now()
	}
	return s.dispList, s.dispErr
}

// New builds a server from cfg.
func New(cfg Config) *Server {
	if cfg.FPS <= 0 {
		cfg.FPS = 60
	}
	cfg.FPS = min(cfg.FPS, 240)
	if cfg.Quality <= 0 {
		cfg.Quality = 80
	}
	if cfg.Port == 0 {
		cfg.Port = 7777
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	if cfg.Open == nil {
		cfg.Open = capture.Open
	}
	if cfg.Displays == nil {
		cfg.Displays = capture.Displays
	}
	if cfg.Cursor == nil {
		cfg.Cursor = capture.CursorPosition
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.GameFPS <= 0 {
		cfg.GameFPS = 120
	}
	cfg.GameFPS = min(cfg.GameFPS, 240)
	if cfg.GameBitrateKbps <= 0 {
		cfg.GameBitrateKbps = 30000
	}
	if cfg.DefaultMode != "game" {
		cfg.DefaultMode = "desktop"
	}
	s := &Server{
		cfg:     cfg,
		pairing: NewPairing(cfg.Code, cfg.NoAuth),
		started: time.Now(),
		viewers: map[int]*session{},
		upgrader: websocket.Upgrader{
			ReadBufferSize:    4 << 10,
			WriteBufferSize:   256 << 10,
			EnableCompression: false, // pixels are already compressed
		},
	}
	s.hub = newCaptureHub(cfg.Open, max(cfg.FPS, cfg.GameFPS))
	s.display.Store(int32(cfg.Display))
	s.routes()
	return s
}

// Pairing exposes the pairing guard (for printing the code).
func (s *Server) Pairing() *Pairing { return s.pairing }

// Config returns the effective configuration.
func (s *Server) Config() Config { return s.cfg }

// Display returns the index of the display currently being shared.
func (s *Server) Display() int { return int(s.display.Load()) }

// SetDisplay switches the shared display. Connected viewers follow along.
func (s *Server) SetDisplay(i int) error {
	ds, err := s.cfg.Displays()
	if err != nil {
		return err
	}
	if i < 0 || i >= len(ds) {
		return fmt.Errorf("display %d does not exist", i)
	}
	s.display.Store(int32(i))
	return nil
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	if !s.cfg.TLS {
		return s.mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil && !netinfo.IsLoopbackHost(r.RemoteAddr) {
			// Never answer a LAN client in the clear: send it to https.
			// Path only and an empty body, so nothing from the request (a
			// pairing code in a query string) is echoed back unencrypted.
			w.Header().Set("Location", "https://"+r.Host+r.URL.EscapedPath())
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusPermanentRedirect)
			return
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) scheme() string {
	if s.cfg.TLS {
		return "https"
	}
	return "http"
}

func (s *Server) routes() {
	sub, err := fs.Sub(web.FS, "static")
	if err != nil {
		panic(err)
	}
	files := http.FileServer(http.FS(sub))
	m := http.NewServeMux()
	m.Handle("GET /", withHeaders(files))
	m.HandleFunc("GET /api/info", s.handleInfo)
	m.HandleFunc("GET /ws", s.handleWS)
	m.HandleFunc("POST /api/pair", s.handlePair)
	m.Handle("GET /host", s.localOnly(withHeaders(serveFile(sub, "host.html"))))
	m.Handle("GET /api/host/state", s.localOnly(http.HandlerFunc(s.handleHostState)))
	m.Handle("POST /api/host/display", s.localOnly(http.HandlerFunc(s.handleHostDisplay)))
	m.Handle("GET /api/host/qr.png", s.localOnly(http.HandlerFunc(s.handleQR)))
	m.Handle("POST /api/host/quit", s.localOnly(http.HandlerFunc(s.handleQuit)))
	m.Handle("POST /api/host/update/check", s.localOnly(http.HandlerFunc(s.handleUpdateCheck)))
	m.Handle("POST /api/host/update/install", s.localOnly(http.HandlerFunc(s.handleUpdateInstall)))
	s.mux = m
}

func withHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Cache-Control", "no-cache")
		hd.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' blob: data:; connect-src 'self' ws: wss:; style-src 'self'; script-src 'self'; frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

func serveFile(fsys fs.FS, name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	})
}

// localOnly restricts the dashboard to this machine. The Host header is
// checked too, which defeats DNS-rebinding tricks from LAN web pages, and
// state-changing requests need a custom header, which browsers will not let
// other websites send without a CORS preflight we never approve (CSRF).
func (s *Server) localOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !netinfo.IsLoopbackHost(r.RemoteAddr) || !netinfo.IsLoopbackHost(r.Host) {
			http.Error(w, "the Deskmotive dashboard is only available on the host machine", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get(csrfHeader) != "1" {
			http.Error(w, "missing "+csrfHeader+" header", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

const csrfHeader = "X-Deskmotive"

// Updater is what the dashboard needs from the updater.
type Updater interface {
	Status() update.Status
	CheckNow()
}

func (s *Server) updateStatus() any {
	if s.cfg.Updater == nil {
		return nil
	}
	return s.cfg.Updater.Status()
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Updater == nil {
		http.Error(w, "updates are disabled", http.StatusNotFound)
		return
	}
	s.cfg.Updater.CheckNow()
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OnUpdate == nil {
		http.Error(w, "updates are disabled", http.StatusNotFound)
		return
	}
	if err := s.cfg.OnUpdate(); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.cfg.Logf("installing update from the dashboard; Deskmotive will restart")
	writeJSON(w, map[string]any{"installing": true})
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"stopping": s.cfg.OnQuit != nil})
	if s.cfg.OnQuit != nil {
		s.cfg.Logf("stop requested from the dashboard")
		go s.cfg.OnQuit()
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"app":          AppName,
		"version":      s.cfg.Version,
		"authRequired": s.pairing.Required(),
		"gameMode":     s.GameAvailable(),
		"defaultMode":  s.cfg.DefaultMode,
	})
}

// URLs lists the addresses viewers can open, best guess first.
func (s *Server) URLs() []string {
	if s.cfg.Advertise != "" {
		return []string{fmt.Sprintf("%s://%s/", s.scheme(), net.JoinHostPort(s.cfg.Advertise, strconv.Itoa(s.cfg.Port)))}
	}
	var out []string
	for _, a := range netinfo.LANAddrs() {
		out = append(out, fmt.Sprintf("%s://%s:%d/", s.scheme(), a.IP, s.cfg.Port))
	}
	return out
}

// ShareURL appends the pairing code so a scanned QR code connects instantly.
func (s *Server) ShareURL(base string) string {
	if !s.pairing.Required() {
		return base
	}
	return base + "#code=" + s.pairing.Code()
}

// ViewerInfo is the dashboard view of one connected viewer.
type ViewerInfo struct {
	ID        int     `json:"id"`
	Remote    string  `json:"remote"`
	Since     string  `json:"since"`
	FPS       float64 `json:"fps"`
	Kbps      float64 `json:"kbps"`
	LatencyMs float64 `json:"latencyMs"`
	EncodeMs  float64 `json:"encodeMs"`
	Backend   string  `json:"backend"`
	Mode      string  `json:"mode"`
}

// Viewers returns a snapshot of connected viewers.
func (s *Server) Viewers() []ViewerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ViewerInfo, 0, len(s.viewers))
	for _, v := range s.viewers {
		out = append(out, v.info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Server) handleHostState(w http.ResponseWriter, r *http.Request) {
	ds, err := s.displays()
	if err != nil {
		ds = nil
	}
	urls := s.URLs()
	writeJSON(w, map[string]any{
		"app":          AppName,
		"version":      s.cfg.Version,
		"code":         s.pairing.Code(),
		"authRequired": s.pairing.Required(),
		"tls":          s.cfg.TLS,
		"fingerprint":  s.cfg.CertFingerprint,
		"urls":         urls,
		"port":         s.cfg.Port,
		"display":      s.Display(),
		"displays":     ds,
		"viewers":      s.Viewers(),
		"fps":          s.cfg.FPS,
		"quality":      s.cfg.Quality,
		"codec":        s.cfg.Mode.String(),
		"uptimeSec":    int(time.Since(s.started).Seconds()),
		"update":       s.updateStatus(),
	})
}

func (s *Server) handleHostDisplay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Index int `json:"index"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.SetDisplay(body.Index); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.cfg.Logf("sharing display #%d", body.Index)
	writeJSON(w, map[string]any{"display": body.Index})
}

func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	urls := s.URLs()
	i, _ := strconv.Atoi(r.URL.Query().Get("i"))
	if i < 0 || i >= len(urls) {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(s.ShareURL(urls[i]), qrcode.Medium, 320)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(png)
}

// handlePair lets the viewer validate a code before opening the socket
// (browsers hide the HTTP status of a failed WebSocket handshake).
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch s.pairing.Check(clientIP(r), body.Code) {
	case Denied:
		http.Error(w, "wrong pairing code", http.StatusUnauthorized)
	case LockedOut:
		http.Error(w, "too many wrong codes, try again in a minute", http.StatusTooManyRequests)
	default:
		writeJSON(w, map[string]any{"ok": true})
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	switch s.pairing.Check(ip, r.URL.Query().Get("code")) {
	case Denied:
		s.cfg.Logf("rejected viewer %s: wrong pairing code", ip)
		http.Error(w, "wrong pairing code", http.StatusUnauthorized)
		return
	case LockedOut:
		http.Error(w, "too many wrong codes, try again in a minute", http.StatusTooManyRequests)
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		http.Error(w, "Deskmotive is shutting down", http.StatusServiceUnavailable)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // the upgrader already replied
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		conn.Close()
		return
	}
	s.nextID++
	mode := r.URL.Query().Get("mode")
	if mode != "game" && mode != "desktop" {
		mode = s.cfg.DefaultMode
	}
	sess := newSession(s, s.nextID, conn, ip, mode)
	s.viewers[sess.id] = sess
	s.active.Add(1)
	s.mu.Unlock()
	defer s.active.Done()
	s.cfg.Logf("viewer #%d connected from %s", sess.id, ip)

	err = sess.run()

	s.mu.Lock()
	delete(s.viewers, sess.id)
	s.mu.Unlock()
	if err != nil && !isClosedErr(err) {
		s.cfg.Logf("viewer #%d disconnected: %v", sess.id, err)
	} else {
		s.cfg.Logf("viewer #%d disconnected", sess.id)
	}
}

// Close disconnects every viewer and waits for their sessions to finish.
// WebSocket connections are hijacked from net/http, so http.Server.Shutdown
// alone neither closes nor waits for them.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	for _, v := range s.viewers {
		v.conn.Close()
	}
	s.mu.Unlock()
	s.active.Wait()
	s.closeGame()
}

func isClosedErr(err error) bool {
	return websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, errSessionDone)
}
