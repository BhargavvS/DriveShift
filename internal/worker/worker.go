// Package worker is the FR10 background-processing host: a recovery loop
// that drains PostgreSQL work by phase (SCAN → folder → file processors),
// plus an optional RabbitMQ wakeup consumer that accelerates the same
// drain. PostgreSQL state is the authority in both paths (§3.4): losing
// the broker, a message, or this process at any point loses nothing —
// leases expire and the recovery loop re-claims from committed state.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/cleanupproc"
	"driveshift/internal/fileproc"
	"driveshift/internal/finalizeproc"
	"driveshift/internal/folderproc"
	"driveshift/internal/metrics"
	"driveshift/internal/queue"
	"driveshift/internal/retention"
	"driveshift/internal/scanner"
	"driveshift/internal/verifyproc"
)

// App bundles the phase processors behind one drain interface.
type App struct {
	Pool     *pgxpool.Pool
	Scan     *scanner.Scanner
	Folders  *folderproc.Processor
	Files    *fileproc.Processor
	Verify   *verifyproc.Processor
	Cleanup  *cleanupproc.Processor
	Finalize *finalizeproc.Processor
	Logger   *slog.Logger

	// Metrics is the shared FR17 §3.3 registry (created by Run when nil);
	// wire the same instance into the adapter and processors so one scrape
	// sees API + worker series.
	Metrics *metrics.Registry
	// MetricsToken gates GET /metrics (FR17 E6; empty = open, dev only).
	MetricsToken string
	// RetentionDays enables the FR17 §3.6 purge sweeper (0 = off, the
	// local-MVP default).
	RetentionDays int
}

func (a *App) logger() *slog.Logger {
	if a.Logger != nil {
		return a.Logger
	}
	return slog.Default()
}

// StepAny performs one unit of work for any migration, in phase order.
func (a *App) StepAny(ctx context.Context) (bool, error) {
	if done, err := a.Scan.Step(ctx); err != nil || done {
		return done, err
	}
	if done, err := a.Folders.Step(ctx, ""); err != nil || done {
		return done, err
	}
	if done, err := a.Files.Step(ctx, ""); err != nil || done {
		return done, err
	}
	if a.Verify != nil {
		if done, err := a.Verify.Step(ctx, ""); err != nil || done {
			return done, err
		}
	}
	if a.Cleanup != nil {
		if done, err := a.Cleanup.Step(ctx, ""); err != nil || done {
			return done, err
		}
	}
	if a.Finalize == nil {
		return false, nil
	}
	return a.Finalize.Step(ctx, "")
}

// DrainMigration drains one migration by dispatching on its current DB
// phase until no work is claimable right now (FR10 §3.3 drain loop).
// Out-of-phase wakeups degenerate to a no-op pass (E7); terminal,
// paused, action-required, and not-yet-implemented phases (FILE_VERIFY+,
// FR13) return immediately.
func (a *App) DrainMigration(ctx context.Context, migrationID string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var phase, status string
		var cancelAt *time.Time
		err := a.Pool.QueryRow(ctx, `
			SELECT current_phase, status, cancel_requested_at FROM migrations WHERE id=$1`, migrationID).
			Scan(&phase, &status, &cancelAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // nonexistent migration: ack & discard (E6)
		}
		if err != nil {
			return err
		}
		var done bool
		switch {
		case cancelAt != nil && a.Finalize != nil:
			// Cancel finalisation pre-empts phase dispatch (FR16 §3.3):
			// in-flight work settles via leases, then CANCELLED.
			done, err = a.Finalize.Step(ctx, migrationID)
			if err != nil {
				return err
			}
			if !done {
				return nil
			}
			continue
		}
		switch phase {
		case "SCAN":
			if status != "QUEUED" && status != "SCANNING" {
				return nil
			}
			done, err = a.Scan.StepMigration(ctx, migrationID)
		case "FOLDER_CREATE", "FOLDER_VERIFY":
			if status != "IN_PROGRESS" {
				return nil
			}
			done, err = a.Folders.Step(ctx, migrationID)
		case "FILE_COPY":
			if status != "IN_PROGRESS" {
				return nil
			}
			done, err = a.Files.Step(ctx, migrationID)
		case "FILE_VERIFY":
			if status != "IN_PROGRESS" || a.Verify == nil {
				return nil
			}
			done, err = a.Verify.Step(ctx, migrationID)
		case "SOURCE_CLEANUP":
			if status != "CLEANING_UP" || a.Cleanup == nil {
				return nil
			}
			done, err = a.Cleanup.Step(ctx, migrationID)
		case "FINALIZE":
			if a.Finalize == nil {
				return nil
			}
			done, err = a.Finalize.Step(ctx, migrationID)
		default:
			return nil
		}
		if err != nil {
			return err
		}
		if !done {
			return nil
		}
	}
}

