package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"driveshift/internal/config"
)

// TC-FR17-03 (unit): per-endpoint token buckets return 429 RATE_LIMITED
// with Retry-After + RateLimit-* headers, and the suite-wide opt-out
// leaves buckets untouched. Bucket maths itself is tested in
// TestTokenBucketRefill; these cover the HTTP contract (apiDesign §1.5).

func TestTokenBucketAllowAndRetryAfter(t *testing.T) {
	l := newRateLimiter(60)
	// Burst = the per-minute allowance: 60 allowed, then denial.
	for i := 0; i < 60; i++ {
		if ok, _ := l.allow("k"); !ok {
			t.Fatalf("token %d denied inside burst", i)
		}
	}
	ok, secs := l.allow("k")
	if ok {
		t.Fatal("61st request inside the burst must be denied")
	}
	if secs < 1 {
		t.Fatalf("Retry-After = %d want >= 1", secs)
	}
	// Keys are independent (per-user, else per-IP): a fresh key starts full.
	if ok, _ := l.allow("other"); !ok {
		t.Fatal("a fresh key must start with a full bucket")
	}
	// Deterministic refill: 60/min = 1 token per second of elapsed time.
	base := time.Now()
	l.nowMs = func() time.Time { return base }
	// Drain the fresh key, then advance the clock 2s → ~2 tokens back.
	for i := 0; i < 60; i++ {
		if ok, _ := l.allow("refill"); !ok {
			t.Fatalf("refill key denied at %d", i)
		}
	}
	l.nowMs = func() time.Time { return base.Add(2 * time.Second) }
	allowed := 0
	for i := 0; i < 5; i++ {
		if ok, _ := l.allow("refill"); ok {
			allowed++
		}
	}
	if allowed < 1 || allowed > 3 {
		t.Fatalf("refill after 2s admitted %d want ~2", allowed)
	}
	// A bucket never exceeds its burst cap no matter how long it idles.
	l.nowMs = func() time.Time { return base.Add(time.Hour) }
	if ok, _ := l.allow("refill"); !ok {
		t.Fatal("refilled key must be allowed")
	}
	ok, _ = l.allow("refill")
	for i := 0; i < 60; i++ {
		if ok, _ = l.allow("refill"); !ok {
			break
		}
	}
	if ok {
		t.Fatal("bucket refilled beyond its burst cap")
	}
}

func TestLimitByEmits429EnvelopeAndHeaders(t *testing.T) {
	s := &Server{Cfg: &config.Config{FrontendURL: "http://frontend.test", Env: "local"}}
	s.limits = newLimiters()
	// Auth-free endpoint: the limiter wraps a stub handler.
	h := s.limitBy("create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})

	// Exhaust the 10/min create bucket.
	var last *httptest.ResponseRecorder
	for i := 0; i < 11; i++ {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("POST", "/api/v1/migrations", nil))
		last = rec
	}
	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("11th request = %d want 429", last.Code)
	}
	body := last.Body.String()
	if !strings.Contains(body, "RATE_LIMITED") {
		t.Fatalf("error code = %q want RATE_LIMITED", body)
	}
	if !strings.Contains(body, `"requestId"`) {
		t.Fatalf("429 envelope must carry requestId: %q", body)
	}
	ra := last.Header().Get("Retry-After")
	if ra == "" {
		t.Fatal("missing Retry-After")
	}
	if n, err := strconv.Atoi(ra); err != nil || n < 1 {
		t.Fatalf("Retry-After = %q want integer >= 1", ra)
	}
	if last.Header().Get("RateLimit-Limit") == "" || last.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatalf("RateLimit headers = %q/%q",
			last.Header().Get("RateLimit-Limit"), last.Header().Get("RateLimit-Remaining"))
	}
	// Content-Type stays the JSON error envelope.
	if ct := last.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestLimitCategoriesAreIndependent(t *testing.T) {
	s := &Server{Cfg: &config.Config{FrontendURL: "http://frontend.test", Env: "local"}}
	s.limits = newLimiters()
	stub := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }

	// Exhaust "create" (10/min)…
	create := s.limitBy("create", stub)
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		create(rec, httptest.NewRequest("POST", "/x", nil))
		if rec.Code != 200 {
			t.Fatalf("request %d = %d inside burst", i, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	create(rec, httptest.NewRequest("POST", "/x", nil))
	if rec.Code != 429 {
		t.Fatalf("exhausted create = %d want 429", rec.Code)
	}
	// …and "control" (30/min) must still be full — separate bucket.
	control := s.limitBy("control", stub)
	for i := 0; i < 30; i++ {
		rec = httptest.NewRecorder()
		control(rec, httptest.NewRequest("POST", "/x", nil))
		if rec.Code != 200 {
			t.Fatalf("control request %d = %d (shared bucket?)", i, rec.Code)
		}
	}
	// Unknown category falls back to the general bucket.
	general := s.limitBy("nonsense", stub)
	rec = httptest.NewRecorder()
	general(rec, httptest.NewRequest("GET", "/x", nil))
	if rec.Code != 200 {
		t.Fatalf("fallback category = %d", rec.Code)
	}
}

func TestLimitsDisabledOptOut(t *testing.T) {
	// The integration suite opts out (DisableRateLimits) and the "test"
	// env does too; both must bypass the buckets entirely.
	for name, s := range map[string]*Server{
		"explicit": {Cfg: &config.Config{Env: "local"}, DisableRateLimits: true},
		"test env": {Cfg: &config.Config{Env: "test"}},
	} {
		if !s.limitsDisabled() {
			t.Fatalf("%s: limits must be disabled", name)
		}
	}
	// Fail closed: a missing config must NOT disable throttling.
	if (&Server{}).limitsDisabled() {
		t.Fatal("nil cfg must keep limits on")
	}
	if (&Server{Cfg: &config.Config{Env: "local"}}).limitsDisabled() {
		t.Fatal("production-ish env must keep limits on")
	}
	// Disabled path never allocates buckets even after Handler() runs.
	s := &Server{Cfg: &config.Config{Env: "local"}, DisableRateLimits: true}
	s.Handler()
	h := s.limitBy("create", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	for i := 0; i < 100; i++ {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("POST", "/x", nil))
		if rec.Code != 200 {
			t.Fatalf("request %d = %d with limits disabled", i, rec.Code)
		}
	}
	if s.limits != nil {
		t.Fatal("disabled server must not allocate buckets")
	}
}

func TestSecurityHeadersBaseline(t *testing.T) {
	s := &Server{Cfg: &config.Config{SessionCookieSecure: true}}
	h := s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/health/live", nil))
	for k, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "no-referrer",
		"Strict-Transport-Security": "max-age=31536000; includeSubDomains",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Fatalf("%s = %q want %q", k, got, want)
		}
	}
	// HSTS only when cookies are Secure (dev loopback exception, FR1 E13).
	insecure := &Server{Cfg: &config.Config{}}
	rec = httptest.NewRecorder()
	insecure.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS must be absent when SessionCookieSecure is false")
	}
}
