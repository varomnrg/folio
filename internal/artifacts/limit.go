package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// WriteLimit is how many writes one token may make per WriteWindow, across the API and MCP.
const (
	WriteLimit  = 60
	WriteWindow = time.Minute
)

// Limiter is a sliding-window rate limiter keyed by token.
type Limiter struct {
	Max    int
	Window time.Duration
	Now    func() time.Time // nil means time.Now

	mu   sync.Mutex
	hits map[string][]time.Time
}

// NewWriteLimiter returns the shared per-token write limiter.
func NewWriteLimiter() *Limiter { return &Limiter{Max: WriteLimit, Window: WriteWindow} }

// Allow records an attempt by key and reports whether it is within the limit. A nil limiter allows everything.
func (l *Limiter) Allow(key string) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string][]time.Time{}
	}
	cut := now.Add(-l.Window)
	h := l.hits[key]
	for len(h) > 0 && !h[0].After(cut) {
		h = h[1:]
	}
	if len(h) >= l.Max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	return true
}

// OperatorKey is the limiter key of the operator token.
const OperatorKey = "operator"

// TokenKey is the limiter key of a member agent token; the token itself is not kept.
func TokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "t:" + hex.EncodeToString(sum[:8])
}
