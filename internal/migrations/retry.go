package migrations

import (
	"context"
	"fmt"
)

// Manual retry (FR14 §3.4 / FR16 §3.3): resets exactly the selected (or all)
// eligible failed units — dependency-checked, never a blanket reset.
// Verified items are never reset; blocked descendants only reset when
// their parent folder is also being retried (or already verified), and on
// parent verification the folder coordinator auto-unblocks the rest.

type retryMapping struct {
	SourceFolderID string
	SourceParentID string
	Status         string
}

type retryTask struct {
	ID             string
	SourceFolderID string
	Status         string
}

func (s *Service) Retry(ctx context.Context, userID, migID string, req *RetryRequest) (*ControlResult, *Failure) {
	if !req.RetryAllEligible && len(req.ItemIDs) == 0 {
		return nil, fail(KindValidation, Detail{Field: "itemIds", Reason: "itemIds or retryAllEligible is required"})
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
	if m.Status == "COMPLETED" || m.Status == "CANCELLED" {
		return nil, m.conflict(fmt.Sprintf("migration is %s and cannot be retried", m.reported()))
	}

	items, f2 := s.loadScopeItems(ctx, tx, migID)
	if f2 != nil {
		return nil, f2
	}
	// Load folder mappings + scan tasks.
	mrows, err := tx.Query(ctx, `
		SELECT source_folder_id, source_parent_folder_id, status
		FROM migration_folder_mappings WHERE migration_id=$1`, migID)
	if err != nil {
		return nil, retryableFailure()
	}
	var mappings []retryMapping
	mappingBySource := map[string]retryMapping{}
	for mrows.Next() {
		var mp retryMapping
		if err := mrows.Scan(&mp.SourceFolderID, &mp.SourceParentID, &mp.Status); err != nil {
			mrows.Close()
			return nil, retryableFailure()
		}
		mappings = append(mappings, mp)
		mappingBySource[mp.SourceFolderID] = mp
	}
	mrows.Close()
	if err := mrows.Err(); err != nil {
		return nil, retryableFailure()
	}
	trows, err := tx.Query(ctx, `
		SELECT id::text, source_folder_id, status FROM migration_scan_tasks WHERE migration_id=$1`, migID)
	if err != nil {
		return nil, retryableFailure()
	}
	var tasks []retryTask
	for trows.Next() {
		var t retryTask
		if err := trows.Scan(&t.ID, &t.SourceFolderID, &t.Status); err != nil {
			trows.Close()
			return nil, retryableFailure()
		}
		tasks = append(tasks, t)
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return nil, retryableFailure()
	}
	var approvalAction string
	_ = tx.QueryRow(ctx, `SELECT action FROM migration_approvals WHERE migration_id=$1`, migID).Scan(&approvalAction)
	trashApproved := approvalAction == "TRASH_SOURCE"

	byID := map[string]scopeItem{}
	itemBySource := map[string]scopeItem{}
	for _, it := range items {
		byID[it.ID] = it
		itemBySource[it.SourceEntryID] = it
	}
	selected := map[string]bool{}
	for _, id := range req.ItemIDs {
		selected[id] = true
	}
	chosen := func(it scopeItem) bool { return req.RetryAllEligible || selected[it.ID] }

	// Folder resets seed: FAILED_PERMANENT mappings whose folder item is
	// selected (or all). Blocked mappings join when dependents are included
	// and their parent is resetting or already verified.
	folderReset := map[string]bool{}
	for _, mp := range mappings {
		if mp.Status != "FAILED_PERMANENT" {
			continue
		}
		if req.RetryAllEligible {
			folderReset[mp.SourceFolderID] = true
		} else if it, ok := itemBySource[mp.SourceFolderID]; ok && selected[it.ID] {
			folderReset[mp.SourceFolderID] = true
		}
	}
	if req.IncludeBlockedDependents {
		for changed := true; changed; {
			changed = false
			for _, mp := range mappings {
				if mp.Status != "BLOCKED" || folderReset[mp.SourceFolderID] {
					continue
				}
				parent := mappingBySource[mp.SourceParentID]
				if folderReset[mp.SourceParentID] || parent.Status == "VERIFIED" || mappingBySource[mp.SourceParentID].SourceFolderID == "" {
					folderReset[mp.SourceFolderID] = true
					changed = true
				}
			}
		}
	}

	var copyResets, verifyResets, cleanupResets []string
	var ineligible []Detail
	for _, it := range items {
		kind := ""
		reason := ""
		switch {
		case it.EntryType == "FOLDER" && folderReset[it.SourceEntryID]:
			kind = "copy"
		case it.CopyStatus == "FAILED_PERMANENT" && it.EntryType == "FILE":
			kind = "copy"
		case it.VerificationStatus == "FAILED":
			kind = "verify"
		case it.CleanupStatus == "FAILED" && trashApproved:
			kind = "cleanup"
		case it.CopyStatus == "BLOCKED":
			parent := mappingBySource[it.SourceParentID]
			if req.IncludeBlockedDependents && (folderReset[it.SourceParentID] || parent.Status == "VERIFIED" || parent.SourceFolderID == "") {
				kind = "copy"
			} else {
				reason = fmt.Sprintf("blocked by parent folder %s; retry the parent folder first (with includeBlockedDependents to include this item)", it.SourceParentID)
			}
		case it.VerificationStatus == "VERIFIED":
			reason = "already verified; verified items are never reset"
		default:
			reason = "not in a failed state"
		}
		if kind == "" {
			if selected[it.ID] {
				ineligible = append(ineligible, Detail{ItemID: it.ID, Reason: reason})
			}
			continue
		}
		if !chosen(it) {
			continue
		}
		switch kind {
		case "copy":
			copyResets = append(copyResets, it.ID)
		case "verify":
			verifyResets = append(verifyResets, it.ID)
		case "cleanup":
			cleanupResets = append(cleanupResets, it.ID)
		}
	}
	for _, id := range req.ItemIDs {
		if _, ok := byID[id]; !ok {
			ineligible = append(ineligible, Detail{ItemID: id, Reason: "unknown item in this migration"})
		}
	}
	if len(ineligible) > 0 {
		return nil, fail(KindStateConflict, ineligible...)
	}

	var taskResets []string
	for _, t := range tasks {
		if t.Status != "FAILED" {
			continue
		}
		if req.RetryAllEligible {
			taskResets = append(taskResets, t.ID)
		} else if it, ok := itemBySource[t.SourceFolderID]; ok && selected[it.ID] {
			taskResets = append(taskResets, t.ID)
		}
	}
	var folderResetList []string
	for src := range folderReset {
		folderResetList = append(folderResetList, src)
	}
	scheduled := len(copyResets) + len(verifyResets) + len(cleanupResets) + len(folderResetList) + len(taskResets)
	if scheduled == 0 {
		return nil, m.conflict("no eligible units to retry")
	}

	// Apply resets.
	if len(copyResets) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET copy_status='PENDING', verification_status='PENDING',
				verification_method=NULL, verified_at=NULL, destination_entry_id=NULL,
				actual_destination_parent_id=NULL, remote_operation_started_at=NULL,
				attempt_count=0, next_retry_at=NULL, last_error_code=NULL, last_error_message=NULL,
				last_error_retryable=NULL, locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE migration_id=$1 AND id = ANY($2::uuid[])`, migID, copyResets); err != nil {
			return nil, retryableFailure()
		}
	}
	if len(verifyResets) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET verification_status='PENDING', verification_method=NULL,
				verified_at=NULL, attempt_count=0, next_retry_at=NULL,
				last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
				locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE migration_id=$1 AND id = ANY($2::uuid[]) AND verification_status='FAILED'`, migID, verifyResets); err != nil {
			return nil, retryableFailure()
		}
	}
	if len(cleanupResets) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET cleanup_status='PENDING', attempt_count=0, next_retry_at=NULL,
				last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
				locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE migration_id=$1 AND id = ANY($2::uuid[]) AND cleanup_status='FAILED'`, migID, cleanupResets); err != nil {
			return nil, retryableFailure()
		}
	}
	if len(folderResetList) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_folder_mappings SET status='PENDING', destination_folder_id=NULL,
				remote_operation_started_at=NULL, verified_at=NULL, attempt_count=0, next_retry_at=NULL,
				last_error_code=NULL, last_error_message=NULL, locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE migration_id=$1 AND source_folder_id = ANY($2::text[])`, migID, folderResetList); err != nil {
			return nil, retryableFailure()
		}
		// Children of a re-created folder get fresh expected parents when
		// the parent re-verifies — clear stale pointers now (FR14 §3.4).
		if _, err := tx.Exec(ctx, `
			UPDATE migration_folder_mappings SET expected_destination_parent_id=NULL, updated_at=now()
			WHERE migration_id=$1 AND source_parent_folder_id = ANY($2::text[]) AND status='PENDING'`,
			migID, folderResetList); err != nil {
			return nil, retryableFailure()
		}
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET expected_destination_parent_id=NULL, updated_at=now()
			WHERE migration_id=$1 AND source_parent_id = ANY($2::text[]) AND copy_status='PENDING'`,
			migID, folderResetList); err != nil {
			return nil, retryableFailure()
		}
	}
	if len(taskResets) > 0 {
		// Resume from the last committed page checkpoint (FR6 §3.4):
		// page_token is deliberately NOT reset here.
		if _, err := tx.Exec(ctx, `
			UPDATE migration_scan_tasks SET status='PENDING', attempt_count=0, next_retry_at=NULL,
				last_error_code=NULL, last_error_message=NULL, locked_by=NULL, locked_until=NULL, updated_at=now()
			WHERE migration_id=$1 AND id = ANY($2::uuid[])`, migID, taskResets); err != nil {
			return nil, retryableFailure()
		}
	}

	newPhase := m.Phase
	switch {
	case len(taskResets) > 0:
		newPhase = "SCAN"
	case len(folderResetList) > 0:
		newPhase = "FOLDER_CREATE"
	case len(copyResets) > 0:
		newPhase = "FILE_COPY"
	case len(verifyResets) > 0:
		newPhase = "FILE_VERIFY"
	case len(cleanupResets) > 0:
		newPhase = "SOURCE_CLEANUP"
	}
	scanStatus := m.ScanStatus
	if len(taskResets) > 0 {
		scanStatus = "RUNNING"
	}
	newStatus := statusForPhase(newPhase, scanStatus)
	if m.PausedAt != nil {
		newStatus = "PAUSED" // stays parked; phase advance applies on resume
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET current_phase=$2, scan_status=$3, status=$4, completed_at=NULL, updated_at=now()
		WHERE id=$1`, migID, newPhase, scanStatus, newStatus); err != nil {
		return nil, retryableFailure()
	}
	if err := auditTx(ctx, tx, userID, migID, "user:"+userID, "migration.manual_retry",
		map[string]any{"scheduledItems": scheduled}); err != nil {
		return nil, retryableFailure()
	}
	if err := wakeupTx(ctx, tx, migID); err != nil {
		return nil, retryableFailure()
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, retryableFailure()
	}
	reported := newStatus
	if m.CancelAt != nil {
		reported = "CANCEL_REQUESTED"
	}
	return &ControlResult{MigrationID: migID, Status: reported, ScheduledItems: scheduled}, nil
}
