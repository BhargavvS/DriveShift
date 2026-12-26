package accounts

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"driveshift/internal/adapters/googledrive"
)

// StorageSnapshot is the normalised FR3 storage picture for one connected
// account. Byte fields are strings (int64-safe in JS, FR3 E8); null means
// Google did not report that value. No quota value is ever persisted —
// every call fetches live from Google (FR3 §3.2).
type StorageSnapshot struct {
	QuotaBytesTotal       *string   `json:"quotaBytesTotal"`
	QuotaBytesUsed        *string   `json:"quotaBytesUsed"`
	QuotaBytesUsedInDrive *string   `json:"quotaBytesUsedInDrive"`
	QuotaBytesUsedTrash   *string   `json:"quotaBytesUsedTrash"`
	QuotaBytesFree        *string   `json:"quotaBytesFree"`
	Unlimited             bool      `json:"unlimited"`
	OverQuota             bool      `json:"overQuota"`
	StorageAvailable      bool      `json:"storageAvailable"`
	RetrievedAt           time.Time `json:"retrievedAt"`
}

func parseBytes(s string) *int64 {
	if s == "" {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &v
}

func strPtr(v *int64) *string {
	if v == nil {
		return nil
	}
	s := strconv.FormatInt(*v, 10)
	return &s
}

// normalizeStorage applies FR3 §3.2: quotaLimit "-1"/absent/unparsable means
// unlimited-unknown (null total/free, never negative bytes, E1); free is
// clamped at 0 with overQuota flagged when usage exceeds the limit (E2).
func normalizeStorage(q googledrive.StorageQuota, at time.Time) StorageSnapshot {
	snap := StorageSnapshot{StorageAvailable: true, RetrievedAt: at}
	used := parseBytes(q.Usage)
	snap.QuotaBytesUsed = strPtr(used)
	snap.QuotaBytesUsedInDrive = strPtr(parseBytes(q.UsageInDrive))
	snap.QuotaBytesUsedTrash = strPtr(parseBytes(q.UsageTrash))

	total := parseBytes(q.Limit)
	if q.Limit == "-1" || total == nil {
		snap.Unlimited = true
		return snap
	}
	snap.QuotaBytesTotal = strPtr(total)
	if used != nil {
		free := *total - *used
		if free < 0 {
			free = 0
			snap.OverQuota = true
		}
		snap.QuotaBytesFree = strPtr(&free)
	}
	return snap
}

// Storage returns the live FR3 storage snapshot for an account owned by
// userID. ErrNotFound if the account is not the caller's; ErrReauthRequired
// if the account is disconnected or its credentials are dead (E4). A 403
// from Google (scope denied, e.g. drive.file destination accounts, E6)
// degrades to a snapshot with StorageAvailable=false instead of an error.
func (s *Service) Storage(ctx context.Context, userID, accountID string) (*StorageSnapshot, error) {
	tok, err := s.EnsureAccessToken(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	q, err := s.Google.GetStorageQuota(ctx, tok)
	if err != nil {
		var he *googledrive.HTTPError
		if errors.As(err, &he) {
			switch he.Status {
			case http.StatusForbidden:
				snap := StorageSnapshot{StorageAvailable: false, RetrievedAt: time.Now().UTC()}
				return &snap, nil
			case http.StatusUnauthorized:
				_ = s.markReauth(ctx, accountID)
				return nil, ErrReauthRequired
			}
		}
		return nil, err
	}
	snap := normalizeStorage(*q, time.Now().UTC())
	return &snap, nil
}
