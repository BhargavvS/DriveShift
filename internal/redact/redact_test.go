package redact

import (
	"strings"
	"testing"
)

// TC-FR17-05 (unit): provider/HTTP error bodies must never carry secrets
// into logs, audit details, or stored error messages.
func TestStringRedactsJSONSecrets(t *testing.T) {
	cases := map[string]string{
		`{"error":"invalid_grant","refresh_token":"` + strings.Repeat("s", 40) + `"}`: "[REDACTED]",
		`access_token=` + strings.Repeat("a", 40):                                     "[REDACTED]",
		`Authorization: Bearer ` + strings.Repeat("t", 40):                            "[REDACTED]",
		`{"client_secret":"` + strings.Repeat("z", 30) + `"}`:                         "[REDACTED]",
	}
	for in, marker := range cases {
		out := String(in)
		if !strings.Contains(out, marker) {
			t.Fatalf("String(%q) = %q, want %q", in, out, marker)
		}
		if strings.Contains(out, strings.Repeat("s", 40)) ||
			strings.Contains(out, strings.Repeat("a", 40)) ||
			strings.Contains(out, strings.Repeat("t", 40)) ||
			strings.Contains(out, strings.Repeat("z", 30)) {
			t.Fatalf("secret leaked: %q", out)
		}
	}
	// Non-secrets pass through untouched (no false-positive on plain prose).
	if got := String("quota exceeded, try again later"); got != "quota exceeded, try again later" {
		t.Fatalf("prose redacted = %q", got)
	}
}

func TestTruncateRedactsThenCaps(t *testing.T) {
	body := `{"error":"x","refresh_token":"` + strings.Repeat("s", 500) + `"}`
	out := Truncate(body, 300)
	if len(out) > 300 {
		t.Fatalf("len = %d", len(out))
	}
	if strings.Contains(out, strings.Repeat("s", 100)) {
		t.Fatalf("secret leaked: %q", out)
	}
	if Truncate("  padded  ", 10) != "padded" {
		t.Fatal("TrimSpace not applied")
	}
}
