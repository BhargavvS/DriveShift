package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TC-FR17-02 (unit): Prometheus text exposition, bounded label
// cardinality, and bearer gating of GET /metrics (FR17 §3.3/E6).

func TestIncAndRenderCounters(t *testing.T) {
	r := New()
	r.Inc("driveshift_http_requests_total", map[string]string{"route": "/health", "status": "200"}, 1)
	r.Inc("driveshift_http_requests_total", map[string]string{"route": "/health", "status": "200"}, 2)
	r.Inc("driveshift_http_requests_total", map[string]string{"route": "/health", "status": "500"}, 1)
	// No labels → bare series name.
	r.Inc("driveshift_worker_up", nil, 1)

	var sb strings.Builder
	r.Render(&sb)
	out := sb.String()
	for _, want := range []string{
		"# TYPE driveshift_http_requests_total counter",
		`driveshift_http_requests_total{route="/health",status="200"} 3`,
		`driveshift_http_requests_total{route="/health",status="500"} 1`,
		"driveshift_worker_up 1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("exposition missing %q:\n%s", want, out)
		}
	}
	// Label order is canonical (sorted), so scrapes are stable.
	if !strings.Contains(out, `route="/health",status="200"`) {
		t.Fatalf("labels not sorted:\n%s", out)
	}
}

// ItemOutcome is the FR17 §3.3 item-outcome counter API: bounded
// {operation, error_code} labels only — IDs/emails are structurally
// unlabelable (E2).
func TestItemOutcomeBoundedLabels(t *testing.T) {
	r := New()
	r.ItemOutcome("copy", "attempts", "RATE_LIMITED", 1)
	r.ItemOutcome("copy", "attempts", "RATE_LIMITED", 1)
	r.ItemOutcome("copy", "permanent_failures", "NOT_FOUND", 1)
	r.ItemOutcome("verify", "retries", "", 1)   // empty code normalised
	r.ItemOutcome("folder", "attempts", "X", 0) // zero delta is a no-op

	var sb strings.Builder
	r.Render(&sb)
	out := sb.String()
	for _, want := range []string{
		`driveshift_item_attempts_total{error_code="RATE_LIMITED",operation="copy"} 2`,
		`driveshift_item_permanent_failures_total{error_code="NOT_FOUND",operation="copy"} 1`,
		`driveshift_item_retries_total{error_code="none",operation="verify"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// Cardinality guard: exactly one series per distinct pair, and no
	// per-item IDs leaked into label values.
	if n := strings.Count(out, "driveshift_item_attempts_total{"); n != 1 {
		t.Fatalf("attempts series = %d want 1 (unbounded labels?)", n)
	}
	for _, leak := range []string{"migration", "item-", "user@"} {
		if strings.Contains(out, leak) {
			t.Fatalf("label leak %q in:\n%s", leak, out)
		}
	}
}

// Nil-safe: processors may be constructed without a registry in tests.
func TestRegistryNilSafe(t *testing.T) {
	var r *Registry
	r.Inc("x", nil, 1)
	r.Observe("y", nil, 0.5)
	r.ItemOutcome("copy", "attempts", "NONE", 1)
	var sb strings.Builder
	r.Render(&sb)
	if r.HTTPHandler("tok") == nil {
		t.Fatal("HTTPHandler must return a handler even on nil registry")
	}
}

func TestObserveHistogramRender(t *testing.T) {
	r := New()
	r.Observe("driveshift_drive_api_request_duration_seconds",
		map[string]string{"operation": "files.list", "status": "200"}, 0.02)
	r.Observe("driveshift_drive_api_request_duration_seconds",
		map[string]string{"operation": "files.list", "status": "200"}, 3)

	var sb strings.Builder
	r.Render(&sb)
	out := sb.String()
	if !strings.Contains(out, "# TYPE driveshift_drive_api_request_duration_seconds histogram") {
		t.Fatalf("missing histogram TYPE:\n%s", out)
	}
	// Cumulative buckets: the 0.02 observation lands in le=0.025 and above;
	// the 3s one only in le=+Inf.
	if !strings.Contains(out, `le="0.025"} 1`) {
		t.Fatalf("bucket counts wrong:\n%s", out)
	}
	if !strings.Contains(out, `le="+Inf"} 2`) {
		t.Fatalf("inf bucket wrong:\n%s", out)
	}
}

func TestHTTPHandlerBearerGating(t *testing.T) {
	r := New()
	// Open endpoint (dev default: no token configured).
	rec := httptest.NewRecorder()
	r.HTTPHandler("").ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("open = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content-type = %q want Prometheus text", ct)
	}
	if !strings.Contains(rec.Body.String(), "driveshift_worker_up") {
		t.Fatalf("body = %q", rec.Body.String())
	}

	// Gated: missing or wrong bearer → 401; correct → 200 (FR17 E6).
	h := r.HTTPHandler("s3cret")
	for _, tc := range []struct {
		auth string
		want int
	}{
		{"", 401},
		{"Bearer wrong", 401},
		{"s3cret", 401}, // not a Bearer credential
		{"Bearer s3cret", 200},
	} {
		req := httptest.NewRequest("GET", "/metrics", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("authorization %q → %d want %d", tc.auth, rec.Code, tc.want)
		}
	}
}

func TestRenderDeterministicOrdering(t *testing.T) {
	// Two registries fed the same series in different orders must render
	// identically (stable dashboards / diffable scrapes).
	build := func(order []string) string {
		r := New()
		for _, k := range order {
			r.Inc(k, nil, 1)
		}
		var sb strings.Builder
		r.Render(&sb)
		return sb.String()
	}
	a := build([]string{"m_b", "m_a", "m_c"})
	b := build([]string{"m_c", "m_b", "m_a"})
	if a != b {
		t.Fatalf("render order unstable:\n%s\n---\n%s", a, b)
	}
}

// Collectors surface DB/queue gauges at scrape time.
func TestRenderCollectors(t *testing.T) {
	r := New()
	r.Inc("base", nil, 1)
	var sb strings.Builder
	r.Render(&sb, func() []Sample {
		return []Sample{{Name: "driveshift_outbox_pending", Value: 4}}
	})
	if !strings.Contains(sb.String(), "driveshift_outbox_pending 4") {
		t.Fatalf("collector sample missing:\n%s", sb.String())
	}
	// A failing collector must not break the whole scrape.
	sb.Reset()
	r.Render(&sb, func() []Sample { return nil })
	if !strings.Contains(sb.String(), "base 1") {
		t.Fatalf("scrape broken by empty collector:\n%s", sb.String())
	}
}
