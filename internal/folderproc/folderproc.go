// Package folderproc implements FR11: the PRESERVE folder-creation phase.
// Per mapping: claim (only when the expected parent is resolvable now —
// destination root, or a parent mapping already VERIFIED whose verify step
// stamped this mapping's expected parent), uncertain-check by appProperties
// markers if a previous create may have landed, create as the destination
// account, then verify. The coordinator owns the phase barrier to FILE_COPY.
package folderproc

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
	Audit    *audit.Writer
	Metrics  *metrics.Registry
}

const leaseSeconds = 30

func (p *Processor) limiter() *limiter.Limiter {
	if p.Limiter != nil {
		return p.Limiter
	}
	return limiter.New(4)
}

// Step does one unit of folder-phase work for any migration in a folder
// phase (or scoped to migrationID when non-empty).
func (p *Processor) Step(ctx context.Context, migrationID string) (bool, error) {
	done, err := p.createOne(ctx, migrationID)
	if err != nil || done {
		return done, err
	}
	done, err = p.verifyOne(ctx, migrationID)
	if err != nil || done {
		return done, err
	}
	return p.coordinate(ctx, migrationID)
}

type claimedMapping struct {
	ID               string
	MigrationID      string
	UserID           string
	DestAccountID    string
	DestRootID       string
	SourceFolderID   string
	SourceParentID   string
	FolderName       string
	ExpectedParentID *string
	DestinationID    *string
	RemoteStartedAt  *time.Time
	LeaseVersion     int64
	AttemptCount     int
	MaxAttempts      int
}

func scanClaimed(row pgx.Row) (*claimedMapping, error) {
	var cm claimedMapping
	err := row.Scan(&cm.ID, &cm.MigrationID, &cm.UserID, &cm.DestAccountID, &cm.DestRootID,
		&cm.SourceFolderID, &cm.SourceParentID, &cm.FolderName, &cm.ExpectedParentID,
		&cm.DestinationID, &cm.RemoteStartedAt, &cm.LeaseVersion, &cm.AttemptCount, &cm.MaxAttempts)
	if err != nil {
		return nil, err
	}
	return &cm, nil
}

const claimCols = `mp.id::text, mp.migration_id::text, m.user_id::text, m.destination_account_id::text,
	m.destination_folder_id, mp.source_folder_id, mp.source_parent_folder_id, mp.folder_name,
	mp.expected_destination_parent_id, mp.destination_folder_id, mp.remote_operation_started_at,
	mp.lease_version, mp.attempt_count, mp.max_attempts`

const folderPhaseWhere = `m.current_phase IN ('FOLDER_CREATE','FOLDER_VERIFY')
	AND m.status='IN_PROGRESS' AND m.paused_at IS NULL AND m.cancel_requested_at IS NULL
	AND ($1 = '' OR mp.migration_id::text = $1)`

func (p *Processor) claimCreate(ctx context.Context, migrationID string) (*claimedMapping, error) {
	cm, err := scanClaimed(p.Pool.QueryRow(ctx, `
		WITH claimed AS (
			SELECT mp.id, mp.migration_id FROM migration_folder_mappings mp
			JOIN migrations m ON m.id = mp.migration_id
			WHERE `+folderPhaseWhere+`
			  AND mp.status IN ('PENDING','RETRY_WAIT')
			  AND (mp.next_retry_at IS NULL OR mp.next_retry_at <= now())
			  AND (mp.locked_until IS NULL OR mp.locked_until < now())
			  AND mp.expected_destination_parent_id IS NOT NULL
			ORDER BY mp.created_at LIMIT 1
			FOR UPDATE OF mp SKIP LOCKED
		)
		UPDATE migration_folder_mappings mp
		SET status='CREATING', locked_by=$2, locked_until=now() + interval '30 seconds',
		    lease_version=lease_version+1, updated_at=now()
		FROM claimed JOIN migrations m ON m.id = claimed.migration_id
		WHERE mp.id = claimed.id
		RETURNING `+claimCols, migrationID, p.WorkerID))
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return cm, nil
}

func (p *Processor) claimVerify(ctx context.Context, migrationID string) (*claimedMapping, error) {
	cm, err := scanClaimed(p.Pool.QueryRow(ctx, `
		WITH claimed AS (
			SELECT mp.id, mp.migration_id FROM migration_folder_mappings mp
			JOIN migrations m ON m.id = mp.migration_id
			WHERE `+folderPhaseWhere+`
			  AND mp.status='CREATED'
			  AND (mp.locked_until IS NULL OR mp.locked_until < now())
			ORDER BY mp.created_at LIMIT 1
			FOR UPDATE OF mp SKIP LOCKED
		)
		UPDATE migration_folder_mappings mp
		SET status='VERIFYING', locked_by=$2, locked_until=now() + interval '30 seconds',
		    lease_version=lease_version+1, updated_at=now()
		FROM claimed JOIN migrations m ON m.id = claimed.migration_id
		WHERE mp.id = claimed.id
		RETURNING `+claimCols, migrationID, p.WorkerID))
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return cm, nil
}

