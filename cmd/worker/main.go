package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/audit"
	"driveshift/internal/cleanupproc"
	"driveshift/internal/config"
	"driveshift/internal/crypto"
	"driveshift/internal/database"
	"driveshift/internal/fileproc"
	"driveshift/internal/finalizeproc"
	"driveshift/internal/folderproc"
	"driveshift/internal/limiter"
	"driveshift/internal/metrics"
	"driveshift/internal/scanner"
	"driveshift/internal/verifyproc"
	"driveshift/internal/worker"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("config", "error", err)
		os.Exit(1)
	}
	ctx := context.Background()
	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connect", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool); err != nil {
		logger.Error("database migrate", "error", err)
		os.Exit(1)
	}
	box, err := crypto.NewBox(cfg.TokenEncryptionKey)
	if err != nil {
		logger.Error("token box", "error", err)
		os.Exit(1)
	}
	google := googledrive.New(cfg.GoogleClientID, cfg.GoogleClientSecret)
	acctSvc := &accounts.Service{Pool: pool, Box: box, Google: google}
	// Worker identity = hostname + boot UUID (FR10 §3.5), stamped on leases.
	workerID := "worker"
	if host, herr := os.Hostname(); herr == nil && host != "" {
		workerID = host
	}
	var rid [8]byte
	if _, err := rand.Read(rid[:]); err == nil {
		workerID += "-" + hex.EncodeToString(rid[:])
	}

	lim := limiter.New(cfg.GoogleAccountConcurrency)
	// FR17 §3.3: one registry per process, shared by the phase processors
	// and the worker's /metrics endpoint (created by worker.Run when nil).
	reg := metrics.New()
	google.Metrics = reg
	sc := scanner.New(pool, acctSvc, google, workerID)
	sc.DestStorage = acctSvc.Storage // FR9 §3.3 post-scan preflight snapshot
	folders := &folderproc.Processor{Pool: pool, Tokens: acctSvc, Google: google, WorkerID: workerID, Limiter: lim,
		Audit: &audit.Writer{Pool: pool}, Metrics: reg}
	files := &fileproc.Processor{Pool: pool, Tokens: acctSvc, Google: google, WorkerID: workerID, Limiter: lim, Metrics: reg}
	verify := &verifyproc.Processor{Pool: pool, Tokens: acctSvc, Google: google, WorkerID: workerID, Limiter: lim, Metrics: reg}
	cleanup := &cleanupproc.Processor{Pool: pool, Tokens: acctSvc, Google: google, WorkerID: workerID, Limiter: lim, Metrics: reg}
	finalize := &finalizeproc.Processor{Pool: pool, WorkerID: workerID}
	app := &worker.App{
		Pool: pool, Scan: sc, Folders: folders, Files: files, Verify: verify,
		Cleanup: cleanup, Finalize: finalize, Logger: logger,
		Metrics: reg, MetricsToken: cfg.MetricsToken, RetentionDays: cfg.RetentionDays,
	}

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	worker.Run(sigCtx, app, cfg.RabbitMQURL, cfg.WorkerAddr)
}
