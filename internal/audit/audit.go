// Package audit is the single append-only audit writer (FR17 §3.1) shared
// by API and worker. Rows are insert-only; details are safe fields only
// (IDs, counts, statuses, error codes — never tokens, codes, contents, or
// raw provider bodies). Best-effort callers use WriteBestEffort; writers
// inside a state-transition transaction use WriteTx so the audit row and
// the state change commit (or roll back) together.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ctxKey string

const ctxRequestID ctxKey = "requestID"

// WithRequestID attaches the HTTP request correlation ID to ctx so every
// audit row written while handling that request carries request_id
// (FR17 §3.1) without threading it through every service signature.
func WithRequestID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxRequestID, id)
}

// RequestID returns the correlation ID stored by WithRequestID ("" if none).
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(ctxRequestID).(string)
	return v
}

// Entry is one audit_logs row. Actor is required: "user:<uuid>" or
// "system:<component>".
type Entry struct {
	UserID      *string
	MigrationID *string
	ItemID      *string
	Actor       string
	Action      string
	Details     map[string]any
	RequestID   string
}

const insertSQL = `
	INSERT INTO audit_logs(user_id, migration_id, migration_item_id, actor, action, details, request_id)
	VALUES($1,$2,$3,$4,$5,$6::jsonb,$7)`

func execArgs(e Entry) []any {
	var details string
	if e.Details != nil {
		b, _ := json.Marshal(e.Details)
		details = string(b)
	} else {
		details = "{}"
	}
	reqID := any(nil)
	if e.RequestID != "" {
		reqID = e.RequestID
	}
	return []any{e.UserID, e.MigrationID, e.ItemID, e.Actor, e.Action, details, reqID}
}

// Writer persists audit entries via the shared pool.
type Writer struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
}

func (w *Writer) logger() *slog.Logger {
	if w != nil && w.Logger != nil {
		return w.Logger
	}
	return slog.Default()
}

// Write inserts one entry; errors propagate (use inside transactions).
func (w *Writer) Write(ctx context.Context, e Entry) error {
	if w == nil || w.Pool == nil {
		return nil
	}
	_, err := w.Pool.Exec(ctx, insertSQL, execArgs(e)...)
	return err
}

// WriteBestEffort logs and swallows failures — audit must never break the
// user-facing operation it observes.
func (w *Writer) WriteBestEffort(ctx context.Context, e Entry) {
	if w == nil || w.Pool == nil {
		return
	}
	if err := w.Write(ctx, e); err != nil {
		w.logger().Warn("audit write failed", "action", e.Action, "error", err)
	}
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// WriteTx inserts within an existing transaction (state + audit atomicity).
func WriteTx(ctx context.Context, tx execer, e Entry) error {
	_, err := tx.Exec(ctx, insertSQL, execArgs(e)...)
	return err
}

func UserActor(userID string) string      { return "user:" + userID }
func SystemActor(component string) string { return "system:" + component }
