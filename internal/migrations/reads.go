package migrations

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// FR16 read model: pure PostgreSQL reads (no Google calls), ownership
// scoped, progress derived from manifest rows at read time — never trusting
// denormalised counters over the rows (§3.2).

type ListFilter struct {
	Status   string
	From, To *time.Time
	Page     int
	PageSize int
}

type MigrationSummary struct {
	ID                   string    `json:"id"`
	Status               string    `json:"status"`
	CurrentPhase         string    `json:"currentPhase"`
	FolderStructure      string    `json:"folderStructure"`
	SourceAccountID      string    `json:"sourceAccountId"`
	DestinationAccountID string    `json:"destinationAccountId"`
	SourceEmail          string    `json:"sourceEmail"`
	DestinationEmail     string    `json:"destinationEmail"`
	TotalItems           int64     `json:"totalItems"`
	TotalFiles           int64     `json:"totalFiles"`
	TotalFolders         int64     `json:"totalFolders"`
	VerifiedFiles        int64     `json:"verifiedFiles"`
	VerifiedFolders      int64     `json:"verifiedFolders"`
	FailedItems          int64     `json:"failedItems"`
	CreatedAt            time.Time `json:"createdAt"`
}

var terminalStatuses = map[string]bool{
	"COMPLETED": true, "PARTIALLY_COMPLETED": true, "FAILED": true, "CANCELLED": true,
}

// reportedStatus derives the honest display status (§3.3/E3): a job with a
// pending cancel reads CANCEL_REQUESTED until the coordinator finalises it.
func reportedStatus(stored string, cancelRequestedAt *time.Time) string {
	if cancelRequestedAt != nil && !terminalStatuses[stored] {
		return "CANCEL_REQUESTED"
	}
	return stored
}

const progressCountSQL = `
	(SELECT count(*) FROM migration_items i WHERE i.migration_id = %s
		AND i.entry_type IN ('FILE','FOLDER') AND i.copy_status <> 'SKIPPED'),
	(SELECT count(*) FROM migration_items i WHERE i.migration_id = %s
		AND i.entry_type='FILE' AND i.verification_status='VERIFIED'),
	(SELECT count(*) FROM migration_items i WHERE i.migration_id = %s
		AND i.entry_type='FOLDER' AND i.verification_status='VERIFIED'),
	(SELECT count(*) FROM migration_items i WHERE i.migration_id = %s
		AND i.entry_type IN ('FILE','FOLDER')
		AND (i.copy_status='FAILED_PERMANENT' OR i.verification_status='FAILED'))`

func (s *Service) List(ctx context.Context, userID string, f ListFilter) ([]MigrationSummary, int64, *Failure) {
	where := `m.user_id=$1`
	args := []any{userID}
	if f.Status == "CANCEL_REQUESTED" {
		where += ` AND m.cancel_requested_at IS NOT NULL AND m.status NOT IN ('COMPLETED','PARTIALLY_COMPLETED','FAILED','CANCELLED')`
	} else if f.Status != "" {
		where += ` AND m.status=$` + itoa(len(args)+1) + ` AND m.cancel_requested_at IS NULL`
		args = append(args, f.Status)
	}
	if f.From != nil {
		where += ` AND m.created_at >= $` + itoa(len(args)+1)
		args = append(args, *f.From)
	}
	if f.To != nil {
		where += ` AND m.created_at <= $` + itoa(len(args)+1)
		args = append(args, *f.To)
	}
	var total int64
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM migrations m WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, retryableFailure()
	}
	// Row-derived counts (never trusted counters, §3.2).
	q := `
		SELECT m.id::text, m.status, m.current_phase, m.folder_structure, m.cancel_requested_at, m.created_at,
			m.source_account_id::text, m.destination_account_id::text,
			COALESCE(sa.email,''), COALESCE(da.email,''),
			(SELECT count(*) FROM migration_items i WHERE i.migration_id = m.id AND i.entry_type='FILE' AND i.copy_status <> 'SKIPPED'),
			(SELECT count(*) FROM migration_items i WHERE i.migration_id = m.id AND i.entry_type='FOLDER' AND i.copy_status <> 'SKIPPED'),
		` + sprintfCounts("m.id") + `
		FROM migrations m
		LEFT JOIN connected_accounts sa ON sa.id = m.source_account_id
		LEFT JOIN connected_accounts da ON da.id = m.destination_account_id
		WHERE ` + where + `
		ORDER BY m.created_at DESC LIMIT $` + itoa(len(args)+1) + ` OFFSET $` + itoa(len(args)+2)
	args = append(args, f.PageSize, (f.Page-1)*f.PageSize)
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, retryableFailure()
	}
	defer rows.Close()
	out := []MigrationSummary{}
	for rows.Next() {
		var sum MigrationSummary
		var cancelAt *time.Time
		if err := rows.Scan(&sum.ID, &sum.Status, &sum.CurrentPhase, &sum.FolderStructure,
			&cancelAt, &sum.CreatedAt, &sum.SourceAccountID, &sum.DestinationAccountID,
			&sum.SourceEmail, &sum.DestinationEmail, &sum.TotalFiles, &sum.TotalFolders,
			&sum.TotalItems, &sum.VerifiedFiles,
			&sum.VerifiedFolders, &sum.FailedItems); err != nil {
			return nil, 0, retryableFailure()
		}
		sum.Status = reportedStatus(sum.Status, cancelAt)
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, retryableFailure()
	}
	return out, total, nil
}

