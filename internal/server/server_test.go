package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"driveshift/internal/config"
)

// TC-SERVER-UNIT-*: FR1/FR4 HTTP-surface helpers not needing DB/Google.
// Handler flows needing a live session/DB/Google: internal/integration.

func TestSafeReturnToOpenRedirectGuard(t *testing.T) {
	cases := map[string]string{
		"":                    "/dashboard",
		"/":                   "/",
		"/dashboard":          "/dashboard",
		"/migrate?x=1#y":      "/migrate?x=1#y",
		"https://evil.com":    "/dashboard",
		"//evil.com":          "/dashboard",
		"///evil.com":         "/dashboard",
		"evil.com":            "/dashboard",
		"javascript:alert(1)": "/dashboard",
		"\\evil":              "/dashboard",
	}
	for in, want := range cases {
		if got := safeReturnTo(in); got != want {
			t.Fatalf("safeReturnTo(%q) = %q want %q", in, got, want)
		}
	}
}

func TestSessionTokenCookiePrecedenceAndBearer(t *testing.T) {
	// Cookie wins over Authorization header.
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: "driveshift_session", Value: "cookie-tok"})
	r.Header.Set("Authorization", "Bearer bearer-tok")
	if got := sessionToken(r); got != "cookie-tok" {
		t.Fatalf("cookie precedence = %q", got)
	}
	// Empty cookie falls back to Bearer.
	r2 := httptest.NewRequest("GET", "/api/v1/me", nil)
	r2.AddCookie(&http.Cookie{Name: "driveshift_session", Value: ""})
	r2.Header.Set("Authorization", "Bearer  spaced-tok ")
	if got := sessionToken(r2); got != "spaced-tok" {
		t.Fatalf("bearer fallback = %q", got)
	}
	// No credentials at all (and non-Bearer schemes ignored).
	r3 := httptest.NewRequest("GET", "/api/v1/me", nil)
	r3.Header.Set("Authorization", "Basic abc")
	if got := sessionToken(r3); got != "" {
		t.Fatalf("basic must be ignored = %q", got)
	}
	r4 := httptest.NewRequest("GET", "/api/v1/me", nil)
	r4.Header.Set("Authorization", "Bearer ")
	if got := sessionToken(r4); got != "" {
		t.Fatalf("empty bearer = %q", got)
	}
}

func TestParsePageSizeParam(t *testing.T) {
	mk := func(raw string) *http.Request {
		return httptest.NewRequest("GET", "/x?"+raw, nil)
	}
	if got := parsePageSizeParam(mk("")); got != 50 {
		t.Fatalf("absent = %d want default 50", got)
	}
	if got := parsePageSizeParam(mk("pageSize=20")); got != 20 {
		t.Fatalf("20 = %d", got)
	}
	if got := parsePageSizeParam(mk("pageSize=abc")); got != -1 {
		t.Fatalf("non-integer sentinel = %d", got)
	}
	if got := parsePageSizeParam(mk("pageSize=-5")); got != -5 {
		t.Fatalf("negative passes to service validation = %d", got)
	}
	if got := parsePageSizeParam(mk("pageSize=0")); got != 0 {
		t.Fatalf("zero passes to service validation = %d", got)
	}
}

func TestHealthLiveAndUnknownRoutes(t *testing.T) {
	s := &Server{Cfg: &config.Config{FrontendURL: "http://frontend.test"}}
	h := s.Handler()
	// Liveness needs no DB (FR17 §3.5).
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/health/live", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"alive"`) {
		t.Fatalf("live = %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("live content-type = %q", rec.Header().Get("Content-Type"))
	}
	// Unknown route -> 404; wrong method on known path -> 405 (ServeMux).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/nope", nil))
	if rec.Code != 404 {
		t.Fatalf("unknown = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/health/live", nil))
	if rec.Code != 405 {
		t.Fatalf("wrong method = %d", rec.Code)
	}
	// Unversioned API paths must not exist (D-09): only /api/v1.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/me", nil))
	if rec.Code != 404 {
		t.Fatalf("unversioned /me = %d", rec.Code)
	}
	// FR16 has landed: GET /api/v1/migrations exists and requires auth → 401
	// with no session, before any DB query.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/migrations", nil))
	if rec.Code != 401 {
		t.Fatalf("GET /api/v1/migrations = %d (expected 401: FR16 list requires auth)", rec.Code)
	}
	// FR17 has landed: GET /metrics exists (unversioned, outside /api/v1 per
	// apiDesign §1.6) and is open when METRICS_TOKEN is unset (dev default);
	// /api/v1/metrics stays a 404 (D-09: only /api/v1 under the prefix).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/metrics", nil))
	if rec.Code != 404 {
		t.Fatalf("/api/v1/metrics = %d (expected 404: metrics is not versioned)", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "driveshift_worker_up") {
		t.Fatalf("/metrics = %d %q", rec.Code, rec.Body.String())
	}
	// With a token configured the endpoint fails closed (FR17 E6/TC-FR17-02).
	gated := &Server{Cfg: &config.Config{FrontendURL: "http://frontend.test", MetricsToken: "s3cret"}}
	rec = httptest.NewRecorder()
	gated.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("gated /metrics = %d (expected 401 without bearer)", rec.Code)
	}
	req := httptest.NewRequest("GET", "/metrics", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec = httptest.NewRecorder()
	gated.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("gated /metrics with token = %d", rec.Code)
	}
}

