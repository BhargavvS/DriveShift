package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

// TC-CFG-*: FR17 config-from-env, FR2 scope sets, FR4 cursor/preview keys.

func validKeyB64() string {
	return base64.StdEncoding.EncodeToString(make([]byte, 32))
}

func setValidBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://u:p@127.0.0.1:5432/driveshift_test")
	t.Setenv("TOKEN_ENCRYPTION_KEY", validKeyB64())
}

func TestLoadDefaults(t *testing.T) {
	setValidBaseEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Env != "local" || cfg.HTTPAddr != ":8080" || cfg.WorkerAddr != ":8081" {
		t.Fatalf("defaults addr/env = %+v", cfg)
	}
	if cfg.FrontendURL != "http://localhost:3000" || cfg.PublicAPIURL != "http://localhost:8080" {
		t.Fatalf("defaults urls = %q %q", cfg.FrontendURL, cfg.PublicAPIURL)
	}
	if len(cfg.TokenEncryptionKey) != 32 {
		t.Fatalf("token key len = %d", len(cfg.TokenEncryptionKey))
	}
	// Default preview caps: 25 MiB / 100 MiB (FR4 §3.6).
	if cfg.PreviewMaxBytes != 25<<20 || cfg.PreviewPDFMaxBytes != 100<<20 {
		t.Fatalf("preview defaults = %d/%d", cfg.PreviewMaxBytes, cfg.PreviewPDFMaxBytes)
	}
	// Default scope sets: full drive for both intents (about.get storageQuota
	// and rootFolderId are rejected/omitted for readonly/file-only tokens).
	if !contains(cfg.SourceScopes, "https://www.googleapis.com/auth/drive") {
		t.Fatalf("source scopes = %v", cfg.SourceScopes)
	}
	if !contains(cfg.DestinationScopes, "https://www.googleapis.com/auth/drive") {
		t.Fatalf("destination scopes = %v", cfg.DestinationScopes)
	}
	// Redirect defaults derive from PublicAPIURL (FR1/FR2 callbacks).
	if !strings.HasSuffix(cfg.SigninRedirectURL, "/api/v1/auth/google/callback") {
		t.Fatalf("signin redirect = %q", cfg.SigninRedirectURL)
	}
	if !strings.HasSuffix(cfg.ConnectRedirectURL, "/api/v1/accounts/google/callback") {
		t.Fatalf("connect redirect = %q", cfg.ConnectRedirectURL)
	}
	if cfg.SessionCookieSecure {
		t.Fatal("SessionCookieSecure default must be false in local env")
	}
	// Derived cursor key differs from token key (domain separation, FR4 §3.3).
	if string(cfg.CursorEncryptionKey) == string(cfg.TokenEncryptionKey) {
		t.Fatal("derived cursor key must differ from token key")
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("TOKEN_ENCRYPTION_KEY", validKeyB64())
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected DATABASE_URL error, got %v", err)
	}
}

func TestLoadRequiresValidTokenKey(t *testing.T) {
	cases := map[string]string{
		"missing":     "",
		"not base64":  "!!!not-base64!!!",
		"too short":   base64.StdEncoding.EncodeToString(make([]byte, 16)),
		"too long":    base64.StdEncoding.EncodeToString(make([]byte, 64)),
		"empty bytes": base64.StdEncoding.EncodeToString(nil),
	}
	for name, key := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://u:p@h/db")
			t.Setenv("TOKEN_ENCRYPTION_KEY", key)
			if _, err := Load(); err == nil {
				t.Fatal("expected token key error")
			}
		})
	}
}

