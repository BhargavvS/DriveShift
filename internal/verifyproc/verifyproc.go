// Package verifyproc implements the FR13 FILE_VERIFY phase: claim COPIED
// items whose verification is still PENDING, re-read the destination object
// (one targeted files.get), and record the verdict. Transient failures
// (incl. eventual-consistency 404s right after copy) retry within the
// shared item attempt budget; exhaustion records FAILED — the copy outcome
// stays COPIED, separately tracked.
package verifyproc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
	// Metrics receives the FR17 §3.3 item-outcome counters for verification
	// (nil-safe no-op when unwired).
	Metrics *metrics.Registry
}

func (p *Processor) limiter() *limiter.Limiter {
	if p.Limiter != nil {
		return p.Limiter
	}
	return limiter.New(4)
}

// Step does one unit of FILE_VERIFY work (one verification, or one
// coordinator pass) scoped to migrationID when non-empty.
func (p *Processor) Step(ctx context.Context, migrationID string) (bool, error) {
	done, err := p.verifyOne(ctx, migrationID)
	if err != nil || done {
		return done, err
	}
	return p.coordinate(ctx, migrationID)
}

type claimedItem struct {
	ID               string
	MigrationID      string
	UserID           string
	DestAccountID    string
	DestRootID       string
	SourceEntryID    string
	Name             string
	MimeType         *string
	SourceSize       *int64
	SourceMD5        *string
	ExpectedParentID *string
	DestinationID    string
	LeaseVersion     int64
	AttemptCount     int
	MaxAttempts      int
}

func (it *claimedItem) expect() Expect {
	return Expect{
		DestinationID:    it.DestinationID,
		Name:             it.Name,
		MimeType:         it.MimeType,
		ExpectedParentID: strVal(it.ExpectedParentID),
		DestRootID:       it.DestRootID,
		MigrationID:      it.MigrationID,
		SourceEntryID:    it.SourceEntryID,
		SourceSize:       it.SourceSize,
		SourceMD5:        it.SourceMD5,
	}
}

const claimSQL = `
WITH claimed AS (
	SELECT mi.id, mi.migration_id FROM migration_items mi
	JOIN migrations m ON m.id = mi.migration_id
	WHERE m.current_phase='FILE_VERIFY' AND m.status='IN_PROGRESS'
	  AND m.paused_at IS NULL AND m.cancel_requested_at IS NULL
	  AND ($1 = '' OR mi.migration_id::text = $1)
	  AND mi.entry_type='FILE' AND mi.copy_status='COPIED'
	  AND mi.verification_status='PENDING'
	  AND mi.destination_entry_id IS NOT NULL
	  AND (mi.next_retry_at IS NULL OR mi.next_retry_at <= now())
	  AND (mi.locked_until IS NULL OR mi.locked_until < now())
	ORDER BY mi.depth, mi.created_at LIMIT 1
	FOR UPDATE OF mi SKIP LOCKED
)
UPDATE migration_items mi
SET locked_by=$2, locked_until=now() + interval '30 seconds',
    lease_version=lease_version+1, updated_at=now()
FROM claimed JOIN migrations m ON m.id = claimed.migration_id
WHERE mi.id = claimed.id
RETURNING mi.id::text, mi.migration_id::text, m.user_id::text, m.destination_account_id::text,
	m.destination_folder_id, mi.source_entry_id, mi.name, mi.mime_type,
	mi.source_size_bytes, mi.source_md5_checksum, mi.expected_destination_parent_id,
	mi.destination_entry_id, mi.lease_version, mi.attempt_count, mi.max_attempts`

