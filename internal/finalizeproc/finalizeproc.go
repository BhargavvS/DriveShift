// Package finalizeproc is the FR16/FR14 phase coordinator for terminal
// transitions: cancel finalisation (once no leases are live), the
// cleanup-approval gate (FR15 §3.1), and final outcome derivation
// (FR14 §3.5: COMPLETED / PARTIALLY_COMPLETED / FAILED — never COMPLETED
// with unresolved required items).
package finalizeproc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Processor struct {
	Pool     *pgxpool.Pool
	WorkerID string
}

// Counts is the row-derived outcome input (reads never trust counters).
type Counts struct {
	Required        int
	Verified        int
	FailedOrBlocked int
	ScanCompleted   bool
}

// DeriveOutcome implements FR14 §3.5.
func DeriveOutcome(c Counts) string {
	if !c.ScanCompleted {
		return "FAILED" // scan never completable = job-level catastrophe
	}
	if c.Required == 0 {
		return "FAILED"
	}
	if c.Verified >= c.Required && c.FailedOrBlocked == 0 {
		return "COMPLETED"
	}
	if c.Verified > 0 {
		return "PARTIALLY_COMPLETED"
	}
	return "FAILED"
}

var terminalStatuses = map[string]bool{
	"COMPLETED": true, "PARTIALLY_COMPLETED": true, "FAILED": true, "CANCELLED": true,
}

func (p *Processor) Step(ctx context.Context, migrationID string) (bool, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE status NOT IN ('COMPLETED','PARTIALLY_COMPLETED','FAILED','CANCELLED')
		  AND (current_phase='FINALIZE' OR cancel_requested_at IS NOT NULL)
		  AND ($1 = '' OR id::text = $1)
		ORDER BY updated_at LIMIT 5`, migrationID)
	if err != nil {
		return false, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, id := range ids {
		done, err := p.stepOne(ctx, id)
		if err != nil {
			return false, err
		}
		if done {
			return true, nil
		}
	}
	return false, nil
}

func (p *Processor) stepOne(ctx context.Context, migID string) (bool, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var status, phase, intent string
	var pausedAt, cancelAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT status, current_phase, paused_at, cancel_requested_at,
		       COALESCE(options->>'sourceCleanup','KEEP_SOURCE')
		FROM migrations WHERE id=$1 FOR UPDATE`, migID).
		Scan(&status, &phase, &pausedAt, &cancelAt, &intent)
	if err != nil {
		return false, err
	}
	if terminalStatuses[status] {
		return false, nil
	}

	if cancelAt != nil {
		// Cancel finalises only once no leases are live (FR16 E3): in-flight
		// calls settle and persist first; expired leases reconcile later
		// only if a human keeps the copies (destination stays as-is).
		var live int
		if err := tx.QueryRow(ctx, `
			SELECT
			 (SELECT count(*) FROM migration_items WHERE migration_id=$1
			    AND copy_status='IN_PROGRESS' AND locked_until >= now())
			+ (SELECT count(*) FROM migration_folder_mappings WHERE migration_id=$1
			    AND status IN ('CREATING','VERIFYING') AND locked_until >= now())
			+ (SELECT count(*) FROM migration_scan_tasks WHERE migration_id=$1
			    AND status='RUNNING' AND locked_until >= now())`, migID).Scan(&live); err != nil {
			return false, err
		}
		if live > 0 {
			return false, nil
		}
		return p.finish(ctx, tx, migID, "CANCELLED", "migration.cancelled")
	}

	if pausedAt != nil || phase != "FINALIZE" {
		return false, nil
	}

	// Approval gate (FR15 §3.1): TRASH intent without a recorded approval
	// parks in AWAITING_APPROVAL; the approval endpoint wakes cleanup.
	if intent == "TRASH_SOURCE" {
		var approvals int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM migration_approvals WHERE migration_id=$1`, migID).Scan(&approvals); err != nil {
			return false, err
		}
		if approvals == 0 {
			if status != "AWAITING_APPROVAL" {
				if _, err := tx.Exec(ctx, `
					UPDATE migrations SET status='AWAITING_APPROVAL', updated_at=now() WHERE id=$1`, migID); err != nil {
					return false, err
				}
				return true, tx.Commit(ctx)
			}
			return false, nil
		}
	}

	counts, err := p.counts(ctx, tx, migID)
	if err != nil {
		return false, err
	}
	outcome := DeriveOutcome(counts)
	action := "migration." + lowerOutcome(outcome)
	return p.finish(ctx, tx, migID, outcome, action)
}

func lowerOutcome(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func (p *Processor) counts(ctx context.Context, tx pgx.Tx, migID string) (Counts, error) {
	var c Counts
	var scanStatus string
	if err := tx.QueryRow(ctx, `SELECT scan_status FROM migrations WHERE id=$1`, migID).Scan(&scanStatus); err != nil {
		return c, err
	}
	c.ScanCompleted = scanStatus == "COMPLETED"
	err := tx.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE entry_type IN ('FILE','FOLDER') AND copy_status <> 'SKIPPED'),
			count(*) FILTER (WHERE entry_type IN ('FILE','FOLDER') AND copy_status <> 'SKIPPED'
				AND verification_status='VERIFIED'),
			count(*) FILTER (WHERE entry_type IN ('FILE','FOLDER')
				AND (copy_status IN ('FAILED_PERMANENT','BLOCKED') OR verification_status='FAILED'))
		FROM migration_items WHERE migration_id=$1`, migID).
		Scan(&c.Required, &c.Verified, &c.FailedOrBlocked)
	return c, err
}

func (p *Processor) finish(ctx context.Context, tx pgx.Tx, migID, status, action string) (bool, error) {
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET status=$2, current_phase='DONE', completed_at=now(), updated_at=now()
		WHERE id=$1`, migID, status); err != nil {
		return false, err
	}
	details, _ := json.Marshal(map[string]any{"status": status})
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs(migration_id, actor, action, details)
		VALUES($1,'system:coordinator',$2,$3::jsonb)`, migID, action, string(details)); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