func TestLoadCursorKeyExplicitAndInvalid(t *testing.T) {
	setValidBaseEnv(t)
	explicit := base64.StdEncoding.EncodeToString(bytes32(9))
	t.Setenv("CURSOR_ENCRYPTION_KEY", explicit)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(cfg.CursorEncryptionKey) != string(bytes32(9)) {
		t.Fatal("explicit cursor key not used verbatim")
	}
	// Rotating the cursor key invalidates outstanding cursors (FR4 §3.3):
	// a different explicit key must differ.
	t.Setenv("CURSOR_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(bytes32(4)))
	cfg2, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(cfg.CursorEncryptionKey) == string(cfg2.CursorEncryptionKey) {
		t.Fatal("different cursor keys must differ")
	}
	// Invalid explicit cursor key is a hard error.
	t.Setenv("CURSOR_ENCRYPTION_KEY", "not-base64!!")
	if _, err := Load(); err == nil {
		t.Fatal("expected cursor key error")
	}
	t.Setenv("CURSOR_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 16)))
	if _, err := Load(); err == nil {
		t.Fatal("expected cursor key length error")
	}
}

func bytes32(b byte) []byte {
	out := make([]byte, 32)
	for i := range out {
		out[i] = b
	}
	return out
}

func TestLoadCursorKeyDerivationDeterministic(t *testing.T) {
	setValidBaseEnv(t)
	a, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(a.CursorEncryptionKey) != string(b.CursorEncryptionKey) {
		t.Fatal("derived cursor key must be deterministic for same token key")
	}
	// Different token key -> different derived cursor key.
	t.Setenv("TOKEN_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(bytes32(3)))
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(a.CursorEncryptionKey) == string(c.CursorEncryptionKey) {
		t.Fatal("derived cursor key must change with token key")
	}
}

func TestLoadPreviewCapsValidation(t *testing.T) {
	setValidBaseEnv(t)
	t.Setenv("PREVIEW_MAX_BYTES", "1024")
	t.Setenv("PREVIEW_PDF_MAX_BYTES", "2048")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PreviewMaxBytes != 1024 || cfg.PreviewPDFMaxBytes != 2048 {
		t.Fatalf("caps = %d/%d", cfg.PreviewMaxBytes, cfg.PreviewPDFMaxBytes)
	}
	for _, bad := range []string{"0", "-1", "abc", "1.5"} {
		t.Setenv("PREVIEW_MAX_BYTES", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("PREVIEW_MAX_BYTES=%q must error", bad)
		}
		t.Setenv("PREVIEW_MAX_BYTES", "1024")
		t.Setenv("PREVIEW_PDF_MAX_BYTES", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("PREVIEW_PDF_MAX_BYTES=%q must error", bad)
		}
		t.Setenv("PREVIEW_PDF_MAX_BYTES", "2048")
	}
}

func TestLoadScopesParsingAndURLTrimming(t *testing.T) {
	setValidBaseEnv(t)
	t.Setenv("GOOGLE_SOURCE_SCOPES", " openid , email,, https://x/y ")
	t.Setenv("GOOGLE_DESTINATION_SCOPES", "openid,https://www.googleapis.com/auth/drive")
	t.Setenv("FRONTEND_BASE_URL", "http://front.test///")
	t.Setenv("PUBLIC_API_BASE_URL", "https://api.test/")
	t.Setenv("SESSION_COOKIE_SECURE", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SourceScopes) != 3 || cfg.SourceScopes[2] != "https://x/y" {
		t.Fatalf("scopes parsed = %v", cfg.SourceScopes)
	}
	// Spike fallback: full drive scope settable by config alone (FR2 §3.2 gate).
	if !contains(cfg.DestinationScopes, "https://www.googleapis.com/auth/drive") {
		t.Fatalf("dest scopes = %v", cfg.DestinationScopes)
	}
	if cfg.FrontendURL != "http://front.test" || cfg.PublicAPIURL != "https://api.test" {
		t.Fatalf("trailing slashes not trimmed: %q %q", cfg.FrontendURL, cfg.PublicAPIURL)
	}
	if cfg.SigninRedirectURL != "https://api.test/api/v1/auth/google/callback" {
		t.Fatalf("redirect = %q", cfg.SigninRedirectURL)
	}
	if !cfg.SessionCookieSecure {
		t.Fatal("SESSION_COOKIE_SECURE=true must parse")
	}
}

func TestLoadTrimsWhitespaceEnvAndSecureFalseVariants(t *testing.T) {
	t.Setenv("DATABASE_URL", " postgres://u:p@h/db ")
	t.Setenv("TOKEN_ENCRYPTION_KEY", " "+validKeyB64()+" ")
	t.Setenv("SESSION_COOKIE_SECURE", "TRUE") // only exact "true" enables (fail-secure in prod configs use lowercase)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionCookieSecure {
		t.Fatal(`only exact "true" must enable secure cookie`)
	}
}

func TestEnvInt64AndParseScopesUnits(t *testing.T) {
	if got, err := envInt64("PREVIEW_MAX_BYTES", 7); err != nil || got != 7 {
		t.Fatalf("unset default = %d,%v", got, err)
	}
	t.Setenv("PREVIEW_MAX_BYTES", " 42 ")
	if got, err := envInt64("PREVIEW_MAX_BYTES", 7); err != nil || got != 42 {
		t.Fatalf("trimmed parse = %d,%v", got, err)
	}
	if got := parseScopes(""); got != nil {
		t.Fatalf("empty scopes = %v", got)
	}
	if got := parseScopes(" , ,"); len(got) != 0 {
		t.Fatalf("blank scopes = %v", got)
	}
}
