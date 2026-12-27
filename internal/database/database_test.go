package database

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TC-DB-UNIT-*: connection/config failure modes not needing a live DB.
// Migration application itself is exercised by internal/integration.

func TestConnectRejectsBadURLs(t *testing.T) {
	for _, u := range []string{"", "://bad", "postgres://", "mysql://x"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := Connect(ctx, u)
		cancel()
		if err == nil {
			t.Fatalf("url %q must error", u)
		}
	}
}

func TestConnectUnreachableTimesOutWrapped(t *testing.T) {
	// Closed port on loopback: ping must fail (wrapped), not hang forever.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := Connect(ctx, "postgres://postgres@127.0.0.1:1/driveshift_test?connect_timeout=2")
	if err == nil {
		t.Fatal("unreachable DB must error")
	}
	if !strings.Contains(err.Error(), "ping") && !strings.Contains(err.Error(), "connect") && !strings.Contains(err.Error(), "dial") {
		t.Fatalf("expected ping/connect error, got %v", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatal("connect must be bounded")
	}
}
