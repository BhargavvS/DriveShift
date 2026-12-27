package fileproc

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/audit"
	"driveshift/internal/classify"
	"driveshift/internal/verifyproc"
)

// expectFor builds the FR13 expectation for a claimed item + destination ID.
func (it *claimedItem) expectFor(destID string) verifyproc.Expect {
	return verifyproc.Expect{
		DestinationID:    destID,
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

// persistVerifiedCopy records COPIED→COMPLETED + VERIFIED when the copy
// response (efficient path) or an adopted copy (RECONCILED) passes the full
// FR13 checks, and increments verified_files atomically.
func (p *Processor) persistVerifiedCopy(ctx context.Context, it *claimedItem, destID, method, actualParent string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE migration_items SET destination_entry_id=$4, copy_status='COMPLETED',
			verification_status='VERIFIED', verification_method=$5, verified_at=now(),
			actual_destination_parent_id=$6,
			last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, it.ID, it.LeaseVersion, p.WorkerID, destID, method, actualParent)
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

func (p *Processor) copyOne(ctx context.Context, migrationID string) (bool, error) {
	it, err := p.claimItem(ctx, migrationID)
	if err != nil || it == nil {
		return false, err
	}
	tok, err := p.Tokens.EnsureAccessToken(ctx, it.UserID, it.DestAccountID)
	if err != nil {
		return true, p.releaseRetry(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Destination token unavailable; copy will retry.", false, 0)
	}
	release, err := p.limiter().Acquire(ctx, it.DestAccountID)
	if err != nil {
		return true, p.releaseRetry(ctx, it, "UPSTREAM_UNAVAILABLE", "Per-account limiter wait interrupted.", false, 0)
	}
	defer release()

	// Uncertain check first (FR12 §3.1 step 1 / E1): a previous attempt may
	// have landed server-side before we crashed or timed out.
	if it.RemoteStartedAt != nil && (it.DestinationEntryID == nil || *it.DestinationEntryID == "") {
		done, err := p.uncertainCheck(ctx, tok, it)
		if err != nil {
			return true, err
		}
		if done {
			return true, nil
		}
	}

	applied, err := p.outcomeCAS(ctx, it, `
		UPDATE migration_items
		SET remote_operation_started_at=now(), attempt_count=attempt_count+1, updated_at=now()
		WHERE `+casWhere)
	if err != nil {
		return true, err
	}
	if !applied {
		return true, nil
	}
	it.AttemptCount++

	var parentArg *string
	if exp := strVal(it.ExpectedParentID); exp != "" && exp != it.DestRootID {
		parentArg = &exp
	}
	hbDone := make(chan struct{})
	go p.heartbeat(ctx, it, hbDone)
	copyCtx, cancel := context.WithTimeout(ctx, copyTimeout)
	copied, gerr := p.Google.CopyFile(copyCtx, tok, it.SourceEntryID, it.Name, parentArg, map[string]string{
		googledrive.MarkerMigrationID:   it.MigrationID,
		googledrive.MarkerSourceEntryID: it.SourceEntryID,
	})
	cancel()
	close(hbDone)
	if gerr != nil {
		return true, p.classifyCopyErr(ctx, it, gerr)
	}
	// Efficient verification path (FR13 §3.1): if the copy response carries
	// every required field and all checks pass, verify from it — no extra
	// call. Otherwise persist COPIED now; FILE_VERIFY re-reads the object.
	if method, _ := verifyproc.CheckCopy(copied, it.expectFor(copied.ID)); method != "" {
		actual := verifyproc.NormalizeParent(copied.Parents, it.DestRootID)
		return true, p.persistVerifiedCopy(ctx, it, copied.ID, method, actual)
	}
	// Persist COPIED + destination ID immediately (FR12 §3.1 step 3),
	// before any verification call exists.
	_, err = p.outcomeCAS(ctx, it, `
		UPDATE migration_items SET destination_entry_id=$4, copy_status='COPIED',
			last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, copied.ID)
	return true, err
}

func (p *Processor) uncertainCheck(ctx context.Context, tok string, it *claimedItem) (bool, error) {
	hits, err := p.Google.SearchByAppProperties(ctx, tok, it.MigrationID,
		googledrive.MarkerSourceEntryID, it.SourceEntryID)
	if err != nil {
		return true, p.releaseRetry(ctx, it, "UPSTREAM_UNAVAILABLE", "Marker search failed; will re-check before any copy.", true, 5)
	}
	switch classify.UncertainDecision(len(hits), it.AttemptCount) {
	case classify.Adopt:
		// Adoption (FR13 §3.4): full checks pass → VERIFIED via RECONCILED.
		if _, reason := verifyproc.CheckCopy(&hits[0], it.expectFor(hits[0].ID)); reason == "" {
			actual := verifyproc.NormalizeParent(hits[0].Parents, it.DestRootID)
			return true, p.persistVerifiedCopy(ctx, it, hits[0].ID, "RECONCILED", actual)
		} else {
			return true, p.failPermanent(ctx, it, "VERIFY_FAILED", "Adopted copy failed validation: "+reason)
		}
	case classify.RecheckWait:
		// Like FR11 E4: wait one cycle and search again before copying.
		return true, p.releaseRetry(ctx, it, "UNCERTAIN_RECHECK", "No marker match yet; re-checking before any copy.", true, 5)
	case classify.ProceedCreate:
		return false, nil
	default: // Conflict
		return true, p.failPermanent(ctx, it, "RECONCILIATION_CONFLICT",
			fmt.Sprintf("multiple destination copies carry this item's markers (%d)", len(hits)))
	}
}

// classifyCopyErr applies the FR14 taxonomy to a failed copy (FR12 §4
// preserved in codes): source gone → SOURCE_NOT_FOUND permanent; lost
// destination access → PERMISSION_DENIED permanent; quota → QUOTA_EXCEEDED
// (action-required, manual retry only); 400 → INVALID_REQUEST permanent;
// timeouts/other transients → RETRY_WAIT and the next attempt's uncertain
// check adopts any landed copy (never a blind re-copy, never premature).
func (p *Processor) classifyCopyErr(ctx context.Context, it *claimedItem, err error) error {
	switch classify.Classify(err) {
	case classify.Quota:
		return p.failPermanent(ctx, it, "QUOTA_EXCEEDED", "Destination storage quota exceeded mid-copy.")
	case classify.Permission:
		return p.failPermanent(ctx, it, "PERMISSION_DENIED", "Destination account cannot read the source file (share revoked?).")
	case classify.NotFound:
		return p.failPermanent(ctx, it, "SOURCE_NOT_FOUND", "Source file no longer exists or is trashed.")
	case classify.InvalidRequest:
		return p.failPermanent(ctx, it, "INVALID_REQUEST", "Google rejected the copy request as invalid.")
	case classify.AuthExpired:
		return p.releaseRetry(ctx, it, "ACCOUNT_REAUTH_REQUIRED", "Destination token rejected; copy will retry after reconnect.", false, p.delayFor(it, err))
	default: // Transient / RateLimit
		code := "UPSTREAM_UNAVAILABLE"
		if classify.Classify(err) == classify.RateLimit {
			code = "RATE_LIMITED"
		}
		if backoffExhausted(it) {
			return p.failPermanent(ctx, it, code, "Copy exhausted retries: "+err.Error())
		}
		return p.releaseRetry(ctx, it, code, "Transient Google error on copy; marker check will reconcile before any re-copy.", false, p.delayFor(it, err))
	}
}

// --- coordinator (FR12 §3.2) ----------------------------------------------------

func (p *Processor) coordinate(ctx context.Context, migrationID string) (bool, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE current_phase='FILE_COPY' AND status='IN_PROGRESS'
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
	if pausedAt != nil || cancelAt != nil || status != "IN_PROGRESS" || phase != "FILE_COPY" {
		return false, nil
	}
	var active, leasedActive, stuckNull int
	err = tx.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE entry_type='FILE' AND copy_status IN ('PENDING','RETRY_WAIT','IN_PROGRESS')),
			count(*) FILTER (WHERE entry_type='FILE' AND copy_status='IN_PROGRESS' AND locked_until >= now()),
			count(*) FILTER (WHERE entry_type='FILE' AND copy_status IN ('PENDING','RETRY_WAIT')
				AND expected_destination_parent_id IS NULL)
		FROM migration_items WHERE migration_id=$1`, migID).
		Scan(&active, &leasedActive, &stuckNull)
	if err != nil {
		return false, err
	}
	if leasedActive > 0 {
		return false, nil // copies in flight under live leases
	}
	if stuckNull > 0 {
		// Post-barrier invariant: every placed file has a concrete parent.
		// Anything still expected-less is unplaceable (parent failed
		// outside the folder barrier's closure, or corruption) — block it
		// explicitly instead of stalling the phase forever.
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET copy_status='BLOCKED',
				last_error_code='PLACEMENT_PARENT_MISSING',
				last_error_message='No resolvable destination parent for this file.',
				updated_at=now()
			WHERE migration_id=$1 AND entry_type='FILE'
			  AND copy_status IN ('PENDING','RETRY_WAIT')
			  AND expected_destination_parent_id IS NULL`, migID); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET blocked_items = (
				SELECT count(*) FROM migration_items WHERE migration_id=$1 AND copy_status='BLOCKED'),
				updated_at=now()
			WHERE id=$1`, migID); err != nil {
			return false, err
		}
		if active-stuckNull > 0 {
			return true, tx.Commit(ctx) // progressed (blocked stamps); copies remain
		}
	}
	if active-stuckNull > 0 {
		return false, nil // future retries remain: wait
	}
	// Every required file is terminal (COPIED / FAILED_PERMANENT / BLOCKED /
	// SKIPPED shortcuts): transition to verification (FR13).
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET current_phase='FILE_VERIFY', updated_at=now() WHERE id=$1`, migID); err != nil {
		return false, err
	}
	// FR17 §3.1 milestone: one summary row with counts (per-item rows exist
	// only for failures) so the FR16 audit timeline shows the copy phase end.
	var total, copied, failed int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE copy_status IN ('COPIED','COMPLETED')),
		       count(*) FILTER (WHERE copy_status IN ('FAILED_PERMANENT','BLOCKED'))
		FROM migration_items WHERE migration_id=$1 AND entry_type='FILE'`, migID).
		Scan(&total, &copied, &failed); err != nil {
		return false, err
	}
	if err := audit.WriteTx(ctx, tx, audit.Entry{
		MigrationID: &migID, Actor: audit.SystemActor("fileproc"),
		Action: "files.phase_completed",
		Details: map[string]any{
			"files": total, "copied": copied, "failedOrBlocked": failed,
			"nextPhase": "FILE_VERIFY",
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
