package server

import (
	"crypto/tls"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/haraknic/Deskmotive/internal/certs"
)

// BenchmarkFrameRoundTrip compares a 200 KB frame echoed over a plain
// WebSocket and over WSS (TLS 1.3), to show what encryption costs per frame.
func BenchmarkFrameRoundTrip(b *testing.B) {
	cert, _, err := certs.LoadOrCreate(b.TempDir(), []string{"127.0.0.1"}, time.Now())
	if err != nil {
		b.Fatal(err)
	}
	up := websocket.Upgrader{}
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			k, m, err := c.ReadMessage()
			if err != nil || c.WriteMessage(k, m) != nil {
				return
			}
		}
	})
	frame := make([]byte, 200<<10)
	for _, tc := range []struct {
		name string
		tls  bool
	}{{"plain", false}, {"tls", true}} {
		b.Run(tc.name, func(b *testing.B) {
			raw, _ := net.Listen("tcp", "127.0.0.1:0")
			var cfg *tls.Config
			scheme := "ws"
			if tc.tls {
				cfg, scheme = TLSConfig(cert.TLS), "wss"
			}
			hs := &http.Server{Handler: echo}
			go hs.Serve(NewMixedListener(raw, cfg))
			defer hs.Close()
			d := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
			c, _, err := d.Dial(scheme+"://"+raw.Addr().String()+"/", nil)
			if err != nil {
				b.Fatal(err)
			}
			defer c.Close()
			b.SetBytes(int64(len(frame)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				c.WriteMessage(websocket.BinaryMessage, frame)
				if _, _, err := c.ReadMessage(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
