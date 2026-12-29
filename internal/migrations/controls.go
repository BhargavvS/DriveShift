package migrations

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"driveshift/internal/audit"
)

// FR16 controls + FR15 approval. Every control runs in one transaction
// locking the migration row: validate transition → write flags/audit →
// outbox wakeup. Workers observe flags before each claim.

const KindStateConflict = "state_conflict" // 409 STATE_CONFLICT

type ControlResult struct {
	MigrationID    string
	Status         string
	ScheduledItems int
}

type migLock struct {
	ID              string
	Status          string
	Phase           string
	ScanStatus      string
	Intent          string
	SourceAccountID string
	DestAccountID   string
	PausedAt        *time.Time
	CancelAt        *time.Time
}

func lockMigration(ctx context.Context, tx pgx.Tx, migID, userID string) (*migLock, *Failure) {
	var m migLock
	err := tx.QueryRow(ctx, `
		SELECT id::text, status, current_phase, scan_status,
		       COALESCE(options->>'sourceCleanup','KEEP_SOURCE'),
		       source_account_id::text, destination_account_id::text, paused_at, cancel_requested_at
		FROM migrations WHERE id=$1 AND user_id=$2 FOR UPDATE`, migID, userID).
		Scan(&m.ID, &m.Status, &m.Phase, &m.ScanStatus, &m.Intent,
			&m.SourceAccountID, &m.DestAccountID, &m.PausedAt, &m.CancelAt)
	if err == pgx.ErrNoRows {
		return nil, notFoundFailure()
	}
	if err != nil {
		return nil, retryableFailure()
	}
	return &m, nil
}

func (m *migLock) reported() string { return reportedStatus(m.Status, m.CancelAt) }

func (m *migLock) conflict(reason string) *Failure {
	return fail(KindStateConflict, Detail{Reason: reason})
}

func auditTx(ctx context.Context, tx pgx.Tx, userID, migID, actor, action string, details map[string]any) error {
	b, _ := json.Marshal(details)
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_logs(user_id, migration_id, actor, action, details, request_id)
		VALUES($1,$2,$3,$4,$5::jsonb,$6)`, nullStr(userID), migID, actor, action, string(b),
		nullStr(audit.RequestID(ctx)))
	return err
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func wakeupTx(ctx context.Context, tx pgx.Tx, migID string) error {
	payload, _ := json.Marshal(map[string]string{"migrationId": migID})
	_, err := tx.Exec(ctx, `
		INSERT INTO migration_outbox(aggregate_type, aggregate_id, event_type, payload)
		VALUES('migration',$1,'migration.work_requested',$2::jsonb)`, migID, string(payload))
	return err
}

func statusForPhase(phase, scanStatus string) string {
	switch phase {
	case "SCAN":
		if scanStatus == "PENDING" {
			return "QUEUED"
		}
		return "SCANNING"
	case "SOURCE_CLEANUP":
		return "CLEANING_UP"
	default:
		return "IN_PROGRESS"
	}
}

func (s *Service) Pause(ctx context.Context, userID, migID, reason string) (*ControlResult, *Failure) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, retryableFailure()
	}
	defer tx.Rollback(ctx)
	m, f := lockMigration(ctx, tx, migID, userID)
	if f != nil {
		return nil, f
	}
	if terminalStatuses[m.Status] {
		return nil, m.conflict(fmt.Sprintf("migration is %s and cannot be paused", m.reported()))
	}
	if m.Status == "PAUSED" {
		return &ControlResult{MigrationID: migID, Status: "PAUSED"}, nil // idempotent double-click
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET status='PAUSED', paused_at=now(), updated_at=now() WHERE id=$1`, migID); err != nil {
		return nil, retryableFailure()
	}
	details := map[string]any{}
	if reason != "" {
		details["reason"] = reason
	}
	if err := auditTx(ctx, tx, userID, migID, "user:"+userID, "migration.paused", details); err != nil {
		return nil, retryableFailure()
	}
	if err := wakeupTx(ctx, tx, migID); err != nil {
		return nil, retryableFailure()
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, retryableFailure()
	}
	return &ControlResult{MigrationID: migID, Status: "PAUSED"}, nil
}

