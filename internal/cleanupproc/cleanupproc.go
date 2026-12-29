// Package cleanupproc implements FR15 execution: after a recorded
// TRASH_SOURCE approval, trash (never permanently delete) the approved
// eligible set bottom-up as the source account. Eligibility is
// re-validated live per item immediately before trashing; unverified
// items are never eligible, and a folder is trashed only when a live
// Drive check shows it has no remaining non-trashed children — so empty
// structural shells/selected folders are removed too, while folders
// still holding unselected content are kept whole.
package cleanupproc

import (
	"context"
	"encoding/json"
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
	// Metrics receives the FR17 §3.3 item-outcome counters for cleanup
	// (nil-safe no-op when unwired).
	Metrics *metrics.Registry
}

const driveFullScope = "https://www.googleapis.com/auth/drive"
const cleanupFields = "id,name,mimeType,trashed,ownedByMe,capabilities(canTrash,canDelete)"

func (p *Processor) limiter() *limiter.Limiter {
	if p.Limiter != nil {
		return p.Limiter
	}
	return limiter.New(4)
}

func (p *Processor) Step(ctx context.Context, migrationID string) (bool, error) {
	done, err := p.processOne(ctx, migrationID)
	if err != nil || done {
		return done, err
	}
	return p.coordinate(ctx, migrationID)
}

type claimedItem struct {
	ID              string
	MigrationID     string
	UserID          string
	SourceAccountID string
	SourceEntryID   string
	EntryType       string
	Depth           int
	LeaseVersion    int64
	AttemptCount    int
	MaxAttempts     int
}

// sourceCanTrash checks the §3.4 scope gate: trashing files the app did not
// create needs the full drive scope on the source grant.
func (p *Processor) sourceCanTrash(ctx context.Context, migrationID string) (bool, string, string, error) {
	var userID, sourceAccountID string
	var scopes []string
	err := p.Pool.QueryRow(ctx, `
		SELECT m.user_id::text, m.source_account_id::text, a.granted_scopes
		FROM migrations m JOIN connected_accounts a ON a.id = m.source_account_id
		WHERE m.id=$1`, migrationID).Scan(&userID, &sourceAccountID, &scopes)
	if err != nil {
		return false, "", "", err
	}
	for _, s := range scopes {
		if s == driveFullScope {
			return true, userID, sourceAccountID, nil
		}
	}
	return false, userID, sourceAccountID, nil
}