func TestUnauthenticatedProtectedEndpoints401WithoutDB(t *testing.T) {
	// Empty token fails closed before any DB query (auth.LookupSession guard),
	// so a nil-pool server still returns the correct 401 envelope.
	s := &Server{Cfg: &config.Config{FrontendURL: "http://frontend.test"}}
	h := s.Handler()
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/me"},
		{"GET", "/api/v1/accounts"},
		{"GET", "/api/v1/accounts/acc-1"},
		{"POST", "/api/v1/accounts/acc-1/validate"},
		{"GET", "/api/v1/accounts/acc-1/storage"},
		{"DELETE", "/api/v1/accounts/acc-1"},
		{"GET", "/api/v1/accounts/acc-1/files"},
		{"GET", "/api/v1/accounts/acc-1/search?q=x"},
		{"POST", "/api/v1/auth/logout"},
		{"POST", "/api/v1/accounts/google/connect"},
		{"POST", "/api/v1/migrations"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != 401 {
			t.Fatalf("%s %s = %d want 401 body=%q", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s body not json: %v", tc.path, err)
		}
		ecode := env["error"].(map[string]any)["code"]
		if ecode != "UNAUTHENTICATED" {
			t.Fatalf("%s code = %v", tc.path, ecode)
		}
	}
}

func TestGoogleReadyGate503(t *testing.T) {
	s := &Server{Cfg: &config.Config{}} // no Google creds
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/auth/login", nil)
	if s.googleReady(rec, req) {
		t.Fatal("googleReady must be false without creds")
	}
	if rec.Code != 503 {
		t.Fatalf("code = %d", rec.Code)
	}
	// loginStart surfaces the same 503 (never a redirect to a broken OAuth URL).
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/auth/login", nil))
	if rec.Code != 503 {
		t.Fatalf("loginStart unconfigured = %d", rec.Code)
	}
	s2 := &Server{Cfg: &config.Config{GoogleClientID: "i", GoogleClientSecret: "s"}}
	if !s2.googleReady(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)) {
		t.Fatal("configured google must be ready")
	}
}

func TestRequestIDMiddlewareEchoGenerateAndErrorEnvelope(t *testing.T) {
	s := &Server{Cfg: &config.Config{FrontendURL: "http://frontend.test"}}
	h := s.Handler()
	// Client-supplied ID echoed in header AND error body.
	req := httptest.NewRequest("GET", "/api/v1/me", nil)
	req.Header.Set("X-Request-ID", "req_client123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-ID") != "req_client123" {
		t.Fatalf("echo = %q", rec.Header().Get("X-Request-ID"))
	}
	if !strings.Contains(rec.Body.String(), `"requestId":"req_client123"`) {
		t.Fatalf("body = %q", rec.Body.String())
	}
	// Absent ID -> server generates req_-prefixed ID present in both places.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/me", nil))
	rid := rec.Header().Get("X-Request-ID")
	if !strings.HasPrefix(rid, "req_") || len(rid) <= 4 {
		t.Fatalf("generated = %q", rid)
	}
	if !strings.Contains(rec.Body.String(), `"requestId":"`+rid+`"`) {
		t.Fatalf("generated not in body: %q vs %q", rec.Body.String(), rid)
	}
	// Success bodies carry Content-Type json; error envelope shape (apiDesign §1.3).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/health/live", nil))
	var ok map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ok)
	if ok["status"] != "alive" {
		t.Fatalf("live body = %v", ok)
	}
}

func TestWriteErrDetailsAndUserContextHelpers(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxRequestID, "req_x"))
	rec := httptest.NewRecorder()
	writeErr(rec, req, 400, "VALIDATION_ERROR", "bad input", errDetail{Field: "role", Reason: "must be source or destination"})
	var env errBody
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != "VALIDATION_ERROR" || env.Error.RequestID != "req_x" ||
		len(env.Error.Details) != 1 || env.Error.Details[0].Field != "role" {
		t.Fatalf("envelope = %+v", env)
	}
	if rec.Code != 400 || rec.Header().Get("X-Request-ID") != "req_x" {
		t.Fatalf("status/header = %d %q", rec.Code, rec.Header().Get("X-Request-ID"))
	}
	// Context helpers: set values read back; absent -> empty (never panic).
	r2 := httptest.NewRequest("GET", "/", nil)
	if userIDOf(r2) != "" || sessionIDOf(r2) != "" {
		t.Fatal("absent context ids must be empty")
	}
	ctx := context.WithValue(r2.Context(), ctxUserID, "u-9")
	ctx = context.WithValue(ctx, ctxSessionID, "s-9")
	r2 = r2.WithContext(ctx)
	if userIDOf(r2) != "u-9" || sessionIDOf(r2) != "s-9" {
		t.Fatal("context ids not read back")
	}
	if (&Server{Cfg: &config.Config{FrontendURL: "http://f.test"}}).frontendURL("/login?error=x") != "http://f.test/login?error=x" {
		t.Fatal("frontendURL join wrong")
	}
}
