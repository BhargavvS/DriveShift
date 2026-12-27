package metrics

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DBCollectors derives FR17 §3.3 gauges from PostgreSQL truth at scrape
// time: outbox backlog + age, in-flight jobs by phase/status, terminal
// outcomes, expired leases, and REAUTH_REQUIRED accounts. Query failures
// yield no samples (scrape still succeeds with counters/process defaults).
func DBCollectors(pool *pgxpool.Pool) Collector {
	if pool == nil {
		return func() []Sample { return nil }
	}
	return func() []Sample {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var out []Sample

		var pending int64
		var oldestAge float64
		if err := pool.QueryRow(ctx, `
			SELECT count(*), COALESCE(EXTRACT(EPOCH FROM (now() - min(created_at))),0)
			FROM migration_outbox WHERE status IN ('PENDING','PUBLISHING')`).Scan(&pending, &oldestAge); err == nil {
			out = append(out,
				Sample{Name: "driveshift_outbox_pending", Value: float64(pending)},
				Sample{Name: "driveshift_outbox_oldest_pending_age_seconds", Value: oldestAge})
		}

		rows, err := pool.Query(ctx, `
			SELECT current_phase, status, count(*) FROM migrations
			WHERE status NOT IN ('COMPLETED','PARTIALLY_COMPLETED','FAILED','CANCELLED')
			GROUP BY current_phase, status`)
		if err == nil {
			for rows.Next() {
				var phase, status string
				var n int64
				if err := rows.Scan(&phase, &status, &n); err == nil {
					out = append(out, Sample{
						Name:   "driveshift_migration_jobs_inflight",
						Labels: map[string]string{"phase": phase, "status": status},
						Value:  float64(n),
					})
				}
			}
			rows.Close()
		}

		rows, err = pool.Query(ctx, `
			SELECT status, count(*) FROM migrations
			WHERE status IN ('COMPLETED','PARTIALLY_COMPLETED','FAILED','CANCELLED')
			GROUP BY status`)
		if err == nil {
			for rows.Next() {
				var status string
				var n int64
				if err := rows.Scan(&status, &n); err == nil {
					out = append(out, Sample{
						Name:   "driveshift_migrations_terminal_total",
						Labels: map[string]string{"status": status},
						Value:  float64(n),
					})
				}
			}
			rows.Close()
		}

		var expired int64
		if err := pool.QueryRow(ctx, `
			SELECT
			 (SELECT count(*) FROM migration_items WHERE copy_status='IN_PROGRESS' AND locked_until < now())
			+ (SELECT count(*) FROM migration_folder_mappings WHERE status IN ('CREATING','VERIFYING') AND locked_until < now())
			+ (SELECT count(*) FROM migration_scan_tasks WHERE status='RUNNING' AND locked_until < now())`).Scan(&expired); err == nil {
			out = append(out, Sample{Name: "driveshift_lease_expired", Value: float64(expired)})
		}

		var reauth int64
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM connected_accounts WHERE status='REAUTH_REQUIRED'`).Scan(&reauth); err == nil {
			out = append(out, Sample{Name: "driveshift_reauth_required_accounts", Value: float64(reauth)})
		}
		return out
	}
}
