// Package fileproc implements FR12: the destination-authenticated
// server-side copy phase. Each manifest FILE is copied by Google itself
// (approach 1, D-01) as the destination account under its FR8-planned
// parent, with recovery markers. COPIED is persisted before any
// verification (FR13 owns VERIFIED — copied never implies verified).
package fileproc

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/audit"
	"driveshift/internal/classify"
	"driveshift/internal/limiter"
	"driveshift/internal/metrics"
)

type TokenEnsurer interface {
	EnsureAccessToken(ctx context.Context, userID, accountID string) (string, error)
}

type Processor struct {
	Pool     *pgxpool.Pool
	Tokens   TokenEnsurer
	Google   *googledrive.Client
	WorkerID string
	Limiter  *limiter.Limiter
	// Metrics receives the FR17 §3.3 item-outcome counters for this phase
	// (nil-safe no-op when unwired).
	Metrics *metrics.Registry
}

// copyTimeout bounds one server-side copy call (FR12 §3.1: large copies are
// slow; the lease heartbeat keeps ownership meanwhile).
const copyTimeout = 10 * time.Minute

func (p *Processor) limiter() *limiter.Limiter {
	if p.Limiter != nil {
		return p.Limiter
	}
	return limiter.New(4)
}

// Step does one unit of FILE_COPY work (one copy attempt, or one
// coordinator pass) scoped to migrationID when non-empty.
func (p *Processor) Step(ctx context.Context, migrationID string) (bool, error) {
	done, err := p.copyOne(ctx, migrationID)
	if err != nil || done {
		return done, err
	}
	return p.coordinate(ctx, migrationID)
}

type claimedItem struct {
	ID                 string
	MigrationID        string
	UserID             string
	DestAccountID      string
	DestRootID         string
	SourceEntryID      string
	Name               string
	MimeType           *string
	SourceSize         *int64
	SourceMD5          *string
	ExpectedParentID   *string
	DestinationEntryID *string
	RemoteStartedAt    *time.Time
	LeaseVersion       int64
	AttemptCount       int
	MaxAttempts        int
}

const claimItemSQL = `
WITH claimed AS (
	SELECT mi.id, mi.migration_id FROM migration_items mi
	JOIN migrations m ON m.id = mi.migration_id
	WHERE m.current_phase='FILE_COPY' AND m.status='IN_PROGRESS'
	  AND m.paused_at IS NULL AND m.cancel_requested_at IS NULL
	  AND ($1 = '' OR mi.migration_id::text = $1)
	  AND mi.entry_type='FILE' AND mi.copy_status IN ('PENDING','RETRY_WAIT')
	  AND (mi.next_retry_at IS NULL OR mi.next_retry_at <= now())
	  AND (mi.locked_until IS NULL OR mi.locked_until < now())
	  AND mi.expected_destination_parent_id IS NOT NULL
	  AND (mi.expected_destination_parent_id = m.destination_folder_id OR EXISTS (
		SELECT 1 FROM migration_folder_mappings mp
		WHERE mp.migration_id = mi.migration_id
		  AND mp.destination_folder_id = mi.expected_destination_parent_id
		  AND mp.status='VERIFIED'))
	ORDER BY mi.depth, mi.created_at LIMIT 1
	FOR UPDATE OF mi SKIP LOCKED
)
UPDATE migration_items mi
SET copy_status='IN_PROGRESS', locked_by=$2, locked_until=now() + interval '30 seconds',
    lease_version=lease_version+1, updated_at=now()
FROM claimed JOIN migrations m ON m.id = claimed.migration_id
WHERE mi.id = claimed.id
RETURNING mi.id::text, mi.migration_id::text, m.user_id::text, m.destination_account_id::text,
	m.destination_folder_id, mi.source_entry_id, mi.name, mi.mime_type,
	mi.source_size_bytes, mi.source_md5_checksum,
	mi.expected_destination_parent_id, mi.destination_entry_id,
	mi.remote_operation_started_at, mi.lease_version, mi.attempt_count, mi.max_attempts`

