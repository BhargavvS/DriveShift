package folderproc

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/audit"
	"driveshift/internal/classify"
)

// verifyFolder checks a destination folder response against the FR11 §3.3
// contract: id present, not trashed, name and folder MIME match the
// manifest, parents equal the expected parent (absent parents ≡ destination
// root, FR7 normalisation), and our recovery markers match.
func verifyFolder(f *googledrive.File, wantName, expectedParent, destRootID, migrationID, sourceFolderID string) (bool, string) {
	if f == nil || f.ID == "" {
		return false, "destination folder has no ID"
	}
	if f.Trashed {
		return false, "destination folder is trashed"
	}
	if f.Name != wantName {
		return false, fmt.Sprintf("name %q does not match manifest %q", f.Name, wantName)
	}
	if f.MimeType != googledrive.FolderMimeType {
		return false, fmt.Sprintf("mimeType %q is not a folder", f.MimeType)
	}
	if !parentsMatch(f.Parents, expectedParent, destRootID) {
		return false, "parents do not match the expected destination parent"
	}
	if f.AppProperties[googledrive.MarkerMigrationID] != migrationID ||
		f.AppProperties[googledrive.MarkerSourceFolderID] != sourceFolderID {
		return false, "appProperties markers do not match this mapping"
	}
	return true, ""
}

// parentsMatch normalises the absent-parents ≡ destination-root convention.
func parentsMatch(parents []string, expectedParent, destRootID string) bool {
	if len(parents) == 0 {
		return expectedParent == destRootID
	}
	return len(parents) == 1 && parents[0] == expectedParent
}

func (p *Processor) createOne(ctx context.Context, migrationID string) (bool, error) {
	cm, err := p.claimCreate(ctx, migrationID)
	if err != nil || cm == nil {
		return false, err
	}
	tok, err := p.destToken(ctx, cm)
	if err != nil {
		return true, p.releaseRetry(ctx, cm, "ACCOUNT_REAUTH_REQUIRED", "Destination token unavailable; create will retry.", false)
	}
	release, err := p.limiter().Acquire(ctx, cm.DestAccountID)
	if err != nil {
		return true, p.releaseRetry(ctx, cm, "UPSTREAM_UNAVAILABLE", "Per-account limiter wait interrupted.", false)
	}
	defer release()

	// Uncertain-outcome check (FR11 §3.2 step 1 / E1/E4/E5): a previous
	// attempt recorded remote_operation_started_at but stored no ID.
	if cm.RemoteStartedAt != nil && (cm.DestinationID == nil || *cm.DestinationID == "") {
		done, err := p.uncertainCheck(ctx, tok, cm)
		if err != nil {
			return true, err
		}
		if done {
			return true, nil
		}
		// fall through: search confirmed none after a wait cycle → create
	}

	// Record the remote operation start BEFORE the Google call (CAS), and
	// count the attempt — a crash after this line is exactly the uncertain
	// case the marker search reconciles.
	applied, err := p.outcomeCAS(ctx, cm, `
		UPDATE migration_folder_mappings
		SET remote_operation_started_at=now(), attempt_count=attempt_count+1, updated_at=now()
		WHERE `+casWhere)
	if err != nil {
		return true, err
	}
	if !applied {
		return true, nil // stale owner
	}
	cm.AttemptCount++

	hbDone := make(chan struct{})
	go p.heartbeat(ctx, cm, hbDone)
	created, gerr := p.Google.CreateFolder(ctx, tok, cm.FolderName, expectedParentArg(cm), map[string]string{
		googledrive.MarkerMigrationID:    cm.MigrationID,
		googledrive.MarkerSourceFolderID: cm.SourceFolderID,
	})
	close(hbDone)
	if gerr != nil {
		return true, p.classifyCreateErr(ctx, cm, gerr)
	}
	_, err = p.outcomeCAS(ctx, cm, `
		UPDATE migration_folder_mappings SET destination_folder_id=$4, status='CREATED',
			last_error_code=NULL, last_error_message=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE `+casWhere, created.ID)
	return true, err
}

