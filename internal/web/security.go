package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Response headers.
const (
	viewerCSP = "default-src 'none'; style-src 'self'; img-src 'self'; frame-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	pageCSP   = "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	// Artifact content runs in a sandbox with an opaque origin: never allow-same-origin.
	sandboxFlags = "allow-scripts allow-popups allow-forms allow-modals allow-downloads"
	rawCSP       = "sandbox " + sandboxFlags + "; frame-ancestors 'self'"
)

func commonHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// unlockTTL is how long a correct password keeps an artifact unlocked in one browser.
const unlockTTL = 12 * time.Hour

func cookieName(slug string) string { return "folio_u_" + slug }

func unlockMAC(key []byte, slug string, epoch, exp int64) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(slug + "|" + strconv.FormatInt(epoch, 10) + "|" + strconv.FormatInt(exp, 10)))
	return m.Sum(nil)
}

func makeUnlock(key []byte, slug string, epoch int64, now time.Time) (string, time.Time) {
	exp := now.Add(unlockTTL)
	buf := make([]byte, 8, 8+sha256.Size)
	binary.BigEndian.PutUint64(buf, uint64(exp.Unix()))
	buf = append(buf, unlockMAC(key, slug, epoch, exp.Unix())...)
	return base64.RawURLEncoding.EncodeToString(buf), exp
}

func validUnlock(key []byte, slug string, epoch int64, value string, now time.Time) bool {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) != 8+sha256.Size {
		return false
	}
	exp := int64(binary.BigEndian.Uint64(raw[:8]))
	if now.Unix() >= exp {
		return false
	}
	return hmac.Equal(raw[8:], unlockMAC(key, slug, epoch, exp))
}

// limiter allows max attempts per key per window.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string][]time.Time{}}
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.hits) > 10000 { // bound memory; drop stale keys
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > l.window {
				delete(l.hits, k)
			}
		}
	}
	recent := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			recent = append(recent, t)
		}
	}
	if len(recent) >= l.max {
		l.hits[key] = recent
		return false
	}
	l.hits[key] = append(recent, now)
	return true
}

// clientIP returns the request's client address. header, when set, names a header written by a
// trusted proxy in front of this listener (for example Cf-Connecting-IP).
func clientIP(r *http.Request, header string) string {
	if header != "" {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			if ip := net.ParseIP(v); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
