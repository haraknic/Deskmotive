package server

import (
	"crypto/rand"
	"crypto/subtle"
	"math/big"
	"sync"
	"time"
)

// Pairing guards the stream with a short numeric code, shown only on the
// host. Repeated wrong guesses from one address lock that address out.
type Pairing struct {
	code     string
	disabled bool

	mu       sync.Mutex
	failures map[string]*failure
	now      func() time.Time
}

type failure struct {
	count int
	until time.Time
}

const (
	maxFailures = 5
	lockout     = time.Minute
)

// NewPairing creates a pairing guard. An empty code generates a random one.
func NewPairing(code string, disabled bool) *Pairing {
	if code == "" {
		code = RandomCode(6)
	}
	return &Pairing{code: code, disabled: disabled, failures: map[string]*failure{}, now: time.Now}
}

// RandomCode returns n cryptographically random decimal digits.
func RandomCode(n int) string {
	b := make([]byte, n)
	for i := range b {
		d, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			panic(err)
		}
		b[i] = byte('0' + d.Int64())
	}
	return string(b)
}

// Code returns the pairing code.
func (p *Pairing) Code() string { return p.code }

// Required reports whether viewers must present the code.
func (p *Pairing) Required() bool { return !p.disabled }

// Result of a pairing check.
type Result int

const (
	Allowed Result = iota
	Denied
	LockedOut
)

// Check validates a code presented by the client at addr.
func (p *Pairing) Check(addr, code string) Result {
	if p.disabled {
		return Allowed
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	f := p.failures[addr]
	if f != nil && now.Before(f.until) {
		return LockedOut
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) == 1 {
		delete(p.failures, addr)
		return Allowed
	}
	if f == nil || !f.until.IsZero() && !now.Before(f.until) {
		f = &failure{}
		p.failures[addr] = f
	}
	f.count++
	if f.count >= maxFailures {
		f.until = now.Add(lockout)
		return LockedOut
	}
	return Denied
}
