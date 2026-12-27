package server

import (
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Rate limiting (FR17 §3.4 / apiDesign §1.5): per-user (session) or per-IP
// token buckets on abuse-prone endpoints. Google-side limiting is FR14's
// job; this bounds our own abuse surface. Buckets start full (burst = the
// per-minute allowance) and refill continuously.

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	perMin  float64
	nowMs   func() time.Time
}

func newRateLimiter(perMin int) *rateLimiter {
	return &rateLimiter{buckets: map[string]*tokenBucket{}, perMin: float64(perMin), nowMs: time.Now}
}

// allow consumes one token; on denial it returns the seconds until a token
// is available again (for Retry-After).
func (l *rateLimiter) allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.nowMs()
	b, ok := l.buckets[key]
	if !ok {
		b = &tokenBucket{tokens: l.perMin, last: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	b.tokens += elapsed * (l.perMin / 60)
	if b.tokens > l.perMin {
		b.tokens = l.perMin
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	deficit := 1 - b.tokens
	secs := int(deficit/(l.perMin/60)) + 1
	if secs < 1 {
		secs = 1
	}
	return false, secs
}

// limiters holds the per-category buckets (apiDesign §1.5 defaults).
type limiters struct {
	general   *rateLimiter // 300/min reads
	search    *rateLimiter // 60/min
	preview   *rateLimiter // 60/min
	authStart *rateLimiter // 10/min sign-in/connect starts
	create    *rateLimiter // 10/min migration create
	control   *rateLimiter // 30/min control POSTs (pause/resume/cancel/retry/approval)
}

func newLimiters() *limiters {
	return &limiters{
		general:   newRateLimiter(300),
		search:    newRateLimiter(60),
		preview:   newRateLimiter(60),
		authStart: newRateLimiter(10),
		create:    newRateLimiter(10),
		control:   newRateLimiter(30),
	}
}

func (s *Server) limitBy(category string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.limits == nil || s.limitsDisabled() {
			next(w, r)
			return
		}
		lim := s.limits.general
		switch category {
		case "search":
			lim = s.limits.search
		case "preview":
			lim = s.limits.preview
		case "authStart":
			lim = s.limits.authStart
		case "create":
			lim = s.limits.create
		case "control":
			lim = s.limits.control
		}
		key := userIDOf(r)
		if key == "" {
			key = "ip:" + clientIP(r)
		}
		if ok, retryAfter := lim.allow(key); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			w.Header().Set("RateLimit-Limit", strconv.Itoa(int(lim.perMin)))
			w.Header().Set("RateLimit-Remaining", "0")
			writeErr(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "Too many requests; slow down and retry shortly.")
			return
		}
		next(w, r)
	}
}

// limitsDisabled lets test environments run unthrottled (their loopback
// httptest traffic is not an abuse surface) and lets an integration suite
// opt out explicitly while a dedicated test re-enables buckets.
func (s *Server) limitsDisabled() bool {
	return s.DisableRateLimits || (s.Cfg != nil && s.Cfg.Env == "test")
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// securityHeaders applies the FR17 §3.4 baseline response headers.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if s.Cfg != nil && s.Cfg.SessionCookieSecure {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}
