package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/audit"
	"driveshift/internal/classify"
	"driveshift/internal/placement"
)

// planPlacement loads the frozen manifest and resolves FR8 placement. The
// concrete source root ID is re-resolved via files.get("root") as the source
// account (the same authoritative resolution seeding used, FR6 §3.2) — any
// failure aborts completion for this step so it retries rather than guessing.
func (s *Scanner) planPlacement(ctx context.Context, migrationID, mode, userID, sourceAccountID, destRootID string) (placement.Plan, error) {
	tok, err := s.Tokens.EnsureAccessToken(ctx, userID, sourceAccountID)
	if err != nil {
		return placement.Plan{}, err
	}
	sourceRootID, err := s.Google.RootFolderID(ctx, tok)
	if err != nil {
		return placement.Plan{}, err
	}
	if sourceRootID == "" {
		return placement.Plan{}, fmt.Errorf("source root folder ID not reported by Google")
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT source_entry_id, source_parent_id, entry_type, selection_type, copy_status, name
		FROM migration_items WHERE migration_id=$1`, migrationID)
	if err != nil {
		return placement.Plan{}, err
	}
	defer rows.Close()
	var items []placement.Item
	for rows.Next() {
		var it placement.Item
		if err := rows.Scan(&it.SourceEntryID, &it.SourceParentID, &it.EntryType,
			&it.SelectionType, &it.CopyStatus, &it.Name); err != nil {
			return placement.Plan{}, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return placement.Plan{}, err
	}
	return placement.Resolve(items, mode, sourceRootID, destRootID), nil
}

// applyPlacement persists FR8 post-scan planning inside the completion
// transaction: one folder mapping per manifest folder (PRESERVE), concrete
// expected parents for resolved items, BLOCKED stamps for unresolvable
// ones (E1). Pending resolutions stay NULL — FR11 stamps them when each
// parent mapping verifies; they are never stored as root.
func applyPlacement(ctx context.Context, tx pgx.Tx, migrationID string, plan placement.Plan) error {
	for _, m := range plan.Mappings {
		if _, err := tx.Exec(ctx, `
			INSERT INTO migration_folder_mappings(migration_id, source_folder_id,
				source_parent_folder_id, expected_destination_parent_id, folder_name)
			VALUES($1,$2,$3,$4,$5)
			ON CONFLICT (migration_id, source_folder_id) DO NOTHING`,
			migrationID, m.SourceFolderID, m.SourceParentFolderID, m.ExpectedParentID, m.FolderName); err != nil {
			return err
		}
	}
	var resolvedSrc, resolvedDest []string
	var blockedSrc, blockedReason []string
	for srcID, r := range plan.Resolutions {
		switch r.Kind {
		case placement.Resolved:
			resolvedSrc = append(resolvedSrc, srcID)
			resolvedDest = append(resolvedDest, r.ParentID)
		case placement.Blocked:
			blockedSrc = append(blockedSrc, srcID)
			blockedReason = append(blockedReason, r.Reason)
		}
	}
	if len(resolvedSrc) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items mi SET expected_destination_parent_id = v.dest, updated_at=now()
			FROM unnest($1::text[], $2::text[]) AS v(src, dest)
			WHERE mi.migration_id=$3 AND mi.source_entry_id = v.src`,
			resolvedSrc, resolvedDest, migrationID); err != nil {
			return err
		}
	}
	if len(blockedSrc) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items mi SET copy_status='BLOCKED',
				last_error_code='PLACEMENT_PARENT_MISSING', last_error_message=v.reason, updated_at=now()
			FROM unnest($1::text[], $2::text[]) AS v(src, reason)
			WHERE mi.migration_id=$3 AND mi.source_entry_id = v.src AND mi.copy_status='PENDING'`,
			blockedSrc, blockedReason, migrationID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET blocked_items = (
				SELECT count(*) FROM migration_items WHERE migration_id=$1 AND copy_status='BLOCKED'),
				updated_at=now()
			WHERE id=$1`, migrationID); err != nil {
			return err
		}
	}
	return nil
}

