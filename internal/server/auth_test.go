package server

import (
	"testing"
	"time"
)

func TestRandomCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		c := RandomCode(6)
		if len(c) != 6 {
			t.Fatalf("len(%q) != 6", c)
		}
		for _, r := range c {
			if r < '0' || r > '9' {
				t.Fatalf("non-digit in %q", c)
			}
		}
		seen[c] = true
	}
	if len(seen) < 45 {
		t.Fatalf("codes are not random enough: %d unique of 50", len(seen))
	}
}

func TestPairingCheck(t *testing.T) {
	p := NewPairing("424242", false)
	if !p.Required() || p.Code() != "424242" {
		t.Fatal("pairing misconfigured")
	}
	if p.Check("a", "424242") != Allowed {
		t.Fatal("right code rejected")
	}
	if p.Check("a", "000000") != Denied {
		t.Fatal("wrong code accepted")
	}
	if p.Check("a", "") != Denied {
		t.Fatal("empty code accepted")
	}
}

func TestPairingLockout(t *testing.T) {
	now := time.Unix(1000, 0)
	p := NewPairing("111111", false)
	p.now = func() time.Time { return now }
	for i := 1; i < maxFailures; i++ {
		if r := p.Check("mallory", "999999"); r != Denied {
			t.Fatalf("attempt %d: got %v, want Denied", i, r)
		}
	}
	if r := p.Check("mallory", "999999"); r != LockedOut {
		t.Fatalf("got %v, want LockedOut", r)
	}
	// Even the right code is refused while locked out...
	if r := p.Check("mallory", "111111"); r != LockedOut {
		t.Fatalf("got %v, want LockedOut", r)
	}
	// ...but other addresses are unaffected.
	if r := p.Check("alice", "111111"); r != Allowed {
		t.Fatalf("other address: got %v", r)
	}
	now = now.Add(lockout + time.Second)
	if r := p.Check("mallory", "111111"); r != Allowed {
		t.Fatalf("after lockout: got %v, want Allowed", r)
	}
	// The failure counter starts fresh after a lockout expires.
	now = now.Add(lockout + time.Second)
	if r := p.Check("mallory", "000000"); r != Denied {
		t.Fatalf("fresh counter: got %v, want Denied", r)
	}
}

func TestPairingDisabled(t *testing.T) {
	p := NewPairing("", true)
	if p.Required() {
		t.Fatal("disabled pairing reports Required")
	}
	if p.Check("x", "") != Allowed {
		t.Fatal("disabled pairing rejected a viewer")
	}
	if len(p.Code()) != 6 {
		t.Fatal("a code should still be generated")
	}
}
