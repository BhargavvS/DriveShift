package scanner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/classify"
)

// TokenEnsurer is the FR2 credential service seam (accounts.Service).
type TokenEnsurer interface {
	EnsureAccessToken(ctx context.Context, userID, accountID string) (string, error)
}

// Scanner is the FR6 BFS discovery worker. Step() performs one unit of work
// (seed one migration, process one scan-task page, or run one completion
// check) so the worker drain loop (FR10 §3.3 discipline, polling until the
// outbox/RabbitMQ consumer lands) can drive it idempotently: every Google
// page and its manifest rows + checkpoint commit in the same transaction.
type Scanner struct {
	Pool     *pgxpool.Pool
	Tokens   TokenEnsurer
	Google   *googledrive.Client
	WorkerID string

	// DestStorage, when set, supplies the FR3 snapshot of the destination
	// account for the FR9 §3.3 post-scan capacity preflight (advisory only).
	// Wired to accounts.Service.Storage in the worker binary.
	DestStorage func(ctx context.Context, userID, accountID string) (*accounts.StorageSnapshot, error)
}

// leaseDuration mirrors the FR10 claim protocol (30s leases). Scan tasks
// have no lease_version column in the schema, so outcome updates CAS on
// locked_by + status='RUNNING' instead — same stale-owner protection.
const leaseDuration = 30 * time.Second

func New(pool *pgxpool.Pool, tokens TokenEnsurer, google *googledrive.Client, workerID string) *Scanner {
	if workerID == "" {
		var b [8]byte
		if _, err := rand.Read(b[:]); err == nil {
			workerID = "worker-" + hex.EncodeToString(b[:])
		} else {
			workerID = "worker-unknown"
		}
	}
	return &Scanner{Pool: pool, Tokens: tokens, Google: google, WorkerID: workerID}
}

// Step does one unit of FR6 work for any migration. progressed=false
// means no claimable work right now (idle, waiting on retries, or nothing queued).
func (s *Scanner) Step(ctx context.Context) (bool, error) {
	return s.StepMigration(ctx, "")
}

// StepMigration does one unit of FR6 work scoped to one migration ("" =
// any), for the FR10 per-migration drain loop.
func (s *Scanner) StepMigration(ctx context.Context, migrationID string) (bool, error) {
	seeded, err := s.seedOne(ctx, migrationID)
	if err != nil {
		return false, err
	}
	if seeded {
		return true, nil
	}
	scanned, err := s.scanOnePage(ctx, migrationID)
	if err != nil {
		return false, err
	}
	if scanned {
		return true, nil
	}
	return s.completeScans(ctx, migrationID)
}

type dbExec interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// --- error classification -----------------------------------------------------