// --- claim (FR10 §3.3 discipline, one page per claim) -------------------------

type claimedTask struct {
	ID              string
	MigrationID     string
	UserID          string
	SourceAccountID string
	FolderID        string
	Depth           int
	PageToken       *string
	AttemptCount    int
	MaxAttempts     int
}

const claimTaskSQL = `
WITH claimed AS (
	SELECT t.id, t.migration_id FROM migration_scan_tasks t
	JOIN migrations m ON m.id = t.migration_id
	WHERE m.status='SCANNING' AND m.scan_status='RUNNING' AND m.current_phase='SCAN'
	  AND m.paused_at IS NULL AND m.cancel_requested_at IS NULL
	  AND ($3 = '' OR t.migration_id::text = $3)
	  AND ((t.status IN ('PENDING','RETRY_WAIT')
	        AND (t.next_retry_at IS NULL OR t.next_retry_at <= now()))
	       OR (t.status='RUNNING' AND t.locked_until < now()))
	ORDER BY t.depth, t.created_at
	LIMIT 1
	FOR UPDATE OF t SKIP LOCKED
)
UPDATE migration_scan_tasks t
SET status='RUNNING', locked_by=$1, locked_until=now() + ($2::interval), updated_at=now()
FROM claimed JOIN migrations m ON m.id = claimed.migration_id
WHERE t.id = claimed.id
RETURNING t.id::text, t.migration_id::text, m.user_id::text, m.source_account_id::text,
	t.source_folder_id, t.depth, t.page_token, t.attempt_count, t.max_attempts`