func sprintfCounts(idExpr string) string {
	return strings.ReplaceAll(progressCountSQL, "%s", idExpr)
}

func itoa(n int) string { return strconv.Itoa(n) }

// --- detail -------------------------------------------------------------------

type Progress struct {
	ScanComplete    bool  `json:"scanComplete"`
	TotalItems      int64 `json:"totalItems"`
	TotalFiles      int64 `json:"totalFiles"`
	TotalFolders    int64 `json:"totalFolders"`
	VerifiedFiles   int64 `json:"verifiedFiles"`
	VerifiedFolders int64 `json:"verifiedFolders"`
	FailedItems     int64 `json:"failedItems"`
	BlockedItems    int64 `json:"blockedItems"`
	PendingItems    int64 `json:"pendingItems"`
}

type CleanupState struct {
	Intent        string  `json:"intent"`
	Action        *string `json:"action"`
	CleanupStatus string  `json:"cleanupStatus"`
	Trashed       int64   `json:"trashed"`
	Skipped       int64   `json:"skipped"`
	Failed        int64   `json:"failed"`
}

type MigrationDetail struct {
	ID                   string          `json:"id"`
	Status               string          `json:"status"`
	CurrentPhase         string          `json:"currentPhase"`
	ScanStatus           string          `json:"scanStatus"`
	FolderStructure      string          `json:"folderStructure"`
	SourceAccountID      string          `json:"sourceAccountId"`
	DestinationAccountID string          `json:"destinationAccountId"`
	DestinationFolderID  string          `json:"destinationFolderId"`
	SourceEmail          string          `json:"sourceEmail"`
	DestinationEmail     string          `json:"destinationEmail"`
	Progress             Progress        `json:"progress"`
	Warnings             json.RawMessage `json:"warnings"`
	Cleanup              CleanupState    `json:"cleanup"`
	CreatedAt            time.Time       `json:"createdAt"`
	StartedAt            *time.Time      `json:"startedAt"`
	CompletedAt          *time.Time      `json:"completedAt"`
}