// uncertainCheck performs the marker search. done=true means the step is
// finished (adopted / parked / failed); done=false means "confirmed none,
// proceed to create".
func (p *Processor) uncertainCheck(ctx context.Context, tok string, cm *claimedMapping) (bool, error) {
	hits, err := p.Google.SearchByAppProperties(ctx, tok, cm.MigrationID,
		googledrive.MarkerSourceFolderID, cm.SourceFolderID)
	if err != nil {
		return true, p.releaseRetryAfter(ctx, cm, "UPSTREAM_UNAVAILABLE", "Marker search failed; will re-check before any create.", true, 5)
	}
	switch classify.UncertainDecision(len(hits), cm.AttemptCount) {
	case classify.Adopt:
		if ok, reason := verifyFolder(&hits[0], cm.FolderName, strVal(cm.ExpectedParentID), cm.DestRootID, cm.MigrationID, cm.SourceFolderID); ok {
			applied, err := p.outcomeCAS(ctx, cm, `
				UPDATE migration_folder_mappings SET destination_folder_id=$4, status='CREATED',
					last_error_code=NULL, last_error_message=NULL,
					locked_by=NULL, locked_until=NULL, updated_at=now()
				WHERE `+casWhere, hits[0].ID)
			if applied {
				p.Metrics.Inc("driveshift_uncertain_reconciled_total", map[string]string{"outcome": "adopted"}, 1)
			}
			return true, err
		} else {
			return true, p.failPermanent(ctx, cm, "VERIFY_FAILED", "Adopted folder failed verification: "+reason)
		}
	case classify.RecheckWait:
		// E4: a just-timed-out create may be eventually-consistent in
		// search. Wait one cycle and search again before creating.
		return true, p.releaseRetryAfter(ctx, cm, "UNCERTAIN_RECHECK", "No marker match yet; re-checking before any create.", true, 5)
	case classify.ProceedCreate:
		return false, nil
	default: // Conflict
		return true, p.failPermanent(ctx, cm, "RECONCILIATION_CONFLICT",
			fmt.Sprintf("multiple destination folders carry this mapping's markers (%d)", len(hits)))
	}
}

func (p *Processor) classifyCreateErr(ctx context.Context, cm *claimedMapping, err error) error {
	switch classify.Classify(err) {
	case classify.Quota:
		return p.failPermanent(ctx, cm, "QUOTA_EXCEEDED", "Destination storage quota exceeded on folder create.")
	case classify.Permission:
		return p.failPermanent(ctx, cm, "PERMISSION_DENIED", "Google denied folder creation at the destination.")
	case classify.NotFound:
		return p.failPermanent(ctx, cm, "NOT_FOUND", "Expected destination parent no longer exists.")
	case classify.InvalidRequest:
		return p.failPermanent(ctx, cm, "INVALID_REQUEST", "Google rejected the folder create request as invalid.")
	case classify.AuthExpired:
		// Token refresh already happened in the credential service; park
		// without consuming an attempt (FR14 §3.1).
		return p.releaseRetryAfter(ctx, cm, "ACCOUNT_REAUTH_REQUIRED", "Destination token rejected; create will retry after reconnect.", false, p.delayFor(cm, err))
	default: // Transient / RateLimit
		code := "UPSTREAM_UNAVAILABLE"
		if classify.Classify(err) == classify.RateLimit {
			code = "RATE_LIMITED"
		}
		if backoffExhausted(cm) {
			return p.failPermanent(ctx, cm, code, "Folder create exhausted retries: "+err.Error())
		}
		return p.releaseRetryAfter(ctx, cm, code, "Transient Google error on folder create; will retry.", false, p.delayFor(cm, err))
	}
}