func (s *Scanner) claimTask(ctx context.Context, migrationID string) (*claimedTask, error) {
	var t claimedTask
	err := s.Pool.QueryRow(ctx, claimTaskSQL, s.WorkerID, leaseDuration.String(), migrationID).Scan(
		&t.ID, &t.MigrationID, &t.UserID, &t.SourceAccountID,
		&t.FolderID, &t.Depth, &t.PageToken, &t.AttemptCount, &t.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// taskOutcome is one conditional state write for a claimed task. The
// locked_by+status CAS makes stale owners harmless (their update affects
// zero rows and the surrounding transaction rolls back).
type taskOutcome struct {
	Status         string
	Code           string
	Message        string
	NextRetryAt    *time.Time
	BumpAttempt    bool
	ResetPage      bool
	PageToken      *string // checkpoint (when !ResetPage)
	HasPageToken   bool
	PagesDelta     int64
	ItemsDelta     int64
	ShortcutsDelta int64
}

func (s *Scanner) applyTaskOutcome(ctx context.Context, db dbExec, taskID string, o taskOutcome) (bool, error) {
	code, msg := o.Code, o.Message
	tag, err := db.Exec(ctx, `
		UPDATE migration_scan_tasks SET
			status=$3,
			page_token = CASE WHEN $4 THEN NULL WHEN $5 THEN $6 ELSE page_token END,
			attempt_count = attempt_count + CASE WHEN $7 THEN 1 ELSE 0 END,
			next_retry_at=$8, last_error_code=$9, last_error_message=$10,
			pages_processed = pages_processed + $11,
			items_discovered = items_discovered + $12,
			shortcuts_skipped = shortcuts_skipped + $13,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE id=$1 AND locked_by=$2 AND status='RUNNING'`,
		taskID, s.WorkerID, o.Status, o.ResetPage, o.HasPageToken, o.PageToken,
		o.BumpAttempt, o.NextRetryAt, nullIfEmpty(code), nullIfEmpty(msg),
		o.PagesDelta, o.ItemsDelta, o.ShortcutsDelta)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// --- one scan page (FR6 §3.3) --------------------------------------------------

// scanOnePage claims the next BFS task and processes exactly one Drive page:
// rows + subtasks + counters + checkpoint commit together, so a crash
// mid-page loses nothing and a crash after commit resumes at page_token.
func (s *Scanner) scanOnePage(ctx context.Context, migrationID string) (bool, error) {
	task, err := s.claimTask(ctx, migrationID)
	if err != nil {
		return false, err
	}
	if task == nil {
		return false, nil
	}

	tok, err := s.Tokens.EnsureAccessToken(ctx, task.UserID, task.SourceAccountID)
	if err != nil {
		code := "UPSTREAM_UNAVAILABLE"
		if errors.Is(err, accounts.ErrReauthRequired) {
			code = "ACCOUNT_REAUTH_REQUIRED"
		}
		return true, s.applyRetryable(ctx, task, code, "Source account token unavailable; scan will retry.", 0)
	}

	pageToken := ""
	if task.PageToken != nil {
		pageToken = *task.PageToken
	}
	files, nextToken, err := s.Google.ListChildren(ctx, tok, task.FolderID, pageToken)
	if err != nil {
		return true, s.handlePageError(ctx, task, err)
	}
	return true, s.commitPage(ctx, task, files, nextToken)
}

// handlePageError classifies a failed page fetch (FR6 §3.3/E3/E7; FR14 will
// own the full taxonomy): invalidated page token restarts the task at
// page 1 (counted as an attempt), permission/not-found fail the task
// permanently while siblings continue, everything else backs off.
func (s *Scanner) handlePageError(ctx context.Context, task *claimedTask, err error) error {
	// FR6 E3 first: a Google-invalidated page token restarts this task from
	// page 1 (classified retry with checkpoint reset) — before FR14 classes.
	if httpStatus(err) == 400 {
		status, next := retryDecision(task.AttemptCount, task.MaxAttempts, classify.RetryAfterOf(err))
		return s.updateTask(ctx, task.ID, taskOutcome{
			Status: status, Code: "PAGE_TOKEN_INVALID",
			Message:     "Google invalidated the page token; restarting this folder from page 1.",
			NextRetryAt: next, BumpAttempt: true, ResetPage: true,
		})
	}
	switch classify.Classify(err) {
	case classify.Quota:
		return s.updateTask(ctx, task.ID, taskOutcome{
			Status: "FAILED", Code: "QUOTA_EXCEEDED",
			Message: "Google reported the source account is over quota.",
		})
	case classify.Permission:
		return s.updateTask(ctx, task.ID, taskOutcome{
			Status: "FAILED", Code: "PERMISSION_DENIED",
			Message: "Google denied access to this folder.",
		})
	case classify.NotFound:
		return s.updateTask(ctx, task.ID, taskOutcome{
			Status: "FAILED", Code: "NOT_FOUND",
			Message: "Folder no longer exists on Google Drive.",
		})
	case classify.InvalidRequest:
		return s.updateTask(ctx, task.ID, taskOutcome{
			Status: "FAILED", Code: "INVALID_REQUEST",
			Message: "Google rejected the listing request as invalid.",
		})
	case classify.RateLimit:
		return s.applyRetryable(ctx, task, "RATE_LIMITED", "Google rate-limited the listing; scan will retry.", classify.RetryAfterOf(err))
	case classify.AuthExpired:
		// EnsureAccessToken already refreshed once; a 401 here means the
		// token was revoked — park with backoff (reconnect unblocks).
		return s.applyRetryable(ctx, task, "ACCOUNT_REAUTH_REQUIRED", "Source token rejected; scan will retry after reconnect.", 0)
	default:
		return s.applyRetryable(ctx, task, "UPSTREAM_UNAVAILABLE", "Transient Google error while listing; scan will retry.", classify.RetryAfterOf(err))
	}
}

func (s *Scanner) applyRetryable(ctx context.Context, task *claimedTask, code, msg string, hint time.Duration) error {
	status, next := retryDecision(task.AttemptCount, task.MaxAttempts, hint)
	return s.updateTask(ctx, task.ID, taskOutcome{
		Status: status, Code: code, Message: msg,
		NextRetryAt: next, BumpAttempt: true,
	})
}

func (s *Scanner) updateTask(ctx context.Context, taskID string, o taskOutcome) error {
	_, err := s.applyTaskOutcome(ctx, s.Pool, taskID, o)
	return err
}

func (s *Scanner) commitPage(ctx context.Context, task *claimedTask, files []googledrive.File, nextToken string) error {
	plan := planPage(task.FolderID, task.Depth, files, randomIDGen())

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var parentItemID string
	_ = tx.QueryRow(ctx, `
		SELECT id::text FROM migration_items
		WHERE migration_id=$1 AND source_entry_id=$2`,
		task.MigrationID, task.FolderID).Scan(&parentItemID) // ErrNoRows → NULL parent (defensive)

	var insItems, insFiles, insFolders, insShortcuts int64
	for i := range plan.Rows {
		row := &plan.Rows[i]
		inserted, err := insertScanItemAttempt(ctx, tx, task.MigrationID, row, parentItemID)
		if err != nil {
			return err
		}
		if !inserted {
			continue // overlap/page replay: first observation wins, no counter inflation
		}
		insItems++
		switch row.EntryType {
		case "FILE":
			insFiles++
		case "FOLDER":
			insFolders++
		case "SHORTCUT":
			insShortcuts++
		}
	}
	for _, t := range plan.Subtasks {
		if _, err := tx.Exec(ctx, `
			INSERT INTO migration_scan_tasks(id, migration_id, source_folder_id, parent_task_id, depth)
			VALUES($1,$2,$3,$4,$5)
			ON CONFLICT (migration_id, source_folder_id) DO NOTHING`,
			t.ID, task.MigrationID, t.SourceFolderID, task.ID, t.Depth); err != nil {
			return err
		}
	}

	outcome := taskOutcome{
		Status: "PENDING", PagesDelta: 1,
		ItemsDelta: insItems, ShortcutsDelta: insShortcuts,
		HasPageToken: true,
	}
	if nextToken == "" {
		outcome.Status = "COMPLETED"
	} else {
		outcome.PageToken = &nextToken
	}
	if plan.DepthExceeded {
		outcome.Status = "FAILED"
		outcome.Code = "DEPTH_EXCEEDED"
		outcome.Message = "Folder nesting exceeds the discovery depth cap."
	}
	applied, err := s.applyTaskOutcome(ctx, tx, task.ID, outcome)
	if err != nil {
		return err
	}
	if !applied {
		return nil // stale lease owner: roll back, the new owner reprocesses idempotently
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET
			total_items = total_items + $2,
			total_files = total_files + $3,
			total_folders = total_folders + $4,
			updated_at=now()
		WHERE id=$1`, task.MigrationID, insItems, insFiles, insFolders); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- completion & phase handoff (FR6 §3.4) --------------------------------------

// completeScans is the phase coordinator for scans: for each SCANNING
// migration whose tasks have all reached a terminal state, it locks the
// migration row and transitions atomically — COMPLETED + next phase when
// every task completed, INCOMPLETE + ACTION_REQUIRED when any task failed
// (the job never proceeds on a partial inventory). Workers never transition
// phases elsewhere.
func (s *Scanner) completeScans(ctx context.Context, migrationID string) (bool, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE status='SCANNING' AND scan_status='RUNNING' AND current_phase='SCAN'
		  AND ($1 = '' OR id::text = $1)
		ORDER BY updated_at LIMIT 10`, migrationID)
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

	progressed := false
	for _, id := range ids {
		done, err := s.completeOneScan(ctx, id)
		if err != nil {
			return progressed, err
		}
		if done {
			progressed = true
		}
	}
	return progressed, nil
}

func (s *Scanner) completeOneScan(ctx context.Context, migrationID string) (bool, error) {
	// Advisory pre-check (no lock): only pay for the post-scan preflight
	// Google call when this migration actually looks completable. The
	// locked transaction below re-verifies everything before transitioning.
	var status, scanStatus, phase, structure, userID, destAccountID, sourceAccountID, destRootID string
	var pausedAt, cancelAt *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT status, scan_status, current_phase, folder_structure,
		       user_id::text, destination_account_id::text, source_account_id::text,
		       destination_folder_id, paused_at, cancel_requested_at
		FROM migrations WHERE id=$1`, migrationID).
		Scan(&status, &scanStatus, &phase, &structure, &userID, &destAccountID, &sourceAccountID, &destRootID, &pausedAt, &cancelAt)
	if err != nil {
		return false, err
	}
	if status != "SCANNING" || scanStatus != "RUNNING" || phase != "SCAN" || pausedAt != nil || cancelAt != nil {
		return false, nil
	}
	var active, failed bool
	if err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM migration_scan_tasks WHERE migration_id=$1
			AND status IN ('PENDING','RUNNING','RETRY_WAIT'))`, migrationID).Scan(&active); err != nil {
		return false, err
	}
	if active {
		return false, nil // siblings still scanning (incl. maximising known manifest)
	}
	if err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM migration_scan_tasks WHERE migration_id=$1 AND status='FAILED')`,
		migrationID).Scan(&failed); err != nil {
		return false, err
	}

	// FR9 §3.3 post-scan preflight (advisory, stored on the migration) and
	// FR8 placement planning: computed before the transition transaction;
	// if a racing worker wins the transition, the results are discarded
	// with the rollback.
	var warningsJSON string
	var plan placement.Plan
	if !failed {
		warningsJSON = s.computePreflight(ctx, migrationID, userID, destAccountID)
		p, perr := s.planPlacement(ctx, migrationID, structure, userID, sourceAccountID, destRootID)
		if perr != nil {
			return false, perr // retry next step; scan stays RUNNING
		}
		plan = p
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var lockedStatus, lockedScan, lockedPhase string
	var lockedPaused, lockedCancel *time.Time
	err = tx.QueryRow(ctx, `
		SELECT status, scan_status, current_phase, paused_at, cancel_requested_at
		FROM migrations WHERE id=$1 FOR UPDATE`, migrationID).
		Scan(&lockedStatus, &lockedScan, &lockedPhase, &lockedPaused, &lockedCancel)
	if err != nil {
		return false, err
	}
	if lockedStatus != "SCANNING" || lockedScan != "RUNNING" || lockedPhase != "SCAN" || lockedPaused != nil || lockedCancel != nil {
		return false, nil // another worker transitioned (or paused/cancelled) first
	}
	// Re-verify terminal task state under the lock (a task may have been
	// re-claimed between the advisory check and here — status RUNNING with
	// an expired lease is still "active" for completion purposes).
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM migration_scan_tasks WHERE migration_id=$1
			AND status IN ('PENDING','RUNNING','RETRY_WAIT'))`, migrationID).Scan(&active); err != nil {
		return false, err
	}
	if active {
		return false, nil
	}
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM migration_scan_tasks WHERE migration_id=$1 AND status='FAILED')`,
		migrationID).Scan(&failed); err != nil {
		return false, err
	}
	if failed {
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET scan_status='INCOMPLETE', status='ACTION_REQUIRED',
				last_error_code=COALESCE(last_error_code,'SCAN_INCOMPLETE'),
				last_error_message=COALESCE(last_error_message,'Discovery incomplete: a folder could not be scanned.'),
				updated_at=now()
			WHERE id=$1`, migrationID); err != nil {
			return false, err
		}
		if err := audit.WriteTx(ctx, tx, audit.Entry{
			MigrationID: &migrationID, Actor: audit.SystemActor("scanner"),
			Action:  "scan.incomplete",
			Details: map[string]any{"code": "SCAN_INCOMPLETE"},
		}); err != nil {
			return false, err
		}
	} else {
		nextPhase := "FILE_COPY"
		if structure == "PRESERVE" {
			nextPhase = "FOLDER_CREATE"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET scan_status='COMPLETED', status='IN_PROGRESS',
				current_phase=$2, preflight_warnings=$3::jsonb, updated_at=now()
			WHERE id=$1`, migrationID, nextPhase, warningsJSON); err != nil {
			return false, err
		}
		// Generic FR10 wakeup (IDs only, D-10) so the next phase is picked up
		// by the same outbox/RabbitMQ path as migration.created.
		payload, _ := json.Marshal(map[string]string{"migrationId": migrationID})
		if _, err := tx.Exec(ctx, `
			INSERT INTO migration_outbox(aggregate_type, aggregate_id, event_type, payload)
			VALUES('migration',$1,'migration.work_requested',$2::jsonb)`,
			migrationID, string(payload)); err != nil {
			return false, err
		}
		// FR8 §3.3 moment 1 (post-scan planning): folder mappings + concrete
		// expected parents for root-level/FLATTEN items + BLOCKED stamps.
		if err := applyPlacement(ctx, tx, migrationID, plan); err != nil {
			return false, err
		}
		// FR17 §3.1 milestone: one summary row (counts, never per-item) so
		// the FR16 audit timeline shows discovery finished.
		var total, files, folders int64
		if err := tx.QueryRow(ctx, `
			SELECT count(*),
			       count(*) FILTER (WHERE entry_type='FILE'),
			       count(*) FILTER (WHERE entry_type='FOLDER')
			FROM migration_items WHERE migration_id=$1`, migrationID).
			Scan(&total, &files, &folders); err != nil {
			return false, err
		}
		if err := audit.WriteTx(ctx, tx, audit.Entry{
			MigrationID: &migrationID, Actor: audit.SystemActor("scanner"),
			Action: "scan.completed",
			Details: map[string]any{
				"items": total, "files": files, "folders": folders,
				"nextPhase": nextPhase,
			},
		}); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// computePreflight implements FR9 §3.3: Σ source_size_bytes (a lower bound —
// native files report no size) vs a fresh FR3 destination snapshot, plus a
// skipped-shortcut inventory line. Advisory only: it never blocks the phase
// transition. Returns a JSON array of {code, message} warnings ('[]' when clean).
func (s *Scanner) computePreflight(ctx context.Context, migrationID, userID, destAccountID string) string {
	var estBytes, shortcutCount int64
	_ = s.Pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(source_size_bytes),0)::bigint FROM migration_items
		WHERE migration_id=$1 AND entry_type='FILE'`, migrationID).Scan(&estBytes)
	_ = s.Pool.QueryRow(ctx, `
		SELECT count(*) FROM migration_items
		WHERE migration_id=$1 AND entry_type='SHORTCUT'`, migrationID).Scan(&shortcutCount)

	warnings := []map[string]string{}
	if s.DestStorage != nil {
		snap, err := s.DestStorage(ctx, userID, destAccountID)
		switch {
		case err != nil || snap == nil || !snap.StorageAvailable:
			warnings = append(warnings, map[string]string{
				"code":    "CAPACITY_UNKNOWN",
				"message": "Destination storage could not be checked; capacity is unknown.",
			})
		case snap.QuotaBytesFree == nil:
			warnings = append(warnings, map[string]string{
				"code":    "CAPACITY_UNKNOWN",
				"message": "Google did not report a destination storage limit; capacity cannot be checked.",
			})
		default:
			free, perr := parseInt64Str(snap.QuotaBytesFree)
			if perr == nil && estBytes > free {
				warnings = append(warnings, map[string]string{
					"code": "CAPACITY_MAY_BE_INSUFFICIENT",
					"message": fmt.Sprintf("Estimated %d bytes (a lower bound) may exceed destination free space (%d bytes free).",
						estBytes, free),
				})
			}
		}
	}
	if shortcutCount > 0 {
		warnings = append(warnings, map[string]string{
			"code":    "SHORTCUTS_SKIPPED",
			"message": fmt.Sprintf("%d shortcut(s) were recorded and skipped, not migrated.", shortcutCount),
		})
	}
	b, _ := json.Marshal(warnings)
	return string(b)
}

func parseInt64Str(s *string) (int64, error) {
	if s == nil {
		return 0, fmt.Errorf("nil")
	}
	return strconv.ParseInt(*s, 10, 64)
}