func (p *Processor) claimItem(ctx context.Context, migrationID string) (*claimedItem, error) {
	var it claimedItem
	err := p.Pool.QueryRow(ctx, claimItemSQL, migrationID, p.WorkerID).Scan(
		&it.ID, &it.MigrationID, &it.UserID, &it.DestAccountID, &it.DestRootID,
		&it.SourceEntryID, &it.Name, &it.MimeType, &it.SourceSize, &it.SourceMD5, &it.ExpectedParentID,
		&it.DestinationEntryID, &it.RemoteStartedAt, &it.LeaseVersion,
		&it.AttemptCount, &it.MaxAttempts)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &it, nil
}

const casWhere = `id=$1 AND lease_version=$2 AND locked_by=$3`

func (p *Processor) outcomeCAS(ctx context.Context, it *claimedItem, sql string, args ...any) (bool, error) {
	full := append([]any{it.ID, it.LeaseVersion, p.WorkerID}, args...)
	tag, err := p.Pool.Exec(ctx, sql, full...)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// delayFor computes the FR14 §3.2 retry delay for a failed attempt.
func (p *Processor) delayFor(it *claimedItem, err error) float64 {
	return classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(err)).Seconds()
}

func (p *Processor) releaseRetry(ctx context.Context, it *claimedItem, code, msg string, bump bool, delaySecs float64) error {
	if delaySecs <= 0 {
		delaySecs = classify.Backoff(it.AttemptCount+1, 0).Seconds()
	}
	_, err := p.outcomeCAS(ctx, it, `
		UPDATE migration_items SET copy_status='RETRY_WAIT',
			attempt_count = attempt_count + CASE WHEN $6 THEN 1 ELSE 0 END,
			next_retry_at = now() + make_interval(secs => $7),
			last_error_code=$4, last_error_message=$5, last_error_retryable=true,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, code, msg, bump, delaySecs)
	// FR17 §3.3: only consumed attempts (bump) count — auth/limiter parks
	// never reached Google. Operation/error_code are code-side literals.
	if bump {
		p.Metrics.ItemOutcome("copy", "attempts", code, 1)
		p.Metrics.ItemOutcome("copy", "retries", code, 1)
	}
	return err
}

func (p *Processor) failPermanent(ctx context.Context, it *claimedItem, code, msg string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE migration_items SET copy_status='FAILED_PERMANENT',
			last_error_code=$4, last_error_message=$5, last_error_retryable=false,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, it.ID, it.LeaseVersion, p.WorkerID, code, msg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return nil // stale lease: another worker owns this unit (FR10 CAS)
	}
	// FR17 §3.1: per-item audit rows only for failures (summaries elsewhere).
	if err := audit.WriteTx(ctx, tx, audit.Entry{
		MigrationID: &it.MigrationID, ItemID: &it.ID,
		Actor:  audit.SystemActor("fileproc"),
		Action: "file.failed",
		Details: map[string]any{
			"sourceEntryId": it.SourceEntryID, "code": code,
		},
	}); err != nil {
		return err
	}
	p.Metrics.ItemOutcome("copy", "attempts", code, 1)
	p.Metrics.ItemOutcome("copy", "permanent_failures", code, 1)
	return tx.Commit(ctx)
}

func backoffExhausted(it *claimedItem) bool {
	return it.AttemptCount+1 >= it.MaxAttempts
}

func httpStatus(err error) int {
	var he *googledrive.HTTPError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

func isQuotaErr(err error) bool {
	var he *googledrive.HTTPError
	return errors.As(err, &he) && (strings.Contains(he.Body, "quotaExceeded") || strings.Contains(he.Body, "storageQuotaExceeded"))
}

func (p *Processor) heartbeat(ctx context.Context, it *claimedItem, done chan struct{}) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-t.C:
			_, _ = p.Pool.Exec(ctx, `
				UPDATE migration_items SET locked_until=now() + interval '30 seconds', updated_at=now()
				WHERE id=$1 AND lease_version=$2 AND locked_by=$3`, it.ID, it.LeaseVersion, p.WorkerID)
		}
	}
}

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