func (p *Processor) verifyOne(ctx context.Context, migrationID string) (bool, error) {
	cm, err := p.claimVerify(ctx, migrationID)
	if err != nil || cm == nil {
		return false, err
	}
	destID := strVal(cm.DestinationID)
	if destID == "" {
		// CREATED without a destination ID is corrupt state; fail closed.
		return true, p.failPermanent(ctx, cm, "VERIFY_FAILED", "Mapping is CREATED but has no destination folder ID.")
	}
	tok, err := p.destToken(ctx, cm)
	if err != nil {
		return true, p.releaseRetry(ctx, cm, "ACCOUNT_REAUTH_REQUIRED", "Destination token unavailable; verification will retry.", false)
	}
	release, err := p.limiter().Acquire(ctx, cm.DestAccountID)
	if err != nil {
		return true, p.releaseRetry(ctx, cm, "UPSTREAM_UNAVAILABLE", "Per-account limiter wait interrupted.", false)
	}
	defer release()

	f, gerr := p.Google.GetFileFields(ctx, tok, destID, verifyFieldsConst)
	if gerr != nil {
		switch classify.Classify(gerr) {
		case classify.NotFound:
			return true, p.failPermanent(ctx, cm, "NOT_FOUND", "Destination folder no longer exists.")
		case classify.Permission:
			return true, p.failPermanent(ctx, cm, "PERMISSION_DENIED", "Google denied access to the created folder.")
		case classify.InvalidRequest:
			return true, p.failPermanent(ctx, cm, "INVALID_REQUEST", "Google rejected the verification read as invalid.")
		case classify.AuthExpired:
			return true, p.releaseRetryAfter(ctx, cm, "ACCOUNT_REAUTH_REQUIRED", "Destination token rejected; verification will retry after reconnect.", false, p.delayFor(cm, gerr))
		case classify.RateLimit:
			return true, p.releaseRetryAfter(ctx, cm, "RATE_LIMITED", "Google rate-limited folder verification; will retry.", true, p.delayFor(cm, gerr))
		default:
			return true, p.releaseRetryAfter(ctx, cm, "UPSTREAM_UNAVAILABLE", "Transient Google error during folder verification; will retry.", true, p.delayFor(cm, gerr))
		}
	}
	if ok, reason := verifyFolder(f, cm.FolderName, strVal(cm.ExpectedParentID), cm.DestRootID, cm.MigrationID, cm.SourceFolderID); !ok {
		return true, p.failPermanent(ctx, cm, "VERIFY_FAILED", "Created folder failed verification: "+reason)
	}
	return true, p.markVerified(ctx, cm)
}

const verifyFieldsConst = "id,name,mimeType,parents,appProperties,trashed"