func (s *Service) loadOwned(ctx context.Context, userID, migID string) (storedStatus, phase, scanStatus string, cancelAt *time.Time, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT status, current_phase, scan_status, cancel_requested_at FROM migrations
		WHERE id=$1 AND user_id=$2`, migID, userID).Scan(&storedStatus, &phase, &scanStatus, &cancelAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", nil, ErrNotFoundSentinel
	}
	return storedStatus, phase, scanStatus, cancelAt, err
}

// ErrNotFoundSentinel is returned by internal loaders; handlers map via Failure.
var ErrNotFoundSentinel = errors.New("migration not found")

func notFoundFailure() *Failure {
	return fail(KindNotFound, Detail{Reason: "migration not found"})
}

func (s *Service) Detail(ctx context.Context, userID, migID string) (*MigrationDetail, *Failure) {
	var d MigrationDetail
	var storedStatus string
	var cancelAt *time.Time
	var intent string
	err := s.Pool.QueryRow(ctx, `
		SELECT m.id::text, m.status, m.current_phase, m.scan_status, m.folder_structure,
		       m.source_account_id::text, m.destination_account_id::text, m.destination_folder_id,
		       COALESCE(sa.email,''), COALESCE(da.email,''),
		       COALESCE(m.options->>'sourceCleanup','KEEP_SOURCE'),
		       m.preflight_warnings, m.created_at, m.started_at, m.completed_at, m.cancel_requested_at
		FROM migrations m
		JOIN connected_accounts sa ON sa.id = m.source_account_id
		JOIN connected_accounts da ON da.id = m.destination_account_id
		WHERE m.id=$1 AND m.user_id=$2`, migID, userID).
		Scan(&d.ID, &storedStatus, &d.CurrentPhase, &d.ScanStatus, &d.FolderStructure,
			&d.SourceAccountID, &d.DestinationAccountID, &d.DestinationFolderID,
			&d.SourceEmail, &d.DestinationEmail, &intent, &d.Warnings,
			&d.CreatedAt, &d.StartedAt, &d.CompletedAt, &cancelAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFoundFailure()
	}
	if err != nil {
		return nil, retryableFailure()
	}
	d.Status = reportedStatus(storedStatus, cancelAt)
	d.Progress.ScanComplete = d.ScanStatus == "COMPLETED"

	// Progress from manifest rows (§3.2).
	err = s.Pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE entry_type IN ('FILE','FOLDER') AND copy_status <> 'SKIPPED'),
			count(*) FILTER (WHERE entry_type='FILE' AND copy_status <> 'SKIPPED'),
			count(*) FILTER (WHERE entry_type='FOLDER' AND copy_status <> 'SKIPPED'),
			count(*) FILTER (WHERE entry_type='FILE' AND verification_status='VERIFIED'),
			count(*) FILTER (WHERE entry_type='FOLDER' AND verification_status='VERIFIED'),
			count(*) FILTER (WHERE entry_type IN ('FILE','FOLDER')
				AND (copy_status='FAILED_PERMANENT' OR verification_status='FAILED')),
			count(*) FILTER (WHERE copy_status='BLOCKED')
		FROM migration_items WHERE migration_id=$1`, migID).
		Scan(&d.Progress.TotalItems, &d.Progress.TotalFiles, &d.Progress.TotalFolders,
			&d.Progress.VerifiedFiles, &d.Progress.VerifiedFolders,
			&d.Progress.FailedItems, &d.Progress.BlockedItems)
	if err != nil {
		return nil, retryableFailure()
	}
	pending := d.Progress.TotalItems - d.Progress.VerifiedFiles - d.Progress.VerifiedFolders -
		d.Progress.FailedItems - d.Progress.BlockedItems
	if pending < 0 {
		pending = 0
	}
	d.Progress.PendingItems = pending

	// Cleanup state (FR15): intent + recorded approval + live counts.
	d.Cleanup.Intent = intent
	var action *string
	if err := s.Pool.QueryRow(ctx, `
		SELECT action FROM migration_approvals WHERE migration_id=$1`, migID).Scan(&action); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, retryableFailure()
	}
	d.Cleanup.Action = action
	_ = s.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE cleanup_status='COMPLETED'),
		       count(*) FILTER (WHERE cleanup_status='SKIPPED'),
		       count(*) FILTER (WHERE cleanup_status='FAILED')
		FROM migration_items WHERE migration_id=$1`, migID).
		Scan(&d.Cleanup.Trashed, &d.Cleanup.Skipped, &d.Cleanup.Failed)
	d.Cleanup.CleanupStatus = "NOT_STARTED"
	if action != nil && *action == "TRASH_SOURCE" {
		if d.CurrentPhase == "SOURCE_CLEANUP" {
			d.Cleanup.CleanupStatus = "QUEUED"
		} else if d.Cleanup.Trashed+d.Cleanup.Skipped+d.Cleanup.Failed > 0 {
			d.Cleanup.CleanupStatus = "COMPLETED"
		} else {
			d.Cleanup.CleanupStatus = "QUEUED"
		}
	}
	if len(d.Warnings) == 0 {
		d.Warnings = json.RawMessage("[]")
	}
	return &d, nil
}

// --- items --------------------------------------------------------------------

type ItemFilter struct {
	EntryType          string
	CopyStatus         string
	VerificationStatus string
	Q                  string
	Page, PageSize     int
}

type ItemError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ItemRow struct {
	ID                 string     `json:"id"`
	SourceEntryID      string     `json:"sourceEntryId"`
	Name               string     `json:"name"`
	Type               string     `json:"type"`
	SelectionType      string     `json:"selectionType"`
	CopyStatus         string     `json:"copyStatus"`
	VerificationStatus string     `json:"verificationStatus"`
	CleanupStatus      string     `json:"cleanupStatus"`
	DestinationEntryID *string    `json:"destinationEntryId"`
	AttemptCount       int        `json:"attemptCount"`
	NextRetryAt        *time.Time `json:"nextRetryAt"`
	LastError          *ItemError `json:"lastError"`
}

func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (s *Service) Items(ctx context.Context, userID, migID string, f ItemFilter) ([]ItemRow, int64, *Failure) {
	if _, _, _, _, err := s.loadOwned(ctx, userID, migID); err != nil {
		if errors.Is(err, ErrNotFoundSentinel) {
			return nil, 0, notFoundFailure()
		}
		return nil, 0, retryableFailure()
	}
	where := `migration_id=$1`
	args := []any{migID}
	add := func(cond, val string) {
		if val != "" {
			where += ` AND ` + cond + `=$` + itoa(len(args)+1)
			args = append(args, val)
		}
	}
	add("entry_type", f.EntryType)
	add("copy_status", f.CopyStatus)
	add("verification_status", f.VerificationStatus)
	if f.Q != "" {
		where += ` AND name ILIKE $` + itoa(len(args)+1) + ` ESCAPE '\'`
		args = append(args, "%"+likeEscape(f.Q)+"%")
	}
	var total int64
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM migration_items WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, retryableFailure()
	}
	q := `
		SELECT id::text, source_entry_id, name, entry_type, selection_type, copy_status,
		       verification_status, cleanup_status, destination_entry_id, attempt_count,
		       next_retry_at, last_error_code, last_error_message
		FROM migration_items WHERE ` + where + `
		ORDER BY depth, created_at, id
		LIMIT $` + itoa(len(args)+1) + ` OFFSET $` + itoa(len(args)+2)
	args = append(args, f.PageSize, (f.Page-1)*f.PageSize)
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, retryableFailure()
	}
	defer rows.Close()
	out := []ItemRow{}
	for rows.Next() {
		var it ItemRow
		var errCode, errMsg *string
		if err := rows.Scan(&it.ID, &it.SourceEntryID, &it.Name, &it.Type, &it.SelectionType,
			&it.CopyStatus, &it.VerificationStatus, &it.CleanupStatus, &it.DestinationEntryID,
			&it.AttemptCount, &it.NextRetryAt, &errCode, &errMsg); err != nil {
			return nil, 0, retryableFailure()
		}
		if errCode != nil {
			msg := ""
			if errMsg != nil {
				msg = *errMsg
			}
			it.LastError = &ItemError{Code: *errCode, Message: msg}
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, retryableFailure()
	}
	return out, total, nil
}