// outcomeCAS applies a mapping state write iff this worker still owns the
// lease (FR10 CAS discipline). ok=false means a stale owner lost the race.
func (p *Processor) outcomeCAS(ctx context.Context, cm *claimedMapping, sql string, args ...any) (bool, error) {
	full := append([]any{cm.ID, cm.LeaseVersion, p.WorkerID}, args...)
	tag, err := p.Pool.Exec(ctx, sql, full...)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

const casWhere = `id=$1 AND lease_version=$2 AND locked_by=$3`

func (p *Processor) releaseRetry(ctx context.Context, cm *claimedMapping, code, msg string, bump bool) error {
	return p.releaseRetryAfter(ctx, cm, code, msg, bump, 0)
}

// releaseRetryAfter parks the mapping in RETRY_WAIT. delaySecs <= 0 applies
// the standard bounded backoff (5s<<attempts capped 60s); >0 overrides it
// (uncertain-recheck waits use a short fixed delay).
// delayFor computes the FR14 §3.2 retry delay for a failed attempt.
func (p *Processor) delayFor(cm *claimedMapping, err error) float64 {
	return classify.Backoff(cm.AttemptCount+1, classify.RetryAfterOf(err)).Seconds()
}

func (p *Processor) releaseRetryAfter(ctx context.Context, cm *claimedMapping, code, msg string, bump bool, delaySecs float64) error {
	if delaySecs <= 0 {
		delaySecs = classify.Backoff(cm.AttemptCount+1, 0).Seconds()
	}
	_, err := p.outcomeCAS(ctx, cm, `
		UPDATE migration_folder_mappings SET status='RETRY_WAIT',
			attempt_count = attempt_count + CASE WHEN $6 THEN 1 ELSE 0 END,
			next_retry_at = now() + make_interval(secs => $7),
			last_error_code=$4, last_error_message=$5,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, code, msg, bump, delaySecs)
	// FR17 §3.3 item-outcome counters (only consumed attempts count).
	if bump {
		p.Metrics.ItemOutcome("folder", "attempts", code, 1)
		p.Metrics.ItemOutcome("folder", "retries", code, 1)
	}
	return err
}

// backoffExhausted reports whether the attempt budget is spent (FR14 owns
// the full taxonomy; mappings record FAILED_PERMANENT at exhaustion via the
// coordinator's permanent classification of the last error).
func backoffExhausted(cm *claimedMapping) bool {
	return cm.AttemptCount+1 >= cm.MaxAttempts
}

func (p *Processor) failPermanent(ctx context.Context, cm *claimedMapping, code, msg string) error {
	// FR14 §3.4: mapping + its manifest folder item both FAILED_PERMANENT.
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE migration_folder_mappings SET status='FAILED_PERMANENT',
			last_error_code=$4, last_error_message=$5,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, cm.ID, cm.LeaseVersion, p.WorkerID, code, msg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migration_items SET copy_status='FAILED_PERMANENT',
			last_error_code=$3, last_error_message=$4, last_error_retryable=false,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE migration_id=$1 AND source_entry_id=$2 AND entry_type='FOLDER'`,
		cm.MigrationID, cm.SourceFolderID, code, msg); err != nil {
		return err
	}
	p.Metrics.ItemOutcome("folder", "attempts", code, 1)
	p.Metrics.ItemOutcome("folder", "permanent_failures", code, 1)
	if p.Audit != nil {
		migID := cm.MigrationID
		_ = audit.WriteTx(ctx, tx, audit.Entry{
			MigrationID: &migID, Actor: audit.SystemActor("folderproc"), Action: "folder.failed",
			Details: map[string]any{"sourceFolderId": cm.SourceFolderID, "code": code},
		})
	}
	return tx.Commit(ctx)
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

// heartbeat extends the lease every 10s while a Google call runs (FR10
// §3.3: 30s lease, 10s beat). Stops when done closes.
func (p *Processor) heartbeat(ctx context.Context, cm *claimedMapping, done chan struct{}) {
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
				UPDATE migration_folder_mappings SET locked_until=now() + interval '30 seconds', updated_at=now()
				WHERE id=$1 AND lease_version=$2 AND locked_by=$3`, cm.ID, cm.LeaseVersion, p.WorkerID)
		}
	}
}

func (p *Processor) destToken(ctx context.Context, cm *claimedMapping) (string, error) {
	return p.Tokens.EnsureAccessToken(ctx, cm.UserID, cm.DestAccountID)
}

func expectedParentArg(cm *claimedMapping) *string {
	if cm.ExpectedParentID == nil || *cm.ExpectedParentID == cm.DestRootID {
		return nil // omit parents iff expected is the destination root (FR7)
	}
	return cm.ExpectedParentID
}