// markVerified CAS-transitions the mapping to VERIFIED and stamps its
// children's expected parents (FR11 §3.3): dependent mappings and manifest
// items whose source parent is this folder become resolvable now.
func (p *Processor) markVerified(ctx context.Context, cm *claimedMapping) error {
	destID := strVal(cm.DestinationID)
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `
		UPDATE migration_folder_mappings SET status='VERIFIED', verified_at=now(),
			last_error_code=NULL, last_error_message=NULL,
			locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE id=$1 AND lease_version=$2 AND locked_by=$3`, cm.ID, cm.LeaseVersion, p.WorkerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return nil // stale owner lost the race
	}
	// Auto-unblock direct dependents (FR14 §3.4): a manually retried folder
	// that now verifies releases its BLOCKED children back to claimable;
	// deeper descendants unblock when their own parent verifies in turn.
	if _, err := tx.Exec(ctx, `
		UPDATE migration_folder_mappings SET status='PENDING',
			last_error_code=NULL, last_error_message=NULL, locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE migration_id=$1 AND source_parent_folder_id=$2 AND status='BLOCKED'`,
		cm.MigrationID, cm.SourceFolderID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migration_items SET copy_status='PENDING',
			last_error_code=NULL, last_error_message=NULL, locked_by=NULL, locked_until=NULL, updated_at=now()
		WHERE migration_id=$1 AND source_parent_id=$2 AND copy_status='BLOCKED'`,
		cm.MigrationID, cm.SourceFolderID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migration_folder_mappings SET expected_destination_parent_id=$3, updated_at=now()
		WHERE migration_id=$1 AND source_parent_folder_id=$2 AND expected_destination_parent_id IS NULL`,
		cm.MigrationID, cm.SourceFolderID, destID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migration_items SET expected_destination_parent_id=$3, updated_at=now()
		WHERE migration_id=$1 AND source_parent_id=$2 AND expected_destination_parent_id IS NULL
		  AND copy_status='PENDING'`,
		cm.MigrationID, cm.SourceFolderID, destID); err != nil {
		return err
	}
	// Record the verdict on the folder manifest item itself (FR13 §3.3):
	// folders verify through this step; FR16 counts and FR15 eligibility
	// read the item row, not just the mapping.
	if _, err := tx.Exec(ctx, `
		UPDATE migration_items SET copy_status='COMPLETED',
			verification_status='VERIFIED', verification_method='METADATA', verified_at=now(),
			destination_entry_id=$3, actual_destination_parent_id=$4,
			last_error_code=NULL, last_error_message=NULL, last_error_retryable=NULL,
			updated_at=now()
		WHERE migration_id=$1 AND source_entry_id=$2 AND entry_type='FOLDER'`,
		cm.MigrationID, cm.SourceFolderID, destID, strVal(cm.ExpectedParentID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET verified_folders = verified_folders + 1, updated_at=now()
		WHERE id=$1`, cm.MigrationID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// --- coordinator (FR11 §3.4 barrier) -------------------------------------------

type mappingLite struct {
	SourceFolderID string
	SourceParentID string
	Status         string
}

type itemLite struct {
	SourceEntryID  string
	SourceParentID string
	EntryType      string
}

// blockedClosure computes the exact subtree blocked by permanently failed
// folders: mappings/items under a failed folder (transitively, via the
// manifest parent chain) can never be placed. Pure function over lite rows.
func blockedClosure(mappings []mappingLite, items []itemLite) (blockedMappings, blockedItems []string) {
	blockedFolders := map[string]bool{}
	for _, m := range mappings {
		if m.Status == "FAILED_PERMANENT" {
			blockedFolders[m.SourceFolderID] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for _, m := range mappings {
			if !blockedFolders[m.SourceFolderID] && blockedFolders[m.SourceParentID] {
				blockedFolders[m.SourceFolderID] = true
				changed = true
			}
		}
		for _, it := range items {
			if it.EntryType == "FOLDER" && !blockedFolders[it.SourceEntryID] && blockedFolders[it.SourceParentID] {
				blockedFolders[it.SourceEntryID] = true
				changed = true
			}
		}
	}
	for _, m := range mappings {
		if blockedFolders[m.SourceFolderID] && m.Status != "FAILED_PERMANENT" && m.Status != "VERIFIED" {
			blockedMappings = append(blockedMappings, m.SourceFolderID)
		}
	}
	for _, it := range items {
		if it.EntryType == "FILE" && blockedFolders[it.SourceParentID] {
			blockedItems = append(blockedItems, it.SourceEntryID)
		}
	}
	return blockedMappings, blockedItems
}

func (p *Processor) coordinate(ctx context.Context, migrationID string) (bool, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT id::text FROM migrations
		WHERE current_phase IN ('FOLDER_CREATE','FOLDER_VERIFY') AND status='IN_PROGRESS'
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
	if pausedAt != nil || cancelAt != nil || status != "IN_PROGRESS" ||
		(phase != "FOLDER_CREATE" && phase != "FOLDER_VERIFY") {
		return false, nil
	}
	var total, verified, failedPerm, claimable, leasedActive int
	err = tx.QueryRow(ctx, `
		SELECT count(*),
			count(*) FILTER (WHERE status='VERIFIED'),
			count(*) FILTER (WHERE status='FAILED_PERMANENT'),
			count(*) FILTER (WHERE status IN ('PENDING','RETRY_WAIT')
				AND expected_destination_parent_id IS NOT NULL
				AND (next_retry_at IS NULL OR next_retry_at <= now())
				AND (locked_until IS NULL OR locked_until < now())),
			count(*) FILTER (WHERE status IN ('CREATING','VERIFYING') AND locked_until >= now())
		FROM migration_folder_mappings WHERE migration_id=$1`, migID).
		Scan(&total, &verified, &failedPerm, &claimable, &leasedActive)
	if err != nil {
		return false, err
	}
	// CREATED mappings awaiting verification are claimable work too.
	var createdDue int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM migration_folder_mappings
		WHERE migration_id=$1 AND status='CREATED'
		  AND (locked_until IS NULL OR locked_until < now())`, migID).Scan(&createdDue); err != nil {
		return false, err
	}
	_ = verified

	transition := func() error {
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET current_phase='FILE_COPY', updated_at=now() WHERE id=$1`, migID); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]string{"migrationId": migID})
		_, err := tx.Exec(ctx, `
			INSERT INTO migration_outbox(aggregate_type, aggregate_id, event_type, payload)
			VALUES('migration',$1,'migration.work_requested',$2::jsonb)`, migID, string(payload))
		return err
	}

	if total == 0 || verified == total {
		// Barrier satisfied (incl. the vacuous loose-root-files case).
		if p.Audit != nil {
			mig := migID
			_ = audit.WriteTx(ctx, tx, audit.Entry{
				MigrationID: &mig, Actor: audit.SystemActor("folderproc"), Action: "folders.phase_completed",
				Details: map[string]any{"verified": verified, "failed": failedPerm, "blocked": 0},
			})
		}
		if err := transition(); err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}
	if claimable > 0 || createdDue > 0 || leasedActive > 0 {
		// Sub-phase reporting: once no create is immediately claimable but
		// verifications remain, surface FOLDER_VERIFY.
		if phase == "FOLDER_CREATE" && createdDue > 0 && claimable == 0 {
			if _, err := tx.Exec(ctx, `
				UPDATE migrations SET current_phase='FOLDER_VERIFY', updated_at=now() WHERE id=$1`, migID); err != nil {
				return false, err
			}
			return true, tx.Commit(ctx)
		}
		return false, nil
	}
	if failedPerm == 0 {
		return false, nil // only future retries / pending-expected remain: wait
	}
	// Terminal failure state: block exactly the failed subtrees, then open
	// the barrier for unaffected branches (FR11 §3.4 last paragraph).
	mappings, items, err := loadLite(ctx, tx, migID)
	if err != nil {
		return false, err
	}
	blockedMappings, blockedItems := blockedClosure(mappings, items)
	if len(blockedMappings) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_folder_mappings SET status='BLOCKED',
				last_error_code='BLOCKED_BY_PARENT_FAILURE',
				last_error_message='Parent folder failed permanently; this subtree is blocked.',
				locked_by=NULL, locked_until=NULL, updated_at=now()
			FROM unnest($2::text[]) AS b(src)
			WHERE migration_id=$1 AND source_folder_id=b.src
			  AND status IN ('PENDING','RETRY_WAIT')`, migID, blockedMappings); err != nil {
			return false, err
		}
	}
	if len(blockedItems) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET copy_status='BLOCKED',
				last_error_code='BLOCKED_BY_PARENT_FAILURE',
				last_error_message='Parent folder failed permanently; this file is blocked.',
				updated_at=now()
			FROM unnest($2::text[]) AS b(src)
			WHERE migration_id=$1 AND source_entry_id=b.src AND copy_status IN ('PENDING','RETRY_WAIT')`,
			migID, blockedItems); err != nil {
			return false, err
		}
	}
	// Blocked folder items (their mappings are BLOCKED above) so reports and
	// manual-retry eligibility see the folder item itself as blocked.
	if len(blockedMappings) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET copy_status='BLOCKED',
				last_error_code='BLOCKED_BY_PARENT_FAILURE',
				last_error_message='Parent folder failed permanently; this folder is blocked.',
				updated_at=now()
			FROM unnest($2::text[]) AS b(src)
			WHERE migration_id=$1 AND source_entry_id=b.src AND entry_type='FOLDER'
			  AND copy_status='PENDING'`, migID, blockedMappings); err != nil {
			return false, err
		}
	}
	if len(blockedItems) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE migrations SET blocked_items = (
				SELECT count(*) FROM migration_items WHERE migration_id=$1 AND copy_status='BLOCKED'),
				updated_at=now()
			WHERE id=$1`, migID); err != nil {
			return false, err
		}
	}
	if p.Audit != nil {
		mig := migID
		_ = audit.WriteTx(ctx, tx, audit.Entry{
			MigrationID: &mig, Actor: audit.SystemActor("folderproc"), Action: "folders.phase_completed",
			Details: map[string]any{"verified": verified, "failed": failedPerm,
				"blocked": len(blockedMappings) + len(blockedItems)},
		})
	}
	if err := transition(); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func loadLite(ctx context.Context, tx pgx.Tx, migID string) ([]mappingLite, []itemLite, error) {
	mrows, err := tx.Query(ctx, `
		SELECT source_folder_id, source_parent_folder_id, status
		FROM migration_folder_mappings WHERE migration_id=$1`, migID)
	if err != nil {
		return nil, nil, err
	}
	defer mrows.Close()
	var mappings []mappingLite
	for mrows.Next() {
		var m mappingLite
		if err := mrows.Scan(&m.SourceFolderID, &m.SourceParentID, &m.Status); err != nil {
			return nil, nil, err
		}
		mappings = append(mappings, m)
	}
	if err := mrows.Err(); err != nil {
		return nil, nil, err
	}
	irows, err := tx.Query(ctx, `
		SELECT source_entry_id, source_parent_id, entry_type
		FROM migration_items WHERE migration_id=$1`, migID)
	if err != nil {
		return nil, nil, err
	}
	defer irows.Close()
	var items []itemLite
	for irows.Next() {
		var it itemLite
		if err := irows.Scan(&it.SourceEntryID, &it.SourceParentID, &it.EntryType); err != nil {
			return nil, nil, err
		}
		items = append(items, it)
	}
	return mappings, items, irows.Err()
}
