// Package classify is the FR14 failure taxonomy: adapter-normalised error
// classes, bounded retry scheduling, and the uncertain-outcome decision
// table — applied everywhere (scan, folder, copy, verify, cleanup).
// Classification keys off HTTP status AND Google's error reason where
// present: the 403 rate-limit-vs-permission split is load-bearing (E4).
package classify

import (
	"encoding/json"
	"errors"
	"math/rand"
	"strings"
	"time"

	"driveshift/internal/adapters/googledrive"
)

// Class is an FR14 §3.1 failure class.
type Class int

const (
	Transient      Class = iota // 5xx / network — retryable
	RateLimit                   // 429 or 403 rate-limit reason — retryable, honor Retry-After
	AuthExpired                 // 401 — refresh once; retry WITHOUT consuming an attempt
	Permission                  // 403 insufficientPermissions etc. — permanent per item/subtree
	Quota                       // 403 storageQuotaExceeded — action-required, manual retry only
	NotFound                    // 404 — permanent for that unit
	InvalidRequest              // 400 — permanent until plan corrected (quarantine)
)

func (c Class) String() string {
	switch c {
	case Transient:
		return "TRANSIENT"
	case RateLimit:
		return "RATE_LIMIT"
	case AuthExpired:
		return "AUTH_EXPIRED"
	case Permission:
		return "PERMISSION_DENIED"
	case Quota:
		return "QUOTA_EXCEEDED"
	case NotFound:
		return "NOT_FOUND"
	case InvalidRequest:
		return "INVALID_REQUEST"
	}
	return "UNKNOWN"
}

// Retryable reports whether the class may be retried automatically.
// AUTH_EXPIRED is retryable but must not consume an attempt (caller parks
// the unit with backoff; a dead refresh parks until reconnect — FR2 marks
// the account REAUTH_REQUIRED inside the credential service).
func (c Class) Retryable() bool {
	switch c {
	case Transient, RateLimit, AuthExpired:
		return true
	}
	return false
}

// googleReason extracts the first Google error reason from an error body
// ({"error":{"errors":[{"reason":"..."}]}}), falling back to "".
func googleReason(body string) string {
	var payload struct {
		Error struct {
			Errors []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err == nil && len(payload.Error.Errors) > 0 {
		return payload.Error.Errors[0].Reason
	}
	return ""
}

// Classify maps a Google error to its FR14 class. Non-Google errors
// (network resets, DNS, timeouts) are Transient.
func Classify(err error) Class {
	var he *googledrive.HTTPError
	if !errors.As(err, &he) {
		return Transient
	}
	reason := googleReason(he.Body)
	switch he.Status {
	case 401:
		return AuthExpired
	case 404:
		return NotFound
	case 400:
		return InvalidRequest
	case 429:
		return RateLimit
	case 403:
		// Reason comes from the structured Google body when present; the
		// substring fallbacks are lowercased so a plain-text or differently
		// cased body ("storageQuotaExceeded") still classifies correctly —
		// mistaking quota for permission would silently drop the
		// action-required path (FR14 E4).
		lower := strings.ToLower(he.Body)
		switch {
		case reason == "storageQuotaExceeded" || strings.Contains(lower, "quotaexceeded"):
			return Quota
		case reason == "userRateLimitExceeded" || reason == "rateLimitExceeded" ||
			strings.Contains(lower, "ratelimitexceeded"):
			return RateLimit
		default:
			return Permission
		}
	default:
		// 5xx and anything unexpected: treat as transient server trouble.
		return Transient
	}
}

// RetryAfterOf extracts the provider Retry-After hint (0 if none).
func RetryAfterOf(err error) time.Duration {
	var he *googledrive.HTTPError
	if errors.As(err, &he) {
		return he.RetryAfter
	}
	return 0
}

// Backoff returns the §3.2 delay before the next attempt:
// min(1s × 2^(attempt−1), 120s) + jitter, raised to any Retry-After hint
// capped at 10 minutes (E5). attempt is the failed attempt number
// (1 = first failure). Workers never sleep holding a slot — the unit parks
// in RETRY_WAIT with next_retry_at and the scheduler re-wakes it when due.
func Backoff(attempt int, hint time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	secs := 1 << min(attempt-1, 7) // 1,2,4,...,128 → capped below
	d := time.Duration(secs) * time.Second
	if d > 120*time.Second {
		d = 120 * time.Second
	}
	d += time.Duration(rand.Int63n(int64(d/4) + 1)) // jitter up to +25%
	if hint > d {
		d = hint
	}
	if d > 10*time.Minute {
		d = 10 * time.Minute
	}
	return d
}

// UncertainAction is the §3.3 marker-search decision.
type UncertainAction int

const (
	Adopt UncertainAction = iota
	RecheckWait
	ProceedCreate
	Conflict
)

// UncertainDecision maps a marker-search outcome to the next action.
// attempts is the unit's stored attempt_count at claim time (≥1 once a
// remote operation was recorded): a first search with zero hits waits one
// cycle and re-searches before concluding "none" (eventual consistency).
func UncertainDecision(hits, attempts int) UncertainAction {
	switch {
	case hits > 1:
		return Conflict
	case hits == 1:
		return Adopt
	case attempts <= 1:
		return RecheckWait
	default:
		return ProceedCreate
	}
}
