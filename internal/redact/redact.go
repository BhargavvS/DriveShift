// Package redact strips secrets from strings before they reach logs, audit
// details, metrics, or stored error messages (FR17 §3.2/E1): Authorization
// headers, bearer tokens, OAuth codes/state, client secrets, session
// cookies, and signed/encrypted cursor values. Applied at the adapter
// boundary (provider error bodies) and available to any log path.
package redact

import (
	"regexp"
	"strings"
)

var patterns = []*regexp.Regexp{
	// Authorization: Bearer <token> / Basic <token>
	regexp.MustCompile(`(?i)(authorization\s*:\s*(?:bearer|basic)\s+)[^\s",;]+`),
	regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._\-+/=]{8,}`),
	// key=value / key: value secrets in URLs, forms, JSON-ish text. The
	// optional quote before the separator covers JSON objects
	// ("refresh_token":"…") — without it a provider error body carrying a
	// token would pass through redaction untouched (FR17 §3.2/E1).
	regexp.MustCompile(`(?i)\b(access_token|refresh_token|id_token|client_secret|code_verifier|password|api[_-]?key|secret)(\s*"?\s*[:=]\s*"?)[^&\s",;}\]]+`),
	regexp.MustCompile(`(?i)\b(code|state|session|driveshift_session)(\s*"?\s*[:=]\s*"?)[^&\s",;}\]]+`),
	// session cookie values and app tokens by shape
	regexp.MustCompile(`ds_sess_[A-Za-z0-9_\-]+`),
	regexp.MustCompile(`\breq_[A-Za-z0-9_\-]{8,}`),
	// Long opaque blobs (cursor ciphertext, base64 tokens) — conservative:
	// >=48 chars of base64url alphabet with no spaces.
	regexp.MustCompile(`[A-Za-z0-9_\-]{48,}`),
}

// String redacts secrets from s. It is deliberately conservative: false
// positives (redacting a long benign ID) are acceptable, false negatives
// (leaking a token into a log) are not.
func String(s string) string {
	if s == "" {
		return s
	}
	for _, re := range patterns {
		// ${1}${2} keeps the key and separator intact ("refresh_token":
		// stays readable) so redacted bodies remain parseable diagnostics;
		// patterns without capture groups simply emit the value replacement.
		s = re.ReplaceAllString(s, "${1}${2}[REDACTED]")
	}
	return s
}

// Truncate redacts then caps length (adapter error snippets).
func Truncate(s string, n int) string {
	s = String(s)
	if len(s) > n {
		s = s[:n]
	}
	return strings.TrimSpace(s)
}