func (p *Processor) parkScope(ctx context.Context, migrationID string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status, phase string
	err = tx.QueryRow(ctx, `SELECT status, current_phase FROM migrations WHERE id=$1 FOR UPDATE`, migrationID).Scan(&status, &phase)
	if err != nil {
		return err
	}
	if status != "CLEANING_UP" || phase != "SOURCE_CLEANUP" {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET status='ACTION_REQUIRED',
			last_error_code='CLEANUP_SCOPE_REQUIRED',
			last_error_message='Reconnect the source account with write access (full Drive scope) to enable source cleanup.',
			updated_at=now()
		WHERE id=$1`, migrationID); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]string{"migrationId": migrationID})
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs(user_id, migration_id, actor, action, details)
		SELECT user_id, $1, 'system:cleanup', 'cleanup.parked_scope', $2::jsonb FROM migrations WHERE id=$1`,
		migrationID, string(payload)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Processor) processOne(ctx context.Context, migrationID string) (bool, error) {
	// Find a candidate migration in SOURCE_CLEANUP (scoped when filtered).
	var migID string
	err := p.Pool.QueryRow(ctx, `
		SELECT id::text FROM migrations
		WHERE current_phase='SOURCE_CLEANUP' AND status='CLEANING_UP'
		  AND paused_at IS NULL AND cancel_requested_at IS NULL
		  AND ($1 = '' OR id::text = $1)
		ORDER BY updated_at LIMIT 1`, migrationID).Scan(&migID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	canTrash, userID, sourceAccountID, err := p.sourceCanTrash(ctx, migID)
	if err != nil {
		return false, err
	}
	if !canTrash {
		return true, p.parkScope(ctx, migID)
	}
	it, err := p.claimItem(ctx, migID)
	if err != nil || it == nil {
		return false, err
	}
	return true, p.executeItem(ctx, it, userID, sourceAccountID)
}

const casWhere = `id=$1 AND lease_version=$2 AND locked_by=$3`

func (p *Processor) claimItem(ctx context.Context, migrationID string) (*claimedItem, error) {
	var it claimedItem
	err := p.Pool.QueryRow(ctx, `
		WITH claimed AS (
			SELECT mi.id, mi.migration_id FROM migration_items mi
			JOIN migrations m ON m.id = mi.migration_id
			JOIN migration_approvals a ON a.migration_id = mi.migration_id AND a.action='TRASH_SOURCE'
			WHERE mi.migration_id = $1
			  AND m.current_phase='SOURCE_CLEANUP' AND m.status='CLEANING_UP'
			  AND m.paused_at IS NULL AND m.cancel_requested_at IS NULL
			  AND mi.id::text = ANY (SELECT jsonb_array_elements_text(a.scope->'eligibleItemIds'))
			  AND ((mi.verification_status='VERIFIED' AND mi.destination_entry_id IS NOT NULL)
			       OR (mi.selection_type='STRUCTURAL' AND mi.entry_type='FOLDER'))
			  AND mi.cleanup_status IN ('NOT_STARTED','PENDING')
			  AND (mi.next_retry_at IS NULL OR mi.next_retry_at <= now())
			  AND (mi.locked_until IS NULL OR mi.locked_until < now())
			ORDER BY mi.depth DESC, mi.created_at
			LIMIT 1
			FOR UPDATE OF mi SKIP LOCKED
		)
		UPDATE migration_items mi
		SET cleanup_status='PENDING', locked_by=$2, locked_until=now() + interval '30 seconds',
		    lease_version=lease_version+1, updated_at=now()
		FROM claimed JOIN migrations m ON m.id = claimed.migration_id
		WHERE mi.id = claimed.id
		RETURNING mi.id::text, mi.migration_id::text, m.user_id::text, m.source_account_id::text,
			mi.source_entry_id, mi.entry_type, mi.depth, mi.lease_version, mi.attempt_count, mi.max_attempts`, migrationID, p.WorkerID).Scan(
		&it.ID, &it.MigrationID, &it.UserID, &it.SourceAccountID, &it.SourceEntryID,
		&it.EntryType, &it.Depth, &it.LeaseVersion, &it.AttemptCount, &it.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (p *Processor) outcome(ctx context.Context, it *claimedItem, sql string, args ...any) (bool, error) {
	full := append([]any{it.ID, it.LeaseVersion, p.WorkerID}, args...)
	tag, err := p.Pool.Exec(ctx, sql, full...)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// outcomeAudit applies one cleanup outcome and its FR17 §3.1 per-item audit
// row in the same transaction (the row exists iff the outcome committed).
// applied=false means a stale-lease loser wrote nothing (FR10 CAS).
func (p *Processor) outcomeAudit(ctx context.Context, it *claimedItem, action string, details map[string]any, sql string, args ...any) (bool, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	full := append([]any{it.ID, it.LeaseVersion, p.WorkerID}, args...)
	tag, err := tx.Exec(ctx, sql, full...)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	if err := audit.WriteTx(ctx, tx, audit.Entry{
		UserID: &it.UserID, MigrationID: &it.MigrationID, ItemID: &it.ID,
		Actor: audit.SystemActor("cleanupproc"), Action: action, Details: details,
	}); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (p *Processor) skip(ctx context.Context, it *claimedItem, reason string) error {
	_, err := p.outcomeAudit(ctx, it, "cleanup.item_skipped", map[string]any{"reason": reason}, `
		UPDATE migration_items SET cleanup_status='SKIPPED', cleanup_skip_reason=$4,
			last_error_code=NULL, last_error_message=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, reason)
	return err
}

func (p *Processor) complete(ctx context.Context, it *claimedItem) error {
	_, err := p.outcomeAudit(ctx, it, "cleanup.item_completed", map[string]any{"entryType": it.EntryType}, `
		UPDATE migration_items SET cleanup_status='COMPLETED', cleanup_skip_reason=NULL,
			last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere)
	return err
}

func (p *Processor) fail(ctx context.Context, it *claimedItem, code, msg string) error {
	applied, err := p.outcomeAudit(ctx, it, "cleanup.item_failed", map[string]any{"code": code}, `
		UPDATE migration_items SET cleanup_status='FAILED',
			last_error_code=$4, last_error_message=$5, last_error_retryable=false,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, code, msg)
	if applied {
		p.Metrics.ItemOutcome("cleanup", "attempts", code, 1)
		p.Metrics.ItemOutcome("cleanup", "permanent_failures", code, 1)
	}
	return err
}

func (p *Processor) retry(ctx context.Context, it *claimedItem, code, msg string, bump bool, delaySecs float64) error {
	if delaySecs <= 0 {
		delaySecs = classify.Backoff(it.AttemptCount+1, 0).Seconds()
	}
	applied, err := p.outcome(ctx, it, `
		UPDATE migration_items SET cleanup_status='PENDING',
			attempt_count = attempt_count + CASE WHEN $6 THEN 1 ELSE 0 END,
			next_retry_at = now() + make_interval(secs => $7),
			last_error_code=$4, last_error_message=$5, last_error_retryable=true,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, code, msg, bump, delaySecs)
	if applied && bump {
		p.Metrics.ItemOutcome("cleanup", "attempts", code, 1)
		p.Metrics.ItemOutcome("cleanup", "retries", code, 1)
	}
	return err
}

func (p *Processor) folderBlockers(ctx context.Context, it *claimedItem) (int, error) {
	var n int
	err := p.Pool.QueryRow(ctx, `
		WITH RECURSIVE sub(id) AS (
			SELECT id FROM migration_items WHERE migration_id=$1 AND parent_item_id=$2
			UNION ALL
			SELECT mi.id FROM migration_items mi JOIN sub ON mi.parent_item_id = sub.id
		)
		SELECT count(*) FROM migration_items mi JOIN sub ON mi.id = sub.id
		WHERE mi.migration_id=$1
		  AND mi.cleanup_status <> 'COMPLETED'
		  AND NOT (mi.cleanup_status='SKIPPED' AND mi.cleanup_skip_reason='ALREADY_GONE')`,
		it.MigrationID, it.ID).Scan(&n)
	return n, err
}

func (p *Processor) executeItem(ctx context.Context, it *claimedItem, userID, sourceAccountID string) error {
	if it.EntryType == "FOLDER" {
		blockers, err := p.folderBlockers(ctx, it)
		if err != nil {
			return err
		}
		if blockers > 0 {
			return p.skip(ctx, it, "FOLDER_NOT_EMPTY_AFTER_CLEANUP")
		}
	}
	tok, err := p.Tokens.EnsureAccessToken(ctx, userID, sourceAccountID)
	if err != nil {
		return p.retry(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Source token unavailable; cleanup will retry after reconnect.", false, 0)
	}
	release, err := p.limiter().Acquire(ctx, sourceAccountID)
	if err != nil {
		return p.retry(ctx, it, "UPSTREAM_UNAVAILABLE", "Per-account limiter wait interrupted.", false, 0)
	}
	defer release()

	// Live re-validation immediately before trashing (§3.2).
	f, gerr := p.Google.GetFileFields(ctx, tok, it.SourceEntryID, cleanupFields)
	if gerr != nil {
		switch classify.Classify(gerr) {
		case classify.NotFound:
			return p.skip(ctx, it, "ALREADY_GONE")
		case classify.AuthExpired:
			return p.retry(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Source token rejected; cleanup will retry after reconnect.", false, classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(gerr)).Seconds())
		case classify.Permission, classify.InvalidRequest:
			return p.fail(ctx, it, classify.Classify(gerr).String(), "Live source check failed before trashing.")
		default:
			code := "UPSTREAM_UNAVAILABLE"
			if classify.Classify(gerr) == classify.RateLimit {
				code = "RATE_LIMITED"
			}
			if it.AttemptCount+1 >= it.MaxAttempts {
				return p.fail(ctx, it, code, "Live source check exhausted retries.")
			}
			return p.retry(ctx, it, code, "Transient error during live source check; will retry.", true, classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(gerr)).Seconds())
		}
	}
	if f.Trashed {
		return p.skip(ctx, it, "ALREADY_GONE")
	}
	if f.ID != it.SourceEntryID {
		return p.fail(ctx, it, "IDENTITY_MISMATCH", "Live source check returned a different item ID.")
	}
	owned := f.OwnedByMe
	if !owned && f.Capabilities != nil {
		owned = f.Capabilities.CanTrash || f.Capabilities.CanDelete
	}
	if !owned {
		return p.skip(ctx, it, "NOT_OWNED")
	}

	// Live emptiness check for folders: manifest descendants being done is
	// not enough — the folder may still contain files that were never
	// selected (unselected siblings, or a structural ancestor's other
	// content), and trashing the folder would trash those too. Only an
	// actually-empty folder (no non-trashed children) is trashed.
	if it.EntryType == "FOLDER" {
		escaped := strings.ReplaceAll(it.SourceEntryID, "'", "\\'")
		kids, _, lerr := p.Google.ListFiles(ctx, tok, "'"+escaped+"' in parents and trashed = false", 1, "", "name")
		if lerr != nil {
			switch classify.Classify(lerr) {
			case classify.AuthExpired:
				return p.retry(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Source token rejected; cleanup will retry after reconnect.", false, classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(lerr)).Seconds())
			case classify.Permission, classify.InvalidRequest:
				return p.fail(ctx, it, classify.Classify(lerr).String(), "Could not verify the folder is empty before trashing.")
			default:
				code := "UPSTREAM_UNAVAILABLE"
				if classify.Classify(lerr) == classify.RateLimit {
					code = "RATE_LIMITED"
				}
				if it.AttemptCount+1 >= it.MaxAttempts {
					return p.fail(ctx, it, code, "Folder emptiness check exhausted retries.")
				}
				return p.retry(ctx, it, code, "Transient error checking folder contents; will retry.", true, classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(lerr)).Seconds())
			}
		}
		if len(kids) > 0 {
			return p.skip(ctx, it, "FOLDER_NOT_EMPTY_AFTER_CLEANUP")
		}
	}

	trashed, terr := p.Google.TrashFile(ctx, tok, it.SourceEntryID)
	if terr != nil {
		// Trash is idempotent (E7): a landed trash reads back as success.
		if again, gerr2 := p.Google.GetFileFields(ctx, tok, it.SourceEntryID, cleanupFields); gerr2 == nil && again.Trashed {
			return p.complete(ctx, it)
		}
		switch classify.Classify(terr) {
		case classify.Permission:
			return p.fail(ctx, it, "PERMISSION_DENIED", "Google denied trashing this source item.")
		case classify.NotFound:
			return p.skip(ctx, it, "ALREADY_GONE")
		case classify.AuthExpired:
			return p.retry(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Source token rejected; cleanup will retry after reconnect.", false, classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(terr)).Seconds())
		default:
			code := "UPSTREAM_UNAVAILABLE"
			if classify.Classify(terr) == classify.RateLimit {
				code = "RATE_LIMITED"
			}
			if it.AttemptCount+1 >= it.MaxAttempts {
				return p.fail(ctx, it, code, "Trash exhausted retries.")
			}
			return p.retry(ctx, it, code, "Transient error on trash; will retry (trash is idempotent).", true, classify.Backoff(it.AttemptCount+1, classify.RetryAfterOf(terr)).Seconds())
		}
	}
	if trashed.Trashed {
		return p.complete(ctx, it)
	}
	// Unconfirmed: one targeted re-read before counting it done (§3.3).
	again, gerr := p.Google.GetFileFields(ctx, tok, it.SourceEntryID, cleanupFields)
	if gerr == nil && again.Trashed {
		return p.complete(ctx, it)
	}
	return p.retry(ctx, it, "UPSTREAM_UNAVAILABLE", "Trash not confirmed on re-read; will retry.", true, 0)
}

// --- coordinator ----------------------------------------------------------------

func (p *Processor) coordinate(ctx context.Context, migrationID string) (bool, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE current_phase='SOURCE_CLEANUP' AND status='CLEANING_UP'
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
	if pausedAt != nil || cancelAt != nil || status != "CLEANING_UP" || phase != "SOURCE_CLEANUP" {
		return false, nil
	}
	var active int
	err = tx.QueryRow(ctx, `
		SELECT count(*) FROM migration_items mi
		JOIN migration_approvals a ON a.migration_id = mi.migration_id AND a.action='TRASH_SOURCE'
		WHERE mi.migration_id=$1
		  AND mi.id::text = ANY (SELECT jsonb_array_elements_text(a.scope->'eligibleItemIds'))
		  AND mi.cleanup_status IN ('NOT_STARTED','PENDING')`, migID).Scan(&active)
	if err != nil {
		return false, err
	}
	if active > 0 {
		return false, nil
	}
	// Scope work is done. Structural ancestors that never entered the
	// approval scope (no eligible descendants) are recorded SKIPPED/
	// STRUCTURAL so reports don't show eternal NOT_STARTED. Scope-member
	// shells are already terminal here (active counted them above).
	if _, err := tx.Exec(ctx, `
		UPDATE migration_items SET cleanup_status='SKIPPED', cleanup_skip_reason='STRUCTURAL', updated_at=now()
		WHERE migration_id=$1 AND selection_type='STRUCTURAL' AND cleanup_status='NOT_STARTED'`, migID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET current_phase='FINALIZE', status='IN_PROGRESS', updated_at=now()
		WHERE id=$1`, migID); err != nil {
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
