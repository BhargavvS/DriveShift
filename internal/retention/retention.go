// Package retention implements the FR17 §3.6 config-driven purge: terminal
// migrations older than RETENTION_DAYS have their manifest/outbox/audit
// records deleted (our records only — never Drive objects, never
// non-terminal jobs). Default off (0) in local MVP; production recommended
// 90 days. Purges run under the migration row lock like controls (E5).
package retention

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run sweeps on an interval until ctx is cancelled (FR17 §3.6). days <= 0 is
// a no-op: retention is off by default in the local MVP and must be opted
// into with RETENTION_DAYS.
func Run(ctx context.Context, pool *pgxpool.Pool, days int, interval time.Duration, log *slog.Logger) {
	if days <= 0 || pool == nil {
		return
	}
	if interval <= 0 {
		interval = time.Hour
	}
	if log == nil {
		log = slog.Default()
	}
	log.Info("retention sweeper started", "retentionDays", days, "interval", interval.String())
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := Purge(ctx, pool, days)
			switch {
			case err != nil:
				log.Warn("retention purge failed", "error", err)
			case n > 0:
				log.Info("retention purged terminal migrations", "count", n, "retentionDays", days)
			}
		}
	}
}

// Purge deletes up to batch terminal migrations completed before the
// cutoff, returning how many were purged. days <= 0 disables (returns 0).
func Purge(ctx context.Context, pool *pgxpool.Pool, days int) (int, error) {
	if days <= 0 || pool == nil {
		return 0, nil
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	rows, err := pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE status IN ('COMPLETED','PARTIALLY_COMPLETED','FAILED','CANCELLED')
		  AND completed_at IS NOT NULL AND completed_at < $1
		ORDER BY completed_at LIMIT 200 FOR UPDATE`, cutoff)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	// Lock-then-delete per migration keeps the E5 race with manual retry
	// safe: retry takes the same row lock (a purged row reads as 404).
	purged := 0
	for _, id := range ids {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return purged, err
		}
		var locked string
		err = tx.QueryRow(ctx, `SELECT id::text FROM migrations WHERE id=$1 FOR UPDATE`, id).Scan(&locked)
		if err != nil {
			_ = tx.Rollback(ctx)
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM audit_logs WHERE migration_id=$1`, id); err != nil {
			_ = tx.Rollback(ctx)
			return purged, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM migration_outbox WHERE aggregate_id=$1`, id); err != nil {
			_ = tx.Rollback(ctx)
			return purged, err
		}
		// Children cascade from migrations (items/tasks/mappings/approvals/
		// idempotency keys FK ON DELETE CASCADE).
		if _, err := tx.Exec(ctx, `DELETE FROM migrations WHERE id=$1`, id); err != nil {
			_ = tx.Rollback(ctx)
			return purged, err
		}
		if err := tx.Commit(ctx); err != nil {
			return purged, err
		}
		purged++
	}
	return purged, nil
}
