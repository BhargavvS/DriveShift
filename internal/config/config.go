package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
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

func Load() (*Config, error) {
	cfg := &Config{
		Env:                 envOr("APP_ENV", "local"),
		HTTPAddr:            envOr("HTTP_ADDR", ":8080"),
		WorkerAddr:          envOr("WORKER_HTTP_ADDR", ":8081"),
		DatabaseURL:         os.Getenv("DATABASE_URL"),
		FrontendURL:         strings.TrimRight(envOr("FRONTEND_BASE_URL", "http://localhost:3000"), "/"),
		PublicAPIURL:        strings.TrimRight(envOr("PUBLIC_API_BASE_URL", "http://localhost:8080"), "/"),
		GoogleClientID:      os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret:  os.Getenv("GOOGLE_CLIENT_SECRET"),
		SourceScopes:        parseScopes(envOr("GOOGLE_SOURCE_SCOPES", "openid,profile,email,https://www.googleapis.com/auth/drive.readonly")),
		DestinationScopes:   parseScopes(envOr("GOOGLE_DESTINATION_SCOPES", "openid,profile,email,https://www.googleapis.com/auth/drive.file")),
		SessionCookieSecure: envOr("SESSION_COOKIE_SECURE", "false") == "true",
	}
	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	keyB64 := os.Getenv("TOKEN_ENCRYPTION_KEY")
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
	if cfg.GoogleClientID == "" || cfg.GoogleClientSecret == "" {
		// Auth endpoints will fail at redirect time; health endpoints still work.
		// Log loudly at boot instead of refusing to start.
		fmt.Fprintln(os.Stderr, "WARNING: GOOGLE_CLIENT_ID/GOOGLE_CLIENT_SECRET not set — OAuth endpoints disabled")
	}
	cfg.SigninRedirectURL = envOr("GOOGLE_SIGNIN_REDIRECT_URL", cfg.PublicAPIURL+"/api/v1/auth/google/callback")
	cfg.ConnectRedirectURL = envOr("GOOGLE_CONNECT_REDIRECT_URL", cfg.PublicAPIURL+"/api/v1/accounts/google/callback")
	return cfg, nil
}