func (p *Processor) claimItem(ctx context.Context, migrationID string) (*claimedItem, error) {
	var it claimedItem
	err := p.Pool.QueryRow(ctx, claimSQL, migrationID, p.WorkerID).Scan(
		&it.ID, &it.MigrationID, &it.UserID, &it.DestAccountID, &it.DestRootID,
		&it.SourceEntryID, &it.Name, &it.MimeType, &it.SourceSize, &it.SourceMD5,
		&it.ExpectedParentID, &it.DestinationID, &it.LeaseVersion,
		&it.AttemptCount, &it.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

const casWhere = `id=$1 AND lease_version=$2 AND locked_by=$3`

// outcomeTx applies a verification outcome + counter movement atomically.
func (p *Processor) pass(ctx context.Context, it *claimedItem, method, actualParent string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE migration_items SET copy_status='COMPLETED',
			verification_status='VERIFIED', verification_method=$4, verified_at=now(),
			actual_destination_parent_id=$5,
			last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, it.ID, it.LeaseVersion, p.WorkerID, method, actualParent)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET verified_files = verified_files + 1, updated_at=now()
		WHERE id=$1`, it.MigrationID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// retryOrFail applies the shared attempt budget to a failed check/fetch:
// RETRY_WAIT-equivalent (PENDING + backoff) until the budget is spent, then
// terminal FAILED. copy_status stays COPIED throughout (§3.4).
func (p *Processor) retryOrFail(ctx context.Context, it *claimedItem, code, msg string, actualParent *string, delaySecs float64) error {
	exhausted := it.AttemptCount+1 >= it.MaxAttempts
	var tag pgconn.CommandTag
	var err error
	if exhausted {
		tag, err = p.Pool.Exec(ctx, `
			UPDATE migration_items SET verification_status='FAILED',
				attempt_count=attempt_count+1,
				actual_destination_parent_id=COALESCE($6, actual_destination_parent_id),
				last_error_code=$4, last_error_message=$5, last_error_retryable=false,
				locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE `+casWhere, it.ID, it.LeaseVersion, p.WorkerID, code, msg, actualParent)
	} else {
		tag, err = p.Pool.Exec(ctx, `
			UPDATE migration_items SET
				attempt_count=attempt_count+1,
				next_retry_at = now() + make_interval(secs => $7),
				actual_destination_parent_id=COALESCE($6, actual_destination_parent_id),
				last_error_code=$4, last_error_message=$5, last_error_retryable=true,
				locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE `+casWhere, it.ID, it.LeaseVersion, p.WorkerID, code, msg, actualParent, delaySecs)
	}
	// FR17 §3.3 item-outcome counters (only when this worker still owned
	// the lease — a lost CAS is not an attempt).
	if err == nil && tag.RowsAffected() == 1 {
		p.Metrics.ItemOutcome("verify", "attempts", code, 1)
		if exhausted {
			p.Metrics.ItemOutcome("verify", "permanent_failures", code, 1)
		} else {
			p.Metrics.ItemOutcome("verify", "retries", code, 1)
		}
	}
	return err
}

// retryNoBump parks verification without consuming an attempt (FR14
// AUTH_EXPIRED: refresh happens in the credential service; a dead refresh
// parks units until reconnect rather than burning the budget).
func (p *Processor) retryNoBump(ctx context.Context, it *claimedItem, code, msg string, delaySecs float64) error {
	_, err := p.Pool.Exec(ctx, `
		UPDATE migration_items SET
			next_retry_at = now() + make_interval(secs => $6),
			last_error_code=$4, last_error_message=$5, last_error_retryable=true,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, it.ID, it.LeaseVersion, p.WorkerID, code, msg, delaySecs)
	return err
}

func (p *Processor) delayFor(it *claimedItem, err error) float64 {
	return classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(err)).Seconds()
}