// --- audit --------------------------------------------------------------------

type AuditRow struct {
	ID        string          `json:"id"`
	Actor     string          `json:"actor"`
	Action    string          `json:"action"`
	Details   json.RawMessage `json:"details"`
	CreatedAt time.Time       `json:"createdAt"`
}

func (s *Service) Audit(ctx context.Context, userID, migID, actionPrefix string, page, pageSize int) ([]AuditRow, int64, *Failure) {
	if _, _, _, _, err := s.loadOwned(ctx, userID, migID); err != nil {
		if errors.Is(err, ErrNotFoundSentinel) {
			return nil, 0, notFoundFailure()
		}
		return nil, 0, retryableFailure()
	}
	where := `migration_id=$1`
	args := []any{migID}
	if actionPrefix != "" {
		where += ` AND action LIKE $` + itoa(len(args)+1) + ` ESCAPE '\'`
		args = append(args, likeEscape(actionPrefix)+"%")
	}
	var total int64
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, retryableFailure()
	}
	q := `
		SELECT id::text, actor, action, details, created_at FROM audit_logs WHERE ` + where + `
		ORDER BY created_at DESC, id DESC
		LIMIT $` + itoa(len(args)+1) + ` OFFSET $` + itoa(len(args)+2)
	args = append(args, pageSize, (page-1)*pageSize)
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, retryableFailure()
	}
	defer rows.Close()
	out := []AuditRow{}
	for rows.Next() {
		var r AuditRow
		if err := rows.Scan(&r.ID, &r.Actor, &r.Action, &r.Details, &r.CreatedAt); err != nil {
			return nil, 0, retryableFailure()
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, retryableFailure()
	}
	return out, total, nil
}