// httpStatus extracts a Google HTTP status from err, or 0 for transport errors.
func httpStatus(err error) int {
	var he *googledrive.HTTPError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

// isPermanentGoogleErr: 4xx outcomes that retrying cannot fix (FR14 owns the
// full taxonomy later). 429/5xx/network errors are transient.
func isPermanentGoogleErr(err error) bool {
	st := httpStatus(err)
	return st == 400 || st == 401 || st == 403 || st == 404
}

// retryDecision applies the bounded attempt budget (FR14 §3.2): exhausted
// → FAILED, otherwise RETRY_WAIT with the classify.Backoff delay (raised
// to any Retry-After hint). attemptCount is the stored pre-increment count.
func retryDecision(attemptCount, maxAttempts int, hint time.Duration) (status string, nextRetryAt *time.Time) {
	if attemptCount+1 >= maxAttempts {
		return "FAILED", nil
	}
	t := time.Now().UTC().Add(classify.Backoff(attemptCount+1, hint))
	return "RETRY_WAIT", &t
}

// --- seeding (FR6 §3.2) --------------------------------------------------------

type migrationRef struct {
	ID              string
	UserID          string
	SourceAccountID string
	FolderStructure string
}

func (s *Scanner) seedOne(ctx context.Context, migrationID string) (bool, error) {
	var mig migrationRef
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, user_id::text, source_account_id::text, folder_structure
		FROM migrations
		WHERE status='QUEUED' AND scan_status='PENDING' AND current_phase='SCAN'
		  AND cancel_requested_at IS NULL
		  AND ($1 = '' OR id::text = $1)
		ORDER BY created_at LIMIT 1`, migrationID).Scan(&mig.ID, &mig.UserID, &mig.SourceAccountID, &mig.FolderStructure)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	roots, err := s.loadSeedRoots(ctx, mig.ID)
	if err != nil {
		return false, err
	}
	tok, err := s.Tokens.EnsureAccessToken(ctx, mig.UserID, mig.SourceAccountID)
	if err != nil {
		return false, err // leave PENDING; reconnect/backoff resumes seeding
	}
	about, err := s.Google.About(ctx, tok)
	if err != nil {
		if isPermanentGoogleErr(err) {
			return true, s.failSeed(ctx, mig.ID, "SOURCE_UNAVAILABLE", "Could not resolve the source account root folder.")
		}
		return false, err
	}
	rootID := about.RootFolderID
	if rootID == "" {
		return true, s.failSeed(ctx, mig.ID, "SOURCE_ROOT_UNKNOWN", "Google did not report a source root folder.")
	}

	chains := map[string][]*metaFile{}
	if mig.FolderStructure == "PRESERVE" {
		for _, r := range roots {
			if r.EntryType != "FILE" {
				continue
			}
			chain, permanent, code, werr := s.walkAncestors(ctx, tok, r, rootID)
			if werr != nil {
				if permanent {
					return true, s.failSeed(ctx, mig.ID, code, "A selected file's folder path could not be resolved (deleted, inaccessible, or too deep).")
				}
				return false, werr
			}
			chains[r.ItemID] = chain
		}
	}

	plan := planSeed(roots, chains, rootID, mig.FolderStructure, randomIDGen())
	return true, s.commitSeed(ctx, mig, roots, plan, rootID)
}

func (s *Scanner) loadSeedRoots(ctx context.Context, migrationID string) ([]seedRootRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, source_entry_id, source_parent_id, entry_type
		FROM migration_items
		WHERE migration_id=$1 AND selection_type='SELECTED'
		ORDER BY created_at, id`, migrationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []seedRootRow
	for rows.Next() {
		var r seedRootRow
		if err := rows.Scan(&r.ItemID, &r.SourceID, &r.SourceParentID, &r.EntryType); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// walkAncestors collects a selected file's folder chain root-first by
// following parents[0] until the source root (FR6 §3.2). A broken chain
// (deleted/inaccessible/non-folder ancestor, cycle, depth cap) is a
// permanent failure (E6); transient Google errors stay retryable.
func (s *Scanner) walkAncestors(ctx context.Context, tok string, root seedRootRow, rootID string) (chain []*metaFile, permanent bool, code string, err error) {
	cur := root.SourceParentID
	if cur == "" || cur == rootID {
		return nil, false, "", nil
	}
	visited := map[string]bool{root.SourceID: true}
	var directFirst []*metaFile
	for cur != "" && cur != rootID {
		if visited[cur] {
			return nil, true, "ANCESTOR_CYCLE", fmt.Errorf("ancestor cycle at %s", cur)
		}
		if len(directFirst) >= maxDepth {
			return nil, true, "DEPTH_EXCEEDED", fmt.Errorf("ancestor chain exceeds depth cap")
		}
		f, gerr := s.Google.GetScanFile(ctx, tok, cur)
		if gerr != nil {
			if isPermanentGoogleErr(gerr) {
				return nil, true, "ANCESTOR_UNAVAILABLE", gerr
			}
			return nil, false, "", gerr
		}
		if f.Trashed || f.MimeType != folderMimeType {
			return nil, true, "ANCESTOR_UNAVAILABLE", fmt.Errorf("ancestor %s is trashed or not a folder", cur)
		}
		visited[cur] = true
		directFirst = append(directFirst, fromAdapter(f))
		if len(f.Parents) == 0 {
			break // top-level folder: its parent is the source root
		}
		cur = f.Parents[0]
	}
	for i := len(directFirst) - 1; i >= 0; i-- {
		chain = append(chain, directFirst[i])
	}
	return chain, false, "", nil
}

func (s *Scanner) failSeed(ctx context.Context, migrationID, code, msg string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE migrations SET scan_status='INCOMPLETE', status='ACTION_REQUIRED',
			last_error_code=$2, last_error_message=$3, updated_at=now()
		WHERE id=$1 AND scan_status='PENDING'`, migrationID, code, msg)
	return err
}

func (s *Scanner) commitSeed(ctx context.Context, mig migrationRef, roots []seedRootRow, plan seedPlan, rootID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// CAS claim: exactly one worker seeds a given migration.
	tag, err := tx.Exec(ctx, `
		UPDATE migrations SET status='SCANNING', scan_status='RUNNING',
			started_at=COALESCE(started_at, now()), updated_at=now()
		WHERE id=$1 AND scan_status='PENDING' AND status='QUEUED'`, mig.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return nil // another worker seeded it
	}
	// Top-level roots carry the concrete source root ID, never '' (FR6 §3.2).
	if _, err := tx.Exec(ctx, `
		UPDATE migration_items SET source_parent_id=$2, updated_at=now()
		WHERE migration_id=$1 AND selection_type='SELECTED' AND source_parent_id=''`,
		mig.ID, rootID); err != nil {
		return err
	}
	idBySource, err := loadItemIDs(ctx, tx, mig.ID)
	if err != nil {
		return err
	}
	for i := range plan.Structural {
		row := &plan.Structural[i]
		parentItemID := idBySource[row.ParentSourceID] // "" → zero UUID string miss → NULL below
		id, _, err := insertOrGetItemID(ctx, tx, mig.ID, row, parentItemID)
		if err != nil {
			return err
		}
		idBySource[row.SourceEntryID] = id
	}
	for _, upd := range plan.FileUpdates {
		var parentItemID *string
		if upd.ParentSourceID != "" {
			if pid, ok := idBySource[upd.ParentSourceID]; ok {
				parentItemID = &pid
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE migration_items SET depth=$3, parent_item_id=$4, updated_at=now()
			WHERE id=$1 AND migration_id=$2`, upd.ItemID, mig.ID, upd.Depth, parentItemID); err != nil {
			return err
		}
	}
	for _, t := range plan.Tasks {
		if _, err := tx.Exec(ctx, `
			INSERT INTO migration_scan_tasks(id, migration_id, source_folder_id, parent_task_id, depth)
			VALUES($1,$2,$3,NULL,$4)
			ON CONFLICT (migration_id, source_folder_id) DO NOTHING`,
			t.ID, mig.ID, t.SourceFolderID, t.Depth); err != nil {
			return err
		}
	}
	// Counters = actual inserted rows (seed tx is the first writer; FR9
	// created root rows with counters zero) — recompute is exact here.
	if _, err := tx.Exec(ctx, `
		UPDATE migrations SET
			total_items = (SELECT count(*) FROM migration_items WHERE migration_id=$1),
			total_files = (SELECT count(*) FROM migration_items WHERE migration_id=$1 AND entry_type='FILE'),
			total_folders = (SELECT count(*) FROM migration_items WHERE migration_id=$1 AND entry_type='FOLDER'),
			updated_at=now()
		WHERE id=$1`, mig.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func loadItemIDs(ctx context.Context, db dbExec, migrationID string) (map[string]string, error) {
	rows, err := db.Query(ctx, `
		SELECT source_entry_id, id::text FROM migration_items WHERE migration_id=$1`, migrationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var src, id string
		if err := rows.Scan(&src, &id); err != nil {
			return nil, err
		}
		out[src] = id
	}
	return out, rows.Err()
}

const insertItemSQL = `
	INSERT INTO migration_items(id, migration_id, source_entry_id, source_parent_id, parent_item_id,
		entry_type, selection_type, name, mime_type, source_size_bytes, source_md5_checksum,
		source_modified_time, source_web_view_link, depth, copy_status, skip_reason)
	VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
	ON CONFLICT (migration_id, source_entry_id) DO NOTHING
	RETURNING id::text`

// insertScanItemAttempt is the scan-page upsert (FR6 §3.3): a fresh ID
// inserts; a pre-existing row (FR9 SELECTED root discovered under a folder,
// or a page replay) keeps its first-observed identity (name/parents frozen,
// E12) but gains parent_item_id/depth from this encounter when it has none
// yet — first BFS parent wins (E4). inserted reports a true insert via the
// xmax trick, so counters only count insertions (§3.5).
func insertScanItemAttempt(ctx context.Context, db dbExec, migrationID string, row *itemRow, parentItemID string) (bool, error) {
	var parentArg *string
	if parentItemID != "" {
		parentArg = &parentItemID
	}
	var inserted bool
	err := db.QueryRow(ctx, `
		INSERT INTO migration_items(id, migration_id, source_entry_id, source_parent_id, parent_item_id,
			entry_type, selection_type, name, mime_type, source_size_bytes, source_md5_checksum,
			source_modified_time, source_web_view_link, depth, copy_status, skip_reason)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT (migration_id, source_entry_id) DO UPDATE SET
			parent_item_id = COALESCE(migration_items.parent_item_id, EXCLUDED.parent_item_id),
			depth = CASE WHEN migration_items.parent_item_id IS NULL THEN EXCLUDED.depth ELSE migration_items.depth END
		RETURNING (xmax = 0)`, row.ID, migrationID, row.SourceEntryID, row.SourceParentID,
		parentArg, row.EntryType, row.SelectionType, row.Name, row.MimeType, row.SizeBytes,
		row.MD5, row.Modified, row.WebViewLink, row.Depth, row.CopyStatus, row.SkipReason).Scan(&inserted)
	if err != nil {
		return false, err
	}
	return inserted, nil
}

// insertItemAttempt inserts one planned row; inserted=false when the unique
// key already existed (overlap/page replay — first observation wins, E12).
func insertItemAttempt(ctx context.Context, db dbExec, migrationID string, row *itemRow, parentItemID string) (string, bool, error) {
	var parentArg *string
	if parentItemID != "" {
		parentArg = &parentItemID
	}
	var id string
	err := db.QueryRow(ctx, insertItemSQL, row.ID, migrationID, row.SourceEntryID, row.SourceParentID,
		parentArg, row.EntryType, row.SelectionType, row.Name, row.MimeType, row.SizeBytes,
		row.MD5, row.Modified, row.WebViewLink, row.Depth, row.CopyStatus, row.SkipReason).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

// insertOrGetItemID inserts, or returns the pre-existing row's ID (seed
// structural rows may collide with an already-SELECTED folder root).
func insertOrGetItemID(ctx context.Context, db dbExec, migrationID string, row *itemRow, parentItemID string) (string, bool, error) {
	id, inserted, err := insertItemAttempt(ctx, db, migrationID, row, parentItemID)
	if err != nil || inserted {
		return id, inserted, err
	}
	var existing string
	err = db.QueryRow(ctx, `
		SELECT id::text FROM migration_items WHERE migration_id=$1 AND source_entry_id=$2`,
		migrationID, row.SourceEntryID).Scan(&existing)
	if err != nil {
		return "", false, err
	}
	return existing, false, nil
}