func httpStatus(err error) int {
	var he *googledrive.HTTPError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

func (p *Processor) verifyOne(ctx context.Context, migrationID string) (bool, error) {
	it, err := p.claimItem(ctx, migrationID)
	if err != nil || it == nil {
		return false, err
	}
	tok, err := p.Tokens.EnsureAccessToken(ctx, it.UserID, it.DestAccountID)
	if err != nil {
		return true, p.retryNoBump(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Destination token unavailable; verification will retry.", p.delayFor(it, nil))
	}
	release, err := p.limiter().Acquire(ctx, it.DestAccountID)
	if err != nil {
		return true, p.retryOrFail(ctx, it, "UPSTREAM_UNAVAILABLE", "Per-account limiter wait interrupted.", nil, p.delayFor(it, nil))
	}
	defer release()

	f, gerr := p.Google.GetFileFields(ctx, tok, it.DestinationID, googledrive.VerifyFields)
	if gerr != nil {
		switch classify.Classify(gerr) {
		case classify.AuthExpired:
			return true, p.retryNoBump(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Destination token rejected; verification will retry after reconnect.", p.delayFor(it, gerr))
		case classify.NotFound:
			// Eventual-consistency grace (§3.4): just-copied objects may
			// briefly 404 — retryable within the shared budget.
			return true, p.retryOrFail(ctx, it, "NOT_FOUND", "Could not re-read the destination file for verification.", nil, p.delayFor(it, gerr))
		case classify.Permission:
			return true, p.retryOrFail(ctx, it, "PERMISSION_DENIED", "Could not re-read the destination file for verification.", nil, p.delayFor(it, gerr))
		case classify.RateLimit:
			return true, p.retryOrFail(ctx, it, "RATE_LIMITED", "Could not re-read the destination file for verification.", nil, p.delayFor(it, gerr))
		case classify.InvalidRequest:
			return true, p.retryOrFail(ctx, it, "INVALID_REQUEST", "Could not re-read the destination file for verification.", nil, p.delayFor(it, gerr))
		default:
			return true, p.retryOrFail(ctx, it, "UPSTREAM_UNAVAILABLE", "Could not re-read the destination file for verification.", nil, p.delayFor(it, gerr))
		}
	}
	actualParent := NormalizeParent(f.Parents, it.DestRootID)
	method, reason := CheckCopy(f, it.expect())
	if reason != "" {
		return true, p.retryOrFail(ctx, it, reason, "Destination file failed verification: "+reason+".", &actualParent, p.delayFor(it, nil))
	}
	return true, p.pass(ctx, it, method, actualParent)
}

// --- coordinator (FR13 §3.5) ----------------------------------------------------

func (p *Processor) coordinate(ctx context.Context, migrationID string) (bool, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE current_phase='FILE_VERIFY' AND status='IN_PROGRESS'
		  AND paused_at IS NULL AND cancel_requested_at IS NULL
		  AND ($1 = '' OR id::text = $1)
		ORDER BY updated_at LIMIT 5`, migrationID)
	if err != nil {
		return false, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, id := range ids {
		done, err := p.coordinateOne(ctx, id)
		if err != nil {
			return false, err
		}
		if done {
			return true, nil
		}
	}
	return false, nil
}

func (p *Processor) coordinateOne(ctx context.Context, migID string) (bool, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var phase, status string
	var pausedAt, cancelAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT current_phase, status, paused_at, cancel_requested_at
		FROM migrations WHERE id=$1 FOR UPDATE`, migID).Scan(&phase, &status, &pausedAt, &cancelAt)
	if err != nil {
		return false, err
	}
	if pausedAt != nil || cancelAt != nil || status != "IN_PROGRESS" || phase != "FILE_VERIFY" {
		return false, nil
	}
	// Active = copied files still awaiting a verification verdict. Copy-
	// terminal items (FAILED_PERMANENT/BLOCKED) and already-verified or
	// verification-failed items satisfy completion (§3.5).
	var active int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM migration_items
		WHERE migration_id=$1 AND entry_type='FILE' AND copy_status='COPIED'
		  AND verification_status='PENDING'`, migID).Scan(&active); err != nil {
		return false, err
	}
	if active > 0 {
		return false, nil
	}
	// FR17 §3.1 milestone: one summary row for the verification verdicts
	// (per-item rows exist only for failures) before the FINALIZE handoff.
	var total, verified, failed int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE verification_status='VERIFIED'),
		       count(*) FILTER (WHERE verification_status='FAILED')
		FROM migration_items WHERE migration_id=$1 AND entry_type='FILE'`, migID).
		Scan(&total, &verified, &failed); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET current_phase='FINALIZE', updated_at=now() WHERE id=$1`, migID); err != nil {
		return false, err
	}
	if err := audit.WriteTx(ctx, tx, audit.Entry{
		MigrationID: &migID, Actor: audit.SystemActor("verifyproc"),
		Action: "verify.phase_completed",
		Details: map[string]any{
			"files": total, "verified": verified, "failed": failed,
			"nextPhase": "FINALIZE",
		},
	}); err != nil {
		return false, err
	}
	payload, _ := json.Marshal(map[string]string{"migrationId": migID})
	if _, err := tx.Exec(ctx, `
		INSERT INTO migration_outbox(aggregate_type, aggregate_id, event_type, payload)
		VALUES('migration',$1,'migration.work_requested',$2::jsonb)`, migID, string(payload)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
