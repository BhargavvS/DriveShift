package audit

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TC-FR17-01 (unit): the audit writer's contract — request-ID correlation
// through context, required actor, JSON details, and nil-safety. DB-backed
// row assertions (secret-free grep + actor + request_id columns) live in
// internal/integration/fr17_test.go.

func TestRequestIDRoundTrip(t *testing.T) {
	// WithRequestID must propagate to every audit row written while
	// handling the request without threading it through signatures.
	ctx := WithRequestID(context.Background(), "req-abc")
	if got := RequestID(ctx); got != "req-abc" {
		t.Fatalf("RequestID = %q want req-abc", got)
	}
	// Empty ID is a no-op (never stores a blank correlation value).
	if got := RequestID(WithRequestID(context.Background(), "")); got != "" {
		t.Fatalf("empty id stored as %q", got)
	}
	// No context value → empty, never panics.
	if got := RequestID(context.Background()); got != "" {
		t.Fatalf("bare ctx = %q want empty", got)
	}
	// Nesting overrides (a handler may re-attribute a forwarded request).
	nested := WithRequestID(ctx, "req-inner")
	if got := RequestID(nested); got != "req-inner" {
		t.Fatalf("nested = %q want req-inner", got)
	}
	// Untyped values in the context must not panic the type assertion.
	bad := context.WithValue(context.Background(), ctxRequestID, 42)
	if got := RequestID(bad); got != "" {
		t.Fatalf("non-string value = %q want empty", got)
	}
}

func TestExecArgsShapes(t *testing.T) {
	uid := "u-1"
	mid := "m-1"
	iid := "i-1"

	// Full entry: details marshalled to a JSON object string, request ID
	// passed through as text.
	args := execArgs(Entry{
		UserID: &uid, MigrationID: &mid, ItemID: &iid,
		Actor: UserActor(uid), Action: "migration.created",
		Details:   map[string]any{"mode": "PRESERVE", "roots": 2},
		RequestID: "req-1",
	})
	if len(args) != 7 {
		t.Fatalf("args = %d want 7", len(args))
	}
	if args[3] != "user:u-1" {
		t.Fatalf("actor = %v", args[3])
	}
	if args[4] != "migration.created" {
		t.Fatalf("action = %v", args[4])
	}
	details, ok := args[5].(string)
	if !ok || !strings.Contains(details, `"mode":"PRESERVE"`) {
		t.Fatalf("details = %#v want JSON object", args[5])
	}
	if args[6] != "req-1" {
		t.Fatalf("request id = %v", args[6])
	}

	// Minimal entry: nil details become "{}" (valid jsonb, not NULL), and a
	// missing request ID binds SQL NULL rather than "". Typed nil pointers
	// (*string)(nil) are what pgx receives for unset columns — it binds
	// them as SQL NULL, so assert the pointer itself is nil, not untyped nil.
	args = execArgs(Entry{Actor: SystemActor("worker"), Action: "scan.completed"})
	for i, name := range []string{"user_id", "migration_id", "item_id"} {
		s, isStr := args[i].(*string)
		if !isStr || s != nil {
			t.Fatalf("%s = %#v want nil *string", name, args[i])
		}
	}
	if args[5] != "{}" {
		t.Fatalf("details = %q want {}", args[5])
	}
	if args[6] != nil {
		t.Fatalf("empty request id = %#v want nil", args[6])
	}
}

func TestActorHelpers(t *testing.T) {
	if UserActor("abc") != "user:abc" {
		t.Fatalf("UserActor = %q", UserActor("abc"))
	}
	if SystemActor("scanner") != "system:scanner" {
		t.Fatalf("SystemActor = %q", SystemActor("scanner"))
	}
}

// Audit must never break the operation it observes: a writer without a
// pool is a no-op, not a panic.
func TestWriterNilSafety(t *testing.T) {
	var nilWriter *Writer
	nilWriter.WriteBestEffort(context.Background(), Entry{Actor: "system:x", Action: "a"})
	if err := nilWriter.Write(context.Background(), Entry{Actor: "system:x", Action: "a"}); err != nil {
		t.Fatalf("nil writer Write = %v want nil", err)
	}
	empty := &Writer{}
	empty.WriteBestEffort(context.Background(), Entry{Actor: "system:x", Action: "a"})
	if err := empty.Write(context.Background(), Entry{Actor: "system:x", Action: "a"}); err != nil {
		t.Fatalf("pool-less Write = %v want nil", err)
	}
}

// WriteTx runs inside a caller-supplied transaction: assert it binds the
// same argument shape through the execer interface.
func TestWriteTxUsesProvidedExecer(t *testing.T) {
	rec := &recordingExecer{}
	err := WriteTx(context.Background(), rec, Entry{
		Actor: UserActor("u"), Action: "migration.paused",
		Details: map[string]any{"reason": "user"},
	})
	if err != nil {
		t.Fatalf("WriteTx = %v", err)
	}
	if rec.sql == "" || !strings.Contains(rec.sql, "INSERT INTO audit_logs") {
		t.Fatalf("sql = %q", rec.sql)
	}
	if len(rec.args) != 7 {
		t.Fatalf("args = %d want 7", len(rec.args))
	}
	if rec.args[4] != "migration.paused" {
		t.Fatalf("action = %v", rec.args[4])
	}
}

type recordingExecer struct {
	sql  string
	args []any
}

func (r *recordingExecer) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	r.sql = sql
	r.args = args
	return pgconn.CommandTag{}, nil
}
