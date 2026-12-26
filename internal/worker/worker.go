package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run is the worker skeleton (FR10 execution arrives in the next backend slice):
// it verifies DB connectivity and heartbeats until ctx is cancelled.
func Run(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	logger.Info("worker started (skeleton — execution loop lands with FR10)")
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Info("worker stopped")
			return
		case <-ticker.C:
			if err := pool.Ping(ctx); err != nil {
				logger.Warn("worker db ping failed", "error", err)
			}
		}
	}
}
