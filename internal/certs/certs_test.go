package certs

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"
)

var hosts = []string{"localhost", "127.0.0.1", "deskmotive.local", "192.168.1.42"}

func TestCreateThenReuse(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	c1, created, err := LoadOrCreate(dir, hosts, now)
	if err != nil || !created {
		t.Fatalf("first call: created=%v err=%v", created, err)
	}
	for _, h := range hosts {
		if err := c1.Leaf.VerifyHostname(h); err != nil {
			t.Errorf("certificate does not cover %s: %v", h, err)
		}
	}
	if c1.Leaf.IsCA || c1.Leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Error("certificate should be a server leaf, not a CA")
	}
	if !regexp.MustCompile(`^([0-9A-F]{2}:){31}[0-9A-F]{2}$`).MatchString(c1.Fingerprint) {
		t.Errorf("fingerprint format: %s", c1.Fingerprint)
	}
	c2, created, err := LoadOrCreate(dir, hosts, now.Add(time.Hour))
	if err != nil || created || c2.Fingerprint != c1.Fingerprint {
		t.Fatalf("second call should reuse the certificate (created=%v)", created)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(filepath.Join(dir, "key.pem"))
		if st.Mode().Perm() != 0o600 {
			t.Errorf("private key mode %v, want 0600", st.Mode().Perm())
		}
	}
}

func TestNewAddressAddsNamesButKeepsOld(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	c1, _, _ := LoadOrCreate(dir, hosts, now)
	c2, created, err := LoadOrCreate(dir, []string{"localhost", "10.0.0.7"}, now)
	if err != nil || !created || c2.Fingerprint == c1.Fingerprint {
		t.Fatalf("a new address should produce a new certificate (created=%v)", created)
	}
	for _, h := range append(hosts, "10.0.0.7") {
		if err := c2.Leaf.VerifyHostname(h); err != nil {
			t.Errorf("renewed certificate dropped or missed %s", h)
		}
	}
}

func TestRenewsBeforeExpiry(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	c1, _, _ := LoadOrCreate(dir, hosts, now)
	later := c1.Leaf.NotAfter.Add(-RenewBefore / 2)
	c2, created, err := LoadOrCreate(dir, hosts, later)
	if err != nil || !created || !c2.Leaf.NotAfter.After(c1.Leaf.NotAfter) {
		t.Fatalf("certificate close to expiry should be renewed (created=%v)", created)
	}
}

func TestServesTLS13(t *testing.T) {
	c, _, err := LoadOrCreate(t.TempDir(), hosts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{c.TLS}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			conn.Write([]byte("hi"))
			conn.Close()
		}
	}()
	pool := x509.NewCertPool()
	pool.AddCert(c.Leaf)
	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "deskmotive.local"})
	if err != nil {
		t.Fatalf("a client trusting the certificate could not connect: %v", err)
	}
	defer conn.Close()
	if conn.ConnectionState().Version != tls.VersionTLS13 {
		t.Errorf("negotiated %x, want TLS 1.3", conn.ConnectionState().Version)
	}
}
