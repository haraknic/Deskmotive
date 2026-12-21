package server

import (
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/haraknic/Deskmotive/internal/certs"
	"github.com/haraknic/Deskmotive/internal/protocol"
)

// tlsServer runs a TLS-enabled server on a mixed listener.
func tlsServer(t *testing.T) (*Server, string) {
	t.Helper()
	cert, _, err := certs.LoadOrCreate(t.TempDir(), []string{"localhost", "127.0.0.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	srv, _, _ := newTestServer(t, func(c *Config) { c.TLS, c.CertFingerprint = true, cert.Fingerprint })
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := NewMixedListener(raw, TLSConfig(cert.TLS))
	hs := &http.Server{Handler: srv.Handler()}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close() })
	return srv, ln.Addr().String()
}

var insecure = &http.Client{
	Timeout:   5 * time.Second,
	Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func TestSamePortServesTLSAndLocalPlain(t *testing.T) {
	_, addr := tlsServer(t)
	resp, err := insecure.Get("https://" + addr + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("https: status %d, tls %+v", resp.StatusCode, resp.TLS)
	}
	// Plain HTTP from the PC itself (the dashboard) keeps working.
	resp, err = insecure.Get("http://" + addr + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("plain loopback: status %d", resp.StatusCode)
	}
}

func TestPlainHTTPFromLANIsRedirected(t *testing.T) {
	srv, _ := tlsServer(t)
	for _, path := range []string{"/", "/api/info", "/ws?code=123456", "/api/pair"} {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.168.1.50:5000"
		req.Host = "192.168.1.10:7777"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		wantPath, _, _ := strings.Cut(path, "?")
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "https://192.168.1.10:7777"+wantPath {
			t.Errorf("%s: %d → %q", path, rec.Code, rec.Header().Get("Location"))
		}
		if strings.Contains(rec.Body.String()+rec.Header().Get("Location"), "123456") {
			t.Errorf("%s: plain response leaked the pairing code", path)
		}
	}
}

func TestSilentClientDoesNotBlockOthers(t *testing.T) {
	_, addr := tlsServer(t)
	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	start := time.Now()
	resp, err := insecure.Get("https://" + addr + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("request took %v behind a silent connection", d)
	}
}

func TestStreamingOverWSS(t *testing.T) {
	srv, addr := tlsServer(t)
	d := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	conn, resp, err := d.Dial("wss://"+addr+"/ws?code=123456", nil)
	if err != nil {
		t.Fatalf("wss: %v (%v)", err, resp)
	}
	defer conn.Close()
	st := &stream{t: t, conn: conn}
	var hello protocol.Hello
	json.Unmarshal(st.until(isText("hello")), &hello)
	if hello.Width != 320 {
		t.Fatalf("hello = %+v", hello)
	}
	f, err := protocol.ParseFrame(st.until(isBinary(protocol.MsgFrame)))
	if err != nil || len(f.Tiles) == 0 {
		t.Fatalf("frame over TLS: %v", err)
	}
	if urls := srv.URLs(); len(urls) > 0 && !strings.HasPrefix(urls[0], "https://") {
		t.Fatalf("share URLs must be https: %v", urls)
	}
}
