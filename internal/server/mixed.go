package server

import (
	"bufio"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// MixedListener serves TLS and plain HTTP on the same port. It peeks at the
// first byte of every connection: 0x16 starts a TLS handshake, anything
// else is plain HTTP. Plain HTTP is still answered on the PC itself (the
// dashboard at http://127.0.0.1) but the server redirects LAN clients to
// https, so nothing crosses the network unencrypted.
//
// Classification runs in its own goroutine per connection, so a client that
// connects and sends nothing cannot stall Accept for everyone else.
type MixedListener struct {
	net.Listener
	tls   *tls.Config
	conns chan net.Conn
	errc  chan error
	done  chan struct{}
	once  sync.Once
}

// sniffTimeout bounds how long a new connection may stay silent.
const sniffTimeout = 10 * time.Second

// NewMixedListener wraps ln. With a nil config every connection is plain.
func NewMixedListener(ln net.Listener, cfg *tls.Config) *MixedListener {
	m := &MixedListener{Listener: ln, tls: cfg, conns: make(chan net.Conn), errc: make(chan error, 1), done: make(chan struct{})}
	go m.acceptLoop()
	return m
}

func (m *MixedListener) acceptLoop() {
	for {
		c, err := m.Listener.Accept()
		if err != nil {
			select {
			case m.errc <- err:
			case <-m.done:
			}
			return
		}
		go m.classify(c)
	}
}

func (m *MixedListener) classify(c net.Conn) {
	c.SetReadDeadline(time.Now().Add(sniffTimeout))
	br := bufio.NewReader(c)
	first, err := br.Peek(1)
	c.SetReadDeadline(time.Time{})
	if err != nil {
		c.Close()
		return
	}
	var out net.Conn = &peekedConn{Conn: c, r: br}
	if m.tls != nil && first[0] == 0x16 {
		out = tls.Server(out, m.tls)
	}
	select {
	case m.conns <- out:
	case <-m.done:
		c.Close()
	}
}

// Accept returns the next classified connection.
func (m *MixedListener) Accept() (net.Conn, error) {
	select {
	case c := <-m.conns:
		return c, nil
	case err := <-m.errc:
		return nil, err
	case <-m.done:
		return nil, net.ErrClosed
	}
}

// Close stops accepting.
func (m *MixedListener) Close() error {
	m.once.Do(func() { close(m.done) })
	return m.Listener.Close()
}

// peekedConn replays the bytes consumed while sniffing.
type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (p *peekedConn) Read(b []byte) (int, error) { return p.r.Read(b) }

// TLSConfig is the server configuration for a certificate: TLS 1.2 or 1.3
// with AEAD ciphers only, HTTP/1.1 (WebSockets) only.
func TLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		},
	}
}
