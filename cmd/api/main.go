package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/auth"
	"driveshift/internal/config"
	"driveshift/internal/crypto"
	"driveshift/internal/database"
	"driveshift/internal/server"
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
	cursorBox, err := crypto.NewBox(cfg.CursorEncryptionKey)
	if err != nil {
		logger.Error("cursor box", "error", err)
		os.Exit(1)
	}
	google := googledrive.New(cfg.GoogleClientID, cfg.GoogleClientSecret)
	srv := &server.Server{
		Cfg:  cfg,
		Auth: &auth.Store{Pool: pool},
		Accounts: &accounts.Service{
			Pool: pool, Box: box, Google: google, CursorBox: cursorBox,
			PreviewMaxBytes: cfg.PreviewMaxBytes, PreviewPDFMaxBytes: cfg.PreviewPDFMaxBytes,
		},
		Google: google,
	}
	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("api listening", "addr", cfg.HTTPAddr, "env", cfg.Env)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("api serve", "error", err)
			os.Exit(1)
		}
	}()

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	logger.Info("api stopped")
}
