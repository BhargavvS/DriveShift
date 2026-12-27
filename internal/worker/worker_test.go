package worker

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"driveshift/internal/scanner"
)

// TC-WORKER-UNIT-*: FR10 drain-loop shutdown discipline (DB stepping itself
// is covered in internal/integration scanner tests).

func TestSleepCtxCancelledAndElapsed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Hour) {
		t.Fatal("cancelled sleep must return false immediately")
	}
	start := time.Now()
	if !sleepCtx(context.Background(), 20*time.Millisecond) {
		t.Fatal("elapsed sleep must return true")
	}
	if time.Since(start) < 15*time.Millisecond {
		t.Fatal("sleep returned early")
	}
}

func TestRunReturnsImmediatelyWhenContextCancelled(t *testing.T) {
	// Pre-cancelled ctx: Run must exit without ever stepping the scanner
	// (nil pool would panic if Step were called).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sc := scanner.New(nil, nil, nil, "worker-test")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app := &App{Scan: sc, Logger: logger}
	done := make(chan struct{})
	go func() {
		Run(ctx, app, "", "")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop on cancelled context")
	}
}
