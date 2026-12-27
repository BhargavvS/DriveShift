package classify

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"driveshift/internal/adapters/googledrive"
)

// TC-FR14-01/02/03 (unit): the FR14 failure taxonomy, bounded backoff, and
// the uncertain-outcome decision table. Scanner-local retry rules are
// covered in internal/scanner; these are the shared contract every phase
// (folder/copy/verify/cleanup) applies.

func httpErr(status int, body string) error {
	return &googledrive.HTTPError{Status: status, Body: body}
}

func TestClassifyFullTaxonomy(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Class
	}{
		{"network", errors.New("dial tcp: connection refused"), Transient},
		{"nil-wrapped transport", fmt.Errorf("do: %w", errors.New("EOF")), Transient},
		{"500", httpErr(500, `{"error":{"message":"backend"}}`), Transient},
		{"503", httpErr(503, ""), Transient},
		{"429", httpErr(429, ""), RateLimit},
		{"401", httpErr(401, ""), AuthExpired},
		{"404", httpErr(404, ""), NotFound},
		{"400", httpErr(400, ""), InvalidRequest},
		{"403 plain", httpErr(403, `{"error":{"errors":[{"reason":"forbidden"}]}}`), Permission},
		{"403 quota reason", httpErr(403, `{"error":{"errors":[{"reason":"storageQuotaExceeded"}]}}`), Quota},
		{"403 quota body marker", httpErr(403, `quotaExceeded: true`), Quota},
		{"403 rate reason", httpErr(403, `{"error":{"errors":[{"reason":"userRateLimitExceeded"}]}}`), RateLimit},
		{"403 rate body marker", httpErr(403, `rateLimitExceeded`), RateLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.err); got != tc.want {
				t.Fatalf("Classify = %v want %v", got, tc.want)
			}
		})
	}
	// The 403 split is load-bearing (FR14 E4): quota must never be mistaken
	// for a permission failure or vice versa.
	if Classify(httpErr(403, `storageQuotaExceeded`)) == Permission {
		t.Fatal("quota classified as permission")
	}
	if Classify(httpErr(403, `insufficientPermissions`)) == Quota {
		t.Fatal("permission classified as quota")
	}
}

func TestClassStringAndRetryable(t *testing.T) {
	// Retryable = transient/rate-limit/auth-expiry only; everything else is
	// permanent or action-required for that unit.
	for _, c := range []Class{Transient, RateLimit, AuthExpired} {
		if !c.Retryable() {
			t.Fatalf("%v must be retryable", c)
		}
	}
	for _, c := range []Class{Permission, Quota, NotFound, InvalidRequest} {
		if c.Retryable() {
			t.Fatalf("%v must not auto-retry", c)
		}
	}
	// AUTH_EXPIRED is retryable but must not consume an attempt (FR14 §3.1).
	if !AuthExpired.Retryable() {
		t.Fatal("AuthExpired retryable contract changed")
	}
	want := map[Class]string{
		Transient: "TRANSIENT", RateLimit: "RATE_LIMIT", AuthExpired: "AUTH_EXPIRED",
		Permission: "PERMISSION_DENIED", Quota: "QUOTA_EXCEEDED",
		NotFound: "NOT_FOUND", InvalidRequest: "INVALID_REQUEST",
	}
	for c, s := range want {
		if c.String() != s {
			t.Fatalf("%v.String() = %q want %q", c, c.String(), s)
		}
	}
	if Class(99).String() != "UNKNOWN" {
		t.Fatalf("unknown class = %q", Class(99).String())
	}
}

func TestBackoffBoundedWithJitterAndHint(t *testing.T) {
	// Attempt 1 → ~1s, doubling, capped at 120s, jitter ≤ +25%.
	for attempt := 1; attempt <= 12; attempt++ {
		for i := 0; i < 50; i++ {
			d := Backoff(attempt, 0)
			base := time.Duration(1<<min(attempt-1, 7)) * time.Second
			if base > 120*time.Second {
				base = 120 * time.Second
			}
			if d < base || d > base+base/4+time.Millisecond {
				t.Fatalf("attempt %d: backoff %v outside [%v, %v]", attempt, d, base, base+base/4)
			}
		}
	}
	// A provider Retry-After hint raises the delay...
	if got := Backoff(1, 30*time.Second); got < 30*time.Second {
		t.Fatalf("hint ignored: %v", got)
	}
	// ...but never beyond the 10-minute ceiling (FR14 E5).
	if got := Backoff(1, time.Hour); got > 10*time.Minute {
		t.Fatalf("hint escaped the ceiling: %v", got)
	}
	// Attempt numbers below 1 are treated as the first failure.
	if got := Backoff(0, 0); got < time.Second || got > 1250*time.Millisecond {
		t.Fatalf("attempt 0 = %v want ~1s", got)
	}
}

func TestRetryAfterOf(t *testing.T) {
	if got := RetryAfterOf(errors.New("net")); got != 0 {
		t.Fatalf("non-google = %v want 0", got)
	}
	if got := RetryAfterOf(&googledrive.HTTPError{Status: 429, RetryAfter: 7 * time.Second}); got != 7*time.Second {
		t.Fatalf("hint = %v want 7s", got)
	}
}

func TestUncertainDecisionTable(t *testing.T) {
	// FR14 §3.3: marker search first, never blind re-create.
	cases := []struct {
		hits, attempts int
		want           UncertainAction
	}{
		{2, 5, Conflict},      // multiple matches → reconciliation conflict
		{3, 1, Conflict},      // conflicts win even on the first search
		{1, 5, Adopt},         // exactly one → adopt
		{1, 1, Adopt},         // adopt even before an attempt was burned
		{0, 1, RecheckWait},   // first search, zero hits → wait & re-search
		{0, 0, RecheckWait},   // never searched yet
		{0, 2, ProceedCreate}, // searched twice, none found → safe to create
		{0, 9, ProceedCreate}, // exhausted budget still proceeds (caller caps)
	}
	for _, tc := range cases {
		if got := UncertainDecision(tc.hits, tc.attempts); got != tc.want {
			t.Fatalf("UncertainDecision(%d,%d) = %v want %v", tc.hits, tc.attempts, got, tc.want)
		}
	}
}
