package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration (env-only, FR17 §3.5).
type Config struct {
	Env          string
	HTTPAddr     string
	WorkerAddr   string
	DatabaseURL  string
	FrontendURL  string
	PublicAPIURL string

	GoogleClientID     string
	GoogleClientSecret string
	SigninRedirectURL  string
	ConnectRedirectURL string
	SourceScopes       []string
	DestinationScopes  []string

	TokenEncryptionKey  []byte // 32 bytes, base64 in env
	SessionCookieSecure bool

	// CursorEncryptionKey encrypts browser pagination cursors (FR4 §3.3):
	// CURSOR_ENCRYPTION_KEY env (base64 32B) when set, else derived from the
	// token key with domain separation so rotation still invalidates cursors.
	CursorEncryptionKey []byte
	// PreviewMaxBytes caps image/text/download/export previews (FR4 §3.6,
	// default 25 MB); PreviewPDFMaxBytes caps PDF/media streams (default 100 MB).
	PreviewMaxBytes    int64
	PreviewPDFMaxBytes int64

	// FR10 background processing: RabbitMQ wakeup broker (empty = DB polling
	// only, which is sufficient alone per §3.4 but slower to wake), outbox
	// publisher poll interval, and the per-Google-account in-flight cap.
	RabbitMQURL              string
	OutboxPollInterval       time.Duration
	GoogleAccountConcurrency int

	// FR17: optional bearer token protecting GET /metrics (empty = open,
	// loopback dev only); retention sweeper horizon in days (0 = off).
	MetricsToken  string
	RetentionDays int
}

func envInt64(key string, def int64) (int64, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer (bytes)", key)
	}
	return n, nil
}

// loadCursorKey returns CURSOR_ENCRYPTION_KEY (base64 32B) when set, else a
// domain-separated derivation from the token key (FR4 §3.3: separate key
// material; rotating it intentionally invalidates outstanding cursors).
func loadCursorKey(tokenKey []byte) ([]byte, error) {
	if v := strings.TrimSpace(os.Getenv("CURSOR_ENCRYPTION_KEY")); v != "" {
		decoded, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("CURSOR_ENCRYPTION_KEY must be base64-encoded 32 bytes")
		}
		return decoded, nil
	}
	mac := hmac.New(sha256.New, tokenKey)
	mac.Write([]byte("driveshift-cursor-v1"))
	return mac.Sum(nil), nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func parseScopes(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// loadDotEnv reads a local .env (repo root or parent) into the process
// environment for variables not already set. Real environment wins.
func loadDotEnv() {
	for _, path := range []string{".env", "../.env"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			val = strings.Trim(strings.TrimSpace(val), `"'`)
			if key != "" && os.Getenv(key) == "" {
				_ = os.Setenv(key, val)
			}
		}
		return
	}
}

func Load() (*Config, error) {
	loadDotEnv()
	cfg := &Config{
		Env:                 envOr("APP_ENV", "local"),
		HTTPAddr:            envOr("HTTP_ADDR", ":8080"),
		WorkerAddr:          envOr("WORKER_HTTP_ADDR", ":8081"),
		DatabaseURL:         strings.TrimSpace(os.Getenv("DATABASE_URL")),
		FrontendURL:         strings.TrimRight(envOr("FRONTEND_BASE_URL", "http://localhost:3000"), "/"),
		PublicAPIURL:        strings.TrimRight(envOr("PUBLIC_API_BASE_URL", "http://localhost:8080"), "/"),
		GoogleClientID:      os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret:  os.Getenv("GOOGLE_CLIENT_SECRET"),
		// Full drive scope for both intents: verified live 2026-12-29 that
		// drive.readonly/drive.file tokens get storageQuota silently omitted
		// and rootFolderId rejected (400 invalidParameter) by about.get —
		// those fields require the full drive scope. It also satisfies the
		// FR15 cleanup scope gate and destination-authenticated copies.
		SourceScopes:        parseScopes(envOr("GOOGLE_SOURCE_SCOPES", "openid,profile,email,https://www.googleapis.com/auth/drive")),
		DestinationScopes:   parseScopes(envOr("GOOGLE_DESTINATION_SCOPES", "openid,profile,email,https://www.googleapis.com/auth/drive")),
		SessionCookieSecure: envOr("SESSION_COOKIE_SECURE", "false") == "true",
	}
	if strings.TrimSpace(os.Getenv("PUBLIC_API_BASE_URL")) == "" {
		// Derive from the listen addr so Google redirect URIs always point at
		// the port the API actually runs on (avoids 8080-vs-8081 mismatches).
		port := cfg.HTTPAddr
		if idx := strings.LastIndex(port, ":"); idx >= 0 {
			port = port[idx+1:]
		}
		cfg.PublicAPIURL = "http://localhost:" + port
	}
	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	keyB64 := strings.TrimSpace(os.Getenv("TOKEN_ENCRYPTION_KEY"))
	if keyB64 == "" {
		return nil, fmt.Errorf("TOKEN_ENCRYPTION_KEY is required (base64-encoded 32-byte key)")
	}
	key, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("TOKEN_ENCRYPTION_KEY must be base64-encoded 32 bytes")
	}
	cfg.TokenEncryptionKey = key
	cursorKey, err := loadCursorKey(key)
	if err != nil {
		return nil, err
	}
	cfg.CursorEncryptionKey = cursorKey
	if cfg.PreviewMaxBytes, err = envInt64("PREVIEW_MAX_BYTES", 25<<20); err != nil {
		return nil, err
	}
	if cfg.PreviewPDFMaxBytes, err = envInt64("PREVIEW_PDF_MAX_BYTES", 100<<20); err != nil {
		return nil, err
	}
	cfg.RabbitMQURL = strings.TrimSpace(os.Getenv("RABBITMQ_URL"))
	cfg.OutboxPollInterval = time.Second
	if v := strings.TrimSpace(os.Getenv("OUTBOX_POLL_INTERVAL")); v != "" {
		d, derr := time.ParseDuration(v)
		if derr != nil || d <= 0 {
			return nil, fmt.Errorf("OUTBOX_POLL_INTERVAL must be a positive duration (e.g. 1s)")
		}
		cfg.OutboxPollInterval = d
	}
	acctConc, err := envInt64("GOOGLE_ACCOUNT_CONCURRENCY", 4)
	if err != nil {
		return nil, err
	}
	cfg.GoogleAccountConcurrency = int(acctConc)
	cfg.MetricsToken = strings.TrimSpace(os.Getenv("METRICS_TOKEN"))
	if v := strings.TrimSpace(os.Getenv("RETENTION_DAYS")); v != "" {
		n, derr := strconv.Atoi(v)
		if derr != nil || n < 0 {
			return nil, fmt.Errorf("RETENTION_DAYS must be a non-negative integer (0 = off)")
		}
		cfg.RetentionDays = n
	}
	if cfg.GoogleClientID == "" || cfg.GoogleClientSecret == "" {
		// Auth endpoints will fail at redirect time; health endpoints still work.
		// Log loudly at boot instead of refusing to start.
		fmt.Fprintln(os.Stderr, "WARNING: GOOGLE_CLIENT_ID/GOOGLE_CLIENT_SECRET not set — OAuth endpoints disabled")
	}
	cfg.SigninRedirectURL = envOr("GOOGLE_SIGNIN_REDIRECT_URL", cfg.PublicAPIURL+"/api/v1/auth/google/callback")
	cfg.ConnectRedirectURL = envOr("GOOGLE_CONNECT_REDIRECT_URL", cfg.PublicAPIURL+"/api/v1/accounts/google/callback")
	return cfg, nil
}