func (s *Service) Cancel(ctx context.Context, userID, migID, reason string) (*ControlResult, *Failure) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, retryableFailure()
	}
	defer tx.Rollback(ctx)
	m, f := lockMigration(ctx, tx, migID, userID)
	if f != nil {
		return nil, f
	}
	if terminalStatuses[m.Status] {
		return nil, m.conflict(fmt.Sprintf("migration is %s and cannot be cancelled", m.reported()))
	}
	if m.CancelAt != nil {
		return &ControlResult{MigrationID: migID, Status: "CANCEL_REQUESTED"}, nil // idempotent
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET cancel_requested_at=now(), updated_at=now() WHERE id=$1`, migID); err != nil {
		return nil, retryableFailure()
	}
	details := map[string]any{}
	if reason != "" {
		details["reason"] = reason
	}
	if err := auditTx(ctx, tx, userID, migID, "user:"+userID, "migration.cancel_requested", details); err != nil {
		return nil, retryableFailure()
	}
	if err := wakeupTx(ctx, tx, migID); err != nil {
		return nil, retryableFailure()
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, retryableFailure()
	}
	return &ControlResult{MigrationID: migID, Status: "CANCEL_REQUESTED"}, nil
}

func (s *Service) Resume(ctx context.Context, userID, migID string) (*ControlResult, *Failure) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, retryableFailure()
	}
	defer tx.Rollback(ctx)
	m, f := lockMigration(ctx, tx, migID, userID)
	if f != nil {
		return nil, f
	}
	if m.Status != "PAUSED" && m.Status != "ACTION_REQUIRED" {
		return nil, m.conflict(fmt.Sprintf("migration is %s and cannot be resumed (only PAUSED or ACTION_REQUIRED can resume)", m.reported()))
	}
	// Blocked-by-auth resumes only succeed once accounts are ACTIVE again (E4).
	for _, acc := range []struct{ id, field string }{{m.SourceAccountID, "sourceAccountId"}, {m.DestAccountID, "destinationAccountId"}} {
		var st string
		if err := tx.QueryRow(ctx, `SELECT status FROM connected_accounts WHERE id=$1`, acc.id).Scan(&st); err != nil {
			return nil, retryableFailure()
		}
		if st != "ACTIVE" {
			return nil, fail(KindStateConflict, Detail{Field: acc.field,
				Reason: "account needs to be reconnected before the migration can resume"})
		}
	}
	newStatus := statusForPhase(m.Phase, m.ScanStatus)
	// Seed-failure recovery: a scan that failed during seeding (e.g. root
	// resolution) sits at SCAN/INCOMPLETE with zero scan tasks. Resuming it
	// into SCANNING wedges it forever — seedOne only claims QUEUED+PENDING.
	// When no tasks exist there is nothing to duplicate, so reset the scan
	// to its initial QUEUED/PENDING state and let seeding run again.
	// (INCOMPLETE with tasks means discovery ran and some tasks failed;
	// that path is recovered via Retry, not re-seeding.)
	scanReset := false
	if m.Phase == "SCAN" && m.ScanStatus == "INCOMPLETE" {
		var tasks int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM migration_scan_tasks WHERE migration_id=$1`, migID).Scan(&tasks); err != nil {
			return nil, retryableFailure()
		}
		if tasks == 0 {
			scanReset = true
			newStatus = "QUEUED"
		}
	}
	if scanReset {
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET status=$2, scan_status='PENDING', paused_at=NULL,
				last_error_code=NULL, last_error_message=NULL, updated_at=now()
			WHERE id=$1`, migID, newStatus); err != nil {
			return nil, retryableFailure()
		}
	} else if _, err := tx.Exec(ctx, `
		UPDATE migrations SET status=$2, paused_at=NULL, updated_at=now() WHERE id=$1`, migID, newStatus); err != nil {
		return nil, retryableFailure()
	}
	if err := auditTx(ctx, tx, userID, migID, "user:"+userID, "migration.resumed", map[string]any{"status": newStatus}); err != nil {
		return nil, retryableFailure()
	}
	if err := wakeupTx(ctx, tx, migID); err != nil {
		return nil, retryableFailure()
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, retryableFailure()
	}
	return &ControlResult{MigrationID: migID, Status: newStatus}, nil
}

// --- manual retry (FR14 §3.4 semantics) ----------------------------------------

type RetryRequest struct {
	ItemIDs                  []string `json:"itemIds"`
	IncludeBlockedDependents bool     `json:"includeBlockedDependents"`
	RetryAllEligible         bool     `json:"retryAllEligible"`
}

type scopeItem struct {
	ID                 string
	ParentItemID       *string
	EntryType          string
	SelectionType      string
	CopyStatus         string
	VerificationStatus string
	CleanupStatus      string
	DestinationEntryID *string
	SourceEntryID      string
	SourceParentID     string
}

// computeScope expands selected roots to their full scope (root + descendants
// via manifest parent chain) and partitions scope into cleanup-eligible
// (VERIFIED with destination ID) vs not-verified. Pure — unit-tested.
func computeScope(items []scopeItem) (roots, eligible, notVerified []string) {
	children := map[string][]string{}
	byID := map[string]scopeItem{}
	for _, it := range items {
		byID[it.ID] = it
		if it.ParentItemID != nil {
			children[*it.ParentItemID] = append(children[*it.ParentItemID], it.ID)
		}
	}
	queue := []string{}
	for _, it := range items {
		if it.SelectionType == "SELECTED" {
			roots = append(roots, it.ID)
			queue = append(queue, it.ID)
		}
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		it := byID[id]
		if it.VerificationStatus == "VERIFIED" && it.DestinationEntryID != nil {
			eligible = append(eligible, id)
		} else {
			notVerified = append(notVerified, id)
		}
		queue = append(queue, children[id]...)
	}
	// Structural ancestor folders of eligible items join the scope as
	// shells: after their verified contents are trashed they are empty and
	// cleanup may trash the folder itself — but only after a live Drive
	// check confirms no (unselected) children remain (cleanupproc).
	seenEligible := map[string]bool{}
	for _, id := range eligible {
		seenEligible[id] = true
	}
	for _, id := range eligible {
		for parent := byID[id].ParentItemID; parent != nil; {
			p := byID[*parent]
			if p.SelectionType == "STRUCTURAL" && p.EntryType == "FOLDER" && !seenEligible[p.ID] {
				seenEligible[p.ID] = true
				eligible = append(eligible, p.ID)
			}
			parent = p.ParentItemID
		}
	}
	return roots, eligible, notVerified
}

func (s *Service) loadScopeItems(ctx context.Context, tx pgx.Tx, migID string) ([]scopeItem, *Failure) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, parent_item_id::text, entry_type, selection_type, copy_status,
		       verification_status, cleanup_status, destination_entry_id, source_entry_id, source_parent_id
		FROM migration_items WHERE migration_id=$1 ORDER BY created_at, id`, migID)
	if err != nil {
		return nil, retryableFailure()
	}
	defer rows.Close()
	var out []scopeItem
	for rows.Next() {
		var it scopeItem
		if err := rows.Scan(&it.ID, &it.ParentItemID, &it.EntryType, &it.SelectionType,
			&it.CopyStatus, &it.VerificationStatus, &it.CleanupStatus,
			&it.DestinationEntryID, &it.SourceEntryID, &it.SourceParentID); err != nil {
			return nil, retryableFailure()
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, retryableFailure()
	}
	return out, nil
}

