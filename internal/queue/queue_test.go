package queue

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

// TC-FR10-03/04 (unit): poison-payload rejection contract and the
// no-broker behaviours. Broker-backed flows (publish confirms, DLQ
// routing, duplicate wakeups) are covered by the compose-based checks in
// testcases.md §10; these pin the DB-authoritative message contract.

func TestParseWakeup(t *testing.T) {
	// Valid: IDs only, never file data or tokens (D-10).
	w, ok := ParseWakeup([]byte(`{"eventId":"e1","eventType":"migration.work_requested","migrationId":"m-1"}`))
	if !ok || w.MigrationID != "m-1" || w.EventID != "e1" {
		t.Fatalf("valid = %+v ok=%v", w, ok)
	}
	// Poison → DLQ (FR10 E6): malformed JSON, empty body, missing ID.
	for _, body := range []string{
		`{broken`,
		``,
		`{}`,
		`{"eventId":"e1"}`,
		`{"migrationId":""}`,
		`"just a string"`,
		`[]`,
	} {
		if w, ok := ParseWakeup([]byte(body)); ok {
			t.Fatalf("poison %q parsed as %+v", body, w)
		}
	}
	// Extra unknown fields are tolerated (forward compatibility) but a
	// missing migrationId is never guessable from them.
	if _, ok := ParseWakeup([]byte(`{"migrationId":"m","futureField":123}`)); !ok {
		t.Fatal("unknown fields must not poison a valid wakeup")
	}
}

func TestPingAndDepthWithoutBroker(t *testing.T) {
	// Empty URL = "not configured": ready-check must not fail (FR10 §3.5).
	if err := Ping(""); err != nil {
		t.Fatalf("Ping(\"\") = %v want nil", err)
	}
	// An unreachable broker reports the failure rather than pretending.
	if err := Ping("amqp://127.0.0.1:1"); err == nil {
		t.Fatal("Ping against dead broker must error")
	}
	if _, err := Depth("amqp://127.0.0.1:1"); err == nil {
		t.Fatal("Depth against dead broker must error (sample dropped)")
	}
}

func TestConsumeWithNoURLIdlesUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		Consume(ctx, "", slog.Default(), func(context.Context, string) error { return nil })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Consume(\"\") did not return on cancelled ctx")
	}
}

func TestConsumeWithNoURLBlocksUntilCancelled(t *testing.T) {
	// Unconfigured broker must idle (not spin) until shutdown.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Consume(ctx, "", slog.Default(), func(context.Context, string) error { return nil })
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Consume returned before cancellation")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Consume did not stop after cancel")
	}
}
