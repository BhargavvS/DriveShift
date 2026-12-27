package retention

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TC-FR17-06 (unit): retention is opt-in (days <= 0 = off, the local-MVP
// default) and must never touch a nil pool. The DB-backed purge assertions
// (terminal purged, active untouched, cascade) live in
// internal/integration/fr17_test.go.

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// requirePool returns a live pool or skips when no test DB is configured.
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

func TestPurgeDisabledOrNoPool(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		pool *pgxpool.Pool
		days int
	}{
		"days 0 (default off)": {pool: nil, days: 0},
		"days negative":        {pool: nil, days: -7},
	} {
		n, err := Purge(ctx, tc.pool, tc.days)
		if err != nil || n != 0 {
			t.Fatalf("%s: Purge = (%d, %v) want (0, nil)", name, n, err)
		}
	}
}

func TestRunIsNoOpWhenDisabled(t *testing.T) {
	// Retention off (days <= 0) or no pool: Run must return immediately
	// rather than start a ticker that would sweep forever.
	for name, tc := range map[string]struct {
		pool *pgxpool.Pool
		days int
	}{
		"disabled": {pool: nil, days: 0},
		"no pool":  {pool: nil, days: 90},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			Run(ctx, tc.pool, tc.days, time.Millisecond, quietLog())
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("%s: Run did not return when disabled", name)
		}
		cancel()
	}
}

// With retention enabled, Run must sweep on the interval and stop promptly
// on cancellation. Run guards on a nil pool, so this needs the test DB
// (same contract as internal/integration): the first sweep runs against a
// database with no terminal rows (0 purged) and the loop keeps ticking
// until ctx is done.
func TestRunSweepsUntilCancelled(t *testing.T) {
	pool := requirePool(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, pool, 90, time.Millisecond, quietLog())
		close(done)
	}()
	// Let a few sweep ticks elapse.
	time.Sleep(30 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("Run returned before cancellation")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}