// --- cleanup approval (FR15 §3.1) ------------------------------------------------

type ApprovalRequest struct {
	Action string `json:"action"`
	Scope  *struct {
		VerifiedOnly *bool `json:"verifiedOnly"`
	} `json:"scope"`
	Confirm bool `json:"confirm"`
}

type ApprovalResult struct {
	MigrationID    string
	ApprovalStatus string
	CleanupStatus  string
}

func (s *Service) Approve(ctx context.Context, userID, migID string, req *ApprovalRequest) (*ApprovalResult, *Failure) {
	if !req.Confirm {
		return nil, fail(KindValidation, Detail{Field: "confirm", Reason: "must be true"})
	}
	if req.Action != "KEEP_SOURCE" && req.Action != "TRASH_SOURCE" {
		return nil, fail(KindValidation, Detail{Field: "action", Reason: "must be KEEP_SOURCE or TRASH_SOURCE"})
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, retryableFailure()
	}
	defer tx.Rollback(ctx)
	m, f := lockMigration(ctx, tx, migID, userID)
	if f != nil {
		return nil, f
	}
	var existing string
	err = tx.QueryRow(ctx, `SELECT action FROM migration_approvals WHERE migration_id=$1`, migID).Scan(&existing)
	if err == nil {
		return nil, fail(KindStateConflict, Detail{Reason: "cleanup approval already recorded: " + existing})
	}
	if err != nil && err != pgx.ErrNoRows {
		return nil, retryableFailure()
	}
	eligibleState := m.Status == "AWAITING_APPROVAL" || m.Status == "COMPLETED" || m.Status == "PARTIALLY_COMPLETED"
	if !eligibleState {
		return nil, m.conflict(fmt.Sprintf("migration is %s; cleanup approval requires a finished or awaiting-approval migration", m.reported()))
	}

	items, f2 := s.loadScopeItems(ctx, tx, migID)
	if f2 != nil {
		return nil, f2
	}
	roots, eligible, notVerified := computeScope(items)
	if req.Action == "TRASH_SOURCE" && len(eligible) == 0 {
		return nil, fail(KindUnprocessable, Detail{Reason: "no eligible verified items to trash"})
	}
	scopeJSON, _ := json.Marshal(map[string]any{
		"rootItemIds":     roots,
		"eligibleItemIds": eligible,
		"evaluatedAt":     time.Now().UTC().Format(time.RFC3339),
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO migration_approvals(migration_id, user_id, action, scope)
		VALUES($1,$2,$3,$4::jsonb)`, migID, userID, req.Action, string(scopeJSON)); err != nil {
		return nil, retryableFailure()
	}
	// Scope items that cannot be cleaned are recorded SKIPPED/NOT_VERIFIED
	// so reports show the reason instead of eternal NOT_STARTED.
	if len(notVerified) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET cleanup_status='SKIPPED', cleanup_skip_reason='NOT_VERIFIED', updated_at=now()
			WHERE migration_id=$1 AND id = ANY($2::uuid[]) AND cleanup_status='NOT_STARTED'`, migID, notVerified); err != nil {
			return nil, retryableFailure()
		}
	}
	cleanupStatus := "NOT_STARTED"
	if req.Action == "TRASH_SOURCE" {
		cleanupStatus = "QUEUED"
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET current_phase='SOURCE_CLEANUP', status='CLEANING_UP',
				completed_at=NULL, updated_at=now()
			WHERE id=$1`, migID); err != nil {
			return nil, retryableFailure()
		}
	}
	if err := auditTx(ctx, tx, userID, migID, "user:"+userID, "migration.approval_recorded",
		map[string]any{"action": req.Action, "eligible": len(eligible)}); err != nil {
		return nil, retryableFailure()
	}
	if req.Action == "TRASH_SOURCE" {
		if err := wakeupTx(ctx, tx, migID); err != nil {
			return nil, retryableFailure()
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, retryableFailure()
	}
	return &ApprovalResult{MigrationID: migID, ApprovalStatus: "RECORDED", CleanupStatus: cleanupStatus}, nil
}
