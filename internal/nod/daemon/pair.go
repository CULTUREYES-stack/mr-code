package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
)

var (
	// ErrWrongCode means the submitted code did not match the current one.
	ErrWrongCode = errors.New("wrong")
	// ErrCodeExpired means there is no usable code: none issued, expired, or already used.
	ErrCodeExpired = errors.New("expired")
	// ErrRateLimited means too many wrong tries in the last minute.
	ErrRateLimited = errors.New("rate_limited")
)

const (
	// PairCodeTTL is how long a pairing code stays valid.
	PairCodeTTL = 10 * time.Minute
	// PairMaxWrong is how many wrong tries are allowed per window.
	PairMaxWrong = 5
	// PairMaxGuesses is how many wrong tries one code outlives, from anywhere.
	PairMaxGuesses = 100
	// PairWrongWindow is the sliding window for wrong tries.
	PairWrongWindow = 60 * time.Second
)

// PairManager holds the single active one-time pairing code and enforces
// expiry, single use and the wrong-try rate limit.
type PairManager struct {
	mu       sync.Mutex
	now      func() time.Time
	ttl      time.Duration
	maxWrong int
	window   time.Duration

	code    string
	expires time.Time
	used    bool
	fails   map[string][]time.Time
	wrong   int
}

// NewPairManager returns a pairing manager; now may be nil for time.Now.
func NewPairManager(now func() time.Time) *PairManager {
	if now == nil {
		now = time.Now
	}
	return &PairManager{
		now:      now,
		ttl:      PairCodeTTL,
		maxWrong: PairMaxWrong,
		window:   PairWrongWindow,
	}
}

// Issue creates a fresh crypto-random 6-digit code, replacing any previous
// code, and returns it. The code is single-use and expires after 10 minutes.
func (p *PairManager) Issue() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	p.mu.Lock()
	p.code = code
	p.expires = p.now().Add(p.ttl)
	p.used = false
	p.fails, p.wrong = nil, 0
	p.mu.Unlock()
	return code, nil
}

// Clear forgets the current code.
func (p *PairManager) Clear() {
	p.mu.Lock()
	p.code = ""
	p.expires = time.Time{}
	p.used = false
	p.fails, p.wrong = nil, 0
	p.mu.Unlock()
}

// Check validates a submitted pairing code. On success the code is consumed
// and cannot be used again. After PairMaxWrong wrong tries within the window
// from one address, that address gets ErrRateLimited until the window passes;
// the owner's phone is not held up by a stranger's guesses. After
// PairMaxGuesses from everywhere the code itself is dropped.
func (p *PairManager) Check(code, from string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	cutoff := now.Add(-p.window)
	recent := 0
	for _, t := range p.fails[from] {
		if t.After(cutoff) {
			recent++
		}
	}
	if recent >= p.maxWrong {
		return ErrRateLimited
	}
	if p.code == "" || p.used || !now.Before(p.expires) {
		return ErrCodeExpired
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) != 1 {
		if p.fails == nil {
			p.fails = map[string][]time.Time{}
		}
		p.fails[from] = append(p.fails[from], now)
		if p.wrong++; p.wrong >= PairMaxGuesses {
			p.code, p.fails = "", nil
		}
		return ErrWrongCode
	}
	p.used = true
	p.code = ""
	return nil
}
