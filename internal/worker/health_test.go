package worker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/metrics"
)

// TC-FR17-04: the worker's /health/ready reflects DB **and** RabbitMQ
// reachability (FR10 §3.5 / FR17 §3.5), not just liveness. /health/live
// stays process-only, and GET /metrics is bearer-gated (TC-FR17-02).
//
// DB-backed assertions run only when DRIVESHIFT_TEST_DATABASE_URL is set
// (same contract as internal/integration); everything else is pure HTTP.

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// requirePool returns a live pool or skips the test when no test DB is
// configured.
func requirePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DRIVESHIFT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DRIVESHIFT_TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping test db: %v", err)
	}
	return pool
}

func doHealth(t *testing.T, mux http.Handler, path string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	var body map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
	}
	return rec.Code, body
}

// A dead broker port: connection refused, no broker needed.
const deadQueueURL = "amqp://127.0.0.1:1"

func TestHealthLiveIsProcessOnly(t *testing.T) {
	// Liveness must answer 200 even with no DB and no broker (FR1 E15 /
	// FR17 §3.5): a dead dependency must not restart the process.
	mux := healthMux(&App{Logger: testLogger()}, deadQueueURL)
	code, body := doHealth(t, mux, "/health/live")
	if code != 200 {
		t.Fatalf("live = %d want 200", code)
	}
	if body["status"] != "alive" {
		t.Fatalf("live body = %v", body)
	}
}

func TestHealthReadyDownWithoutDatabase(t *testing.T) {
	// No pool at all → not ready, database check down (TC-FR17-04).
	mux := healthMux(&App{Logger: testLogger()}, "")
	code, body := doHealth(t, mux, "/health/ready")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("ready (nil pool) = %d want 503", code)
	}
	if body["status"] != "not_ready" {
		t.Fatalf("status = %v want not_ready", body["status"])
	}
	checks, _ := body["checks"].(map[string]any)
	if checks["database"] != "down" {
		t.Fatalf("checks = %v want database down", checks)
	}
}

func TestHealthReadyDownWhenDatabaseUnreachable(t *testing.T) {
	// Valid DSN syntax, nothing listening: Ping must fail → 503, and the
	// endpoint must not hang (bounded by the 2s check timeout).
	dsn := "postgres://nobody:nohost@127.0.0.1:1/nosuchdb?sslmode=disable&connect_timeout=1"
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("pool construction rejected DSN: %v", err)
	}
	t.Cleanup(pool.Close)

	mux := healthMux(&App{Pool: pool, Logger: testLogger()}, "")
	start := time.Now()
	code, body := doHealth(t, mux, "/health/ready")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("ready (dead db) = %d want 503", code)
	}
	checks, _ := body["checks"].(map[string]any)
	if checks["database"] != "down" {
		t.Fatalf("checks = %v want database down", checks)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("ready check must be bounded, not hang")
	}
}

// TC-FR17-04 (core): ready reflects BOTH dependencies.
func TestHealthReadyRequiresDatabaseAndRabbitMQ(t *testing.T) {
	pool := requirePool(t)

	// DB up, broker unconfigured → ready, database-only check.
	mux := healthMux(&App{Pool: pool, Logger: testLogger()}, "")
	code, body := doHealth(t, mux, "/health/ready")
	if code != 200 {
		t.Fatalf("ready (db only) = %d want 200: %v", code, body)
	}
	if body["status"] != "ready" {
		t.Fatalf("status = %v", body["status"])
	}
	checks, _ := body["checks"].(map[string]any)
	if checks["database"] != "up" {
		t.Fatalf("checks = %v want database up", checks)
	}
	if _, ok := checks["rabbitmq"]; ok {
		t.Fatalf("rabbitmq must be absent when unconfigured, got %v", checks)
	}

	// DB up, broker configured but dead → NOT ready. This is the whole
	// point of TC-FR17-04: a DB-only ready check would wrongly pass.
	mux = healthMux(&App{Pool: pool, Logger: testLogger()}, deadQueueURL)
	code, body = doHealth(t, mux, "/health/ready")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("ready (dead rabbit) = %d want 503: %v", code, body)
	}
	checks, _ = body["checks"].(map[string]any)
	if checks["database"] != "up" {
		t.Fatalf("checks = %v want database up", checks)
	}
	if checks["rabbitmq"] != "down" {
		t.Fatalf("checks = %v want rabbitmq down", checks)
	}
}

func TestWorkerMetricsBearerGated(t *testing.T) {
	// TC-FR17-02 on the worker surface: Prometheus text, gated by
	// MetricsToken (FR17 E6), with DB/queue collectors attached.
	reg := metrics.New()
	reg.Inc("driveshift_worker_up", nil, 1)

	// No token configured → open (dev only).
	mux := healthMux(&App{Metrics: reg, Logger: testLogger()}, "")
	code, _ := doHealth(t, mux, "/metrics")
	if code != 200 {
		t.Fatalf("open metrics = %d want 200", code)
	}

	// Token configured → gated.
	gated := healthMux(&App{Metrics: reg, MetricsToken: "s3cret", Logger: testLogger()}, "")
	for _, tc := range []struct {
		auth string
		want int
	}{
		{"", 401},
		{"Bearer wrong", 401},
		{"Bearer s3cret", 200},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/metrics", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		gated.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("authorization %q → %d want %d", tc.auth, rec.Code, tc.want)
		}
		if tc.want == 200 {
			body := rec.Body.String()
			if !strings.Contains(body, "driveshift_worker_up 1") {
				t.Fatalf("exposition missing worker gauge:\n%s", body)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
				t.Fatalf("content-type = %q want Prometheus text", ct)
			}
		}
	}
}

func TestHealthMuxUnknownRouteIs404(t *testing.T) {
	mux := healthMux(&App{Logger: testLogger()}, "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/api/v1/metrics = %d want 404 (health lives outside /api/v1)", rec.Code)
	}
}