// Run hosts the consumer (when a broker URL is configured), the DB
// recovery/drain loop, and the worker health listener (FR10 §3.5 / FR17
// §3.3: live, ready, and /metrics) until ctx is cancelled — then stops
// claiming new work (in-flight Google calls see ctx cancellation; leases
// recover anything uncertain, E10).
func Run(ctx context.Context, app *App, queueURL, workerHTTPAddr string) {
	log := app.logger()
	if app.Metrics == nil {
		app.Metrics = metrics.New()
	}
	if queueURL != "" {
		go queue.Consume(ctx, queueURL, log, func(c context.Context, migID string) error {
			return app.DrainMigration(c, migID)
		})
	} else {
		log.Warn("RABBITMQ_URL unset: wakeups rely on the DB recovery loop only")
	}
	if workerHTTPAddr != "" {
		go serveHealth(ctx, app, queueURL, workerHTTPAddr, log)
	}
	if app.RetentionDays > 0 && app.Pool != nil {
		// FR17 §3.6: config-driven purge of terminal records (default off
		// in local MVP — RETENTION_DAYS must be set explicitly).
		go retention.Run(ctx, app.Pool, app.RetentionDays, time.Hour, log)
	}

	log.Info("worker started", "workerId", app.Scan.WorkerID)
	for {
		if ctx.Err() != nil {
			log.Info("worker stopped")
			return
		}
		progressed, err := app.StepAny(ctx)
		switch {
		case err != nil:
			log.Warn("worker step failed", "error", err)
			if !sleepCtx(ctx, time.Second) {
				log.Info("worker stopped")
				return
			}
		case progressed:
			// Drain: keep claiming immediately.
		default:
			if !sleepCtx(ctx, 2*time.Second) {
				log.Info("worker stopped")
				return
			}
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// healthMux builds the worker's FR10 §3.5 / FR17 §3.5 surface: liveness
// (process only), readiness (DB **and** RabbitMQ when configured), and the
// FR17 §3.3 Prometheus endpoint (bearer-gated by MetricsToken).
func healthMux(app *App, queueURL string) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"alive"}`))
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		checks := map[string]string{}
		ready := true
		pctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if app.Pool == nil {
			checks["database"] = "down"
			ready = false
		} else if err := app.Pool.Ping(pctx); err != nil {
			checks["database"] = "down"
			ready = false
		} else {
			checks["database"] = "up"
		}
		if queueURL != "" {
			if err := queue.Ping(queueURL); err != nil {
				checks["rabbitmq"] = "down"
				ready = false
			} else {
				checks["rabbitmq"] = "up"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"not_ready","checks":` + mustJSON(checks) + `}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ready","checks":` + mustJSON(checks) + `}`))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		reg := app.Metrics
		if reg == nil {
			reg = metrics.New()
		}
		collectors := []metrics.Collector{metrics.DBCollectors(app.Pool)}
		if queueURL != "" {
			u := queueURL
			collectors = append(collectors, func() []metrics.Sample {
				if n, err := queue.Depth(u); err == nil {
					return []metrics.Sample{{Name: "driveshift_queue_depth", Value: float64(n)}}
				}
				return nil
			})
		}
		reg.HTTPHandler(app.MetricsToken, collectors...).ServeHTTP(w, r)
	})
	return mux
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func serveHealth(ctx context.Context, app *App, queueURL, addr string, log *slog.Logger) {
	srv := &http.Server{Addr: addr, Handler: healthMux(app, queueURL), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Info("worker health listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) && ctx.Err() == nil {
		log.Warn("worker health server stopped", "error", err)
	}
}
