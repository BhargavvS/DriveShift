// Package migrations implements FR9: synchronous creation validation
// (shape, accounts, live root re-validation, destination access, root
// resolution) followed by one atomic creation transaction (idempotency
// record + QUEUED migration + root manifest rows + outbox event). No
// scanning/copying ever happens inside the request — the FR6 worker picks
// the migration up from its organiser state.
package migrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"driveshift/internal/accounts"
	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/audit"
)

const (
	defaultMaxRoots    = 1000
	validationDeadline = 15 * time.Second
	fetchConcurrency   = 5
	shortcutMimeType   = "application/vnd.google-apps.shortcut"
	shortcutSkipReason = "SHORTCUT_SKIPPED"
)

// Failure kinds mapped to HTTP by the server layer.
const (
	KindValidation    = "validation"    // 400 VALIDATION_ERROR (shape)
	KindNotFound      = "not_found"     // 404 NOT_FOUND (account)
	KindAccount       = "account"       // 422 VALIDATION_ERROR (business: account state)
	KindUnprocessable = "unprocessable" // 422 UNPROCESSABLE_SELECTION (roots)
	KindConflict      = "conflict"      // 409 IDEMPOTENCY_CONFLICT
	KindRetryable     = "retryable"     // 502 UPSTREAM_UNAVAILABLE (nothing created)
)

// Detail is one `details[]` entry (apiDesign §1.3).
type Detail struct {
	Field  string `json:"field,omitempty"`
	ItemID string `json:"itemId,omitempty"`
	Reason string `json:"reason"`
}

// Failure is a classified creation rejection. Details name every offending
// root/field (FR9: never fail-on-first for roots).
type Failure struct {
	Kind    string
	Details []Detail
}

func (f *Failure) Error() string {
	return fmt.Sprintf("migration create: %s (%d details)", f.Kind, len(f.Details))
}

func fail(kind string, details ...Detail) *Failure {
	return &Failure{Kind: kind, Details: details}
}

type SelectedItem struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type Options struct {
	VerifyChecksumsWhenAvailable *bool  `json:"verifyChecksumsWhenAvailable"`
	IncludeShortcuts             *bool  `json:"includeShortcuts"`
	SourceCleanup                string `json:"sourceCleanup"`
	// AutoShareWithDestination opts into granting the destination account
	// reader access to owned roots during preflight (D-01 shares) instead
	// of failing with "not shared ... share it and retry".
	AutoShareWithDestination *bool `json:"autoShareWithDestination"`
}

type CreateRequest struct {
	SourceAccountID      string         `json:"sourceAccountId"`
	DestinationAccountID string         `json:"destinationAccountId"`
	DestinationFolderID  *string        `json:"destinationFolderId"`
	FolderStructure      string         `json:"folderStructure"`
	SelectedItems        []SelectedItem `json:"selectedItems"`
	Options              *Options       `json:"options"`
}

type Result struct {
	MigrationID  string
	Status       string
	CurrentPhase string
	CreatedAt    time.Time
}

type Service struct {
	Pool     *pgxpool.Pool
	Accounts *accounts.Service
	Google   *googledrive.Client
	MaxRoots int // default 1000 when <= 0
}

func (s *Service) maxRoots() int {
	if s.MaxRoots > 0 {
		return s.MaxRoots
	}
	return defaultMaxRoots
}

// appliedOptions is the canonical options object stored on the migration
// row and folded into the idempotency fingerprint (FR9 §3.2).
type appliedOptions struct {
	VerifyChecksumsWhenAvailable bool   `json:"verifyChecksumsWhenAvailable"`
	IncludeShortcuts             bool   `json:"includeShortcuts"`
	SourceCleanup                string `json:"sourceCleanup"`
	AutoShareWithDestination     bool   `json:"autoShareWithDestination"`
}

func applyOptions(o *Options) appliedOptions {
	a := appliedOptions{VerifyChecksumsWhenAvailable: true, IncludeShortcuts: false, SourceCleanup: "KEEP_SOURCE"}
	if o == nil {
		return a
	}
	if o.VerifyChecksumsWhenAvailable != nil {
		a.VerifyChecksumsWhenAvailable = *o.VerifyChecksumsWhenAvailable
	}
	if o.SourceCleanup != "" {
		a.SourceCleanup = o.SourceCleanup
	}
	if o.AutoShareWithDestination != nil {
		a.AutoShareWithDestination = *o.AutoShareWithDestination
	}
	return a
}

// ValidUUID reports canonical 8-4-4-4-12 hex form (account IDs and the
// idempotency key are app UUIDs; Google file IDs are not UUIDs).
func ValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// validateShape implements FR9 §3.1 step 1, collecting every violation.
func (s *Service) validateShape(req *CreateRequest) []Detail {
	var details []Detail
	if !ValidUUID(req.SourceAccountID) {
		details = append(details, Detail{Field: "sourceAccountId", Reason: "must be a UUID"})
	}
	if !ValidUUID(req.DestinationAccountID) {
		details = append(details, Detail{Field: "destinationAccountId", Reason: "must be a UUID"})
	}
	if req.FolderStructure != "PRESERVE" && req.FolderStructure != "FLATTEN" {
		details = append(details, Detail{Field: "folderStructure", Reason: "must be PRESERVE or FLATTEN"})
	}
	if req.DestinationFolderID != nil && strings.TrimSpace(*req.DestinationFolderID) != "" {
		details = append(details, Detail{Field: "destinationFolderId", Reason: "destination folder selection is not available yet (server resolves the destination root)"})
	}
	if len(req.SelectedItems) == 0 {
		details = append(details, Detail{Field: "selectedItems", Reason: "must contain at least one item"})
	} else if len(req.SelectedItems) > s.maxRoots() {
		details = append(details, Detail{Field: "selectedItems", Reason: fmt.Sprintf("must contain at most %d items", s.maxRoots())})
	}
	for _, it := range req.SelectedItems {
		if strings.TrimSpace(it.ID) == "" {
			details = append(details, Detail{Field: "selectedItems", Reason: "each item id must be non-empty"})
		}
		if it.Type != "FILE" && it.Type != "FOLDER" {
			details = append(details, Detail{Field: "selectedItems", ItemID: it.ID, Reason: "type must be FILE or FOLDER"})
		}
	}
	if req.Options != nil {
		if req.Options.IncludeShortcuts != nil && *req.Options.IncludeShortcuts {
			details = append(details, Detail{Field: "options.includeShortcuts", Reason: "must be false in MVP (shortcuts are recorded and skipped)"})
		}
		if req.Options.SourceCleanup != "" && req.Options.SourceCleanup != "KEEP_SOURCE" && req.Options.SourceCleanup != "TRASH_SOURCE" {
			details = append(details, Detail{Field: "options.sourceCleanup", Reason: "must be KEEP_SOURCE or TRASH_SOURCE"})
		}
	}
	return details
}

// dedupeRoots collapses repeated IDs (FR5 §3.2 rule 2), first declaration wins.
func dedupeRoots(items []SelectedItem) []SelectedItem {
	seen := map[string]bool{}
	var out []SelectedItem
	for _, it := range items {
		if seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		out = append(out, it)
	}
	return out
}

// fingerprint is the canonical idempotency fingerprint (FR9 §3.2): sorted
// unique selected IDs + applied option defaults + account/mode identity.
func fingerprint(req *CreateRequest, roots []SelectedItem, opts appliedOptions) string {
	ids := make([]string, 0, len(roots))
	for _, r := range roots {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	canonical := map[string]any{
		"sourceAccountId":      req.SourceAccountID,
		"destinationAccountId": req.DestinationAccountID,
		"folderStructure":      req.FolderStructure,
		"selectedIds":          ids,
		"options":              opts,
	}
	b, _ := json.Marshal(canonical)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// --- bounded concurrent root fetches ------------------------------------------

type fetchOutcome int

const (
	fetchOK        fetchOutcome = iota
	fetchInvalid                // collected into UNPROCESSABLE_SELECTION details
	fetchRetryable              // abort whole request as 502 (nothing created)
)

type fetchResult struct {
	File    *googledrive.File
	Err     error
	Outcome fetchOutcome
	Reason  string
}

func httpStatus(err error) int {
	var he *googledrive.HTTPError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

// classifySourceFetch is the pure per-root source validation (FR5 §3.2
// rule 1): exists, not trashed, accessible, declared type matches actual.
// Shortcut roots are the one exception — accepted as future SKIPPED rows.
func classifySourceFetch(f *googledrive.File, err error, declaredType string) fetchResult {
	if err != nil {
		switch httpStatus(err) {
		case 404:
			return fetchResult{Err: err, Outcome: fetchInvalid, Reason: "no longer exists on the source account"}
		case 403:
			return fetchResult{Err: err, Outcome: fetchInvalid, Reason: "not accessible to the source account"}
		}
		return fetchResult{Err: err, Outcome: fetchRetryable}
	}
	if f.Trashed {
		return fetchResult{File: f, Outcome: fetchInvalid, Reason: "is trashed"}
	}
	if f.MimeType == shortcutMimeType {
		return fetchResult{File: f, Outcome: fetchOK}
	}
	actual := "FILE"
	if f.MimeType == "application/vnd.google-apps.folder" {
		actual = "FOLDER"
	}
	if actual != declaredType {
		return fetchResult{File: f, Outcome: fetchInvalid,
			Reason: fmt.Sprintf("type changed since selection (declared %s, actual %s)", declaredType, actual)}
	}
	return fetchResult{File: f, Outcome: fetchOK}
}

// classifyDestFetch: any readable metadata passes; 403/404 mean the
// destination account cannot read the root (unshared, D-01).
func classifyDestFetch(err error) fetchOutcome {
	if err == nil {
		return fetchOK
	}
	switch httpStatus(err) {
	case 403, 404:
		return fetchInvalid
	}
	return fetchRetryable
}

func (s *Service) fetchRoots(ctx context.Context, tok string, roots []SelectedItem, asSource bool) []fetchResult {
	results := make([]fetchResult, len(roots))
	sem := make(chan struct{}, fetchConcurrency)
	var wg sync.WaitGroup
	for i, r := range roots {
		wg.Add(1)
		go func(i int, root SelectedItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = fetchResult{Err: ctx.Err(), Outcome: fetchRetryable}
				return
			}
			f, err := s.Google.GetScanFile(ctx, tok, root.ID)
			if asSource {
				results[i] = classifySourceFetch(f, err, root.Type)
			} else {
				results[i] = fetchResult{File: f, Err: err, Outcome: classifyDestFetch(err)}
			}
		}(i, r)
	}
	wg.Wait()
	return results
}

func retryableFailure() *Failure {
	return fail(KindRetryable, Detail{Reason: "Google could not be reached; nothing was created and the request is safe to retry"})
}

// Create runs FR9 §3.1 validation then the §3.2 atomic creation transaction.
func (s *Service) Create(ctx context.Context, userID, idempotencyKey string, req *CreateRequest) (*Result, *Failure) {
	if details := s.validateShape(req); len(details) > 0 {
		return nil, fail(KindValidation, details...)
	}
	opts := applyOptions(req.Options)
	roots := dedupeRoots(req.SelectedItems)

	// Step 2: accounts (existence/ownership, ACTIVE, capability, identity).
	src, err := s.Accounts.Get(ctx, userID, req.SourceAccountID)
	srcMissing := errors.Is(err, accounts.ErrNotFound)
	if err != nil && !srcMissing {
		return nil, retryableFailure()
	}
	dst, err := s.Accounts.Get(ctx, userID, req.DestinationAccountID)
	dstMissing := errors.Is(err, accounts.ErrNotFound)
	if err != nil && !dstMissing {
		return nil, retryableFailure()
	}
	var notFound []Detail
	if srcMissing {
		notFound = append(notFound, Detail{Field: "sourceAccountId", Reason: "account not found"})
	}
	if dstMissing {
		notFound = append(notFound, Detail{Field: "destinationAccountId", Reason: "account not found"})
	}
	if len(notFound) > 0 {
		return nil, fail(KindNotFound, notFound...)
	}
	var acctDetails []Detail
	if src.Status != "ACTIVE" {
		acctDetails = append(acctDetails, Detail{Field: "sourceAccountId", Reason: "account needs to be reconnected before it can be a source"})
	}
	if !src.CanSource {
		acctDetails = append(acctDetails, Detail{Field: "sourceAccountId", Reason: "account lacks source (read) access; reconnect it with source access"})
	}
	if dst.Status != "ACTIVE" {
		acctDetails = append(acctDetails, Detail{Field: "destinationAccountId", Reason: "account needs to be reconnected before it can be a destination"})
	}
	if !dst.CanDestination {
		acctDetails = append(acctDetails, Detail{Field: "destinationAccountId", Reason: "account lacks destination (write) access; reconnect it with destination access"})
	}
	if src.ProviderSubject != "" && src.ProviderSubject == dst.ProviderSubject {
		acctDetails = append(acctDetails, Detail{Field: "destinationAccountId", Reason: "source and destination must be different Google accounts"})
	}
	if len(acctDetails) > 0 {
		return nil, fail(KindAccount, acctDetails...)
	}

	// Step 3: live root re-validation as the source account (bounded
	// concurrency + deadline; all invalid roots collected together).
	srcCtx, cancel := context.WithTimeout(ctx, validationDeadline)
	srcTok, tokFailure := s.tokenFor(srcCtx, userID, req.SourceAccountID, "sourceAccountId")
	cancel()
	if tokFailure != nil {
		return nil, tokFailure
	}
	srcCtx, cancel = context.WithTimeout(ctx, validationDeadline)
	srcResults := s.fetchRoots(srcCtx, srcTok, roots, true)
	cancel()
	if f := collectFetchFailure(srcResults, roots); f != nil {
		return nil, f
	}
	eligible := 0
	for _, r := range srcResults {
		if r.File != nil && r.File.MimeType != shortcutMimeType {
			eligible++
		}
	}
	if eligible == 0 {
		return nil, fail(KindUnprocessable,
			Detail{Field: "selectedItems", Reason: "selection contains no migratable items (all roots are shortcuts)"})
	}

	// Step 4: destination access per root (D-01 shares). Shortcut roots are
	// recorded SKIPPED and never copied, so they cannot block (FR5 E8).
	var destRoots []SelectedItem
	destIndex := []int{}
	for i, r := range srcResults {
		if r.File == nil || r.File.MimeType == shortcutMimeType {
			continue
		}
		destRoots = append(destRoots, roots[i])
		destIndex = append(destIndex, i)
	}
	// Opt-in auto-share: grant the destination reader access to owned roots
	// first (folder shares cover contents), then let the authoritative
	// destination fetch below decide. Best-effort per root: items the
	// source does not own cannot be re-shared and still fail the check with
	// the usual "not shared" detail.
	if opts.AutoShareWithDestination && len(destRoots) > 0 {
		shareTok, ferr := s.tokenFor(ctx, userID, req.SourceAccountID, "sourceAccountId")
		if ferr != nil {
			return nil, ferr
		}
		for _, i := range destIndex {
			if f := srcResults[i].File; f != nil && f.OwnedByMe {
				_ = s.Google.ShareFile(ctx, shareTok, roots[i].ID, dst.Email)
			}
		}
	}
	dstTok, ferr := s.tokenFor(ctx, userID, req.DestinationAccountID, "destinationAccountId")
	if ferr != nil {
		return nil, ferr
	}
	dstCtx, cancel := context.WithTimeout(ctx, validationDeadline)
	dstResults := s.fetchRoots(dstCtx, dstTok, destRoots, false)
	cancel()
	var unshared []Detail
	for j, r := range dstResults {
		switch r.Outcome {
		case fetchRetryable:
			return nil, retryableFailure()
		case fetchInvalid:
			unshared = append(unshared, Detail{ItemID: destRoots[j].ID,
				Reason: fmt.Sprintf("not shared with the destination account (%s); share it with that account and retry", dst.Email)})
		}
	}
	if len(unshared) > 0 {
		return nil, fail(KindUnprocessable, unshared...)
	}

	// Step 5: resolve the concrete destination root ID (never NULL, FR7)
	// via files.get("root") — v3 about.get rejects rootFolderId selections.
	destRootID, err := s.Google.RootFolderID(ctx, dstTok)
	if err != nil || destRootID == "" {
		return nil, retryableFailure()
	}

	fp := fingerprint(req, roots, opts)
	return s.createTx(ctx, userID, idempotencyKey, fp, req, opts, roots, srcResults, destRootID)
}

// tokenFor ensures an account token, mapping a dead refresh to a 422
// business rejection (reconnect guidance) and anything else to retryable.
func (s *Service) tokenFor(ctx context.Context, userID, accountID, field string) (string, *Failure) {
	tok, err := s.Accounts.EnsureAccessToken(ctx, userID, accountID)
	if err == nil {
		return tok, nil
	}
	if errors.Is(err, accounts.ErrReauthRequired) {
		return "", fail(KindAccount, Detail{Field: field, Reason: "account needs to be reconnected before it can be used"})
	}
	return "", retryableFailure()
}

func collectFetchFailure(results []fetchResult, roots []SelectedItem) *Failure {
	var invalid []Detail
	for i, r := range results {
		switch r.Outcome {
		case fetchRetryable:
			return retryableFailure()
		case fetchInvalid:
			invalid = append(invalid, Detail{ItemID: roots[i].ID, Reason: r.Reason})
		}
	}
	if len(invalid) > 0 {
		return fail(KindUnprocessable, invalid...)
	}
	return nil
}

// --- atomic creation transaction (FR9 §3.2) -----------------------------------

// auditEvent appends one FR17 §3.1 audit row best-effort: an audit failure
// never fails the user-facing operation, and request_id rides on ctx (set by
// the API's request-ID middleware).
func (s *Service) auditEvent(ctx context.Context, userID, migID, action string, details map[string]any) {
	w := &audit.Writer{Pool: s.Pool}
	var uid, mid *string
	if userID != "" {
		uid = &userID
	}
	if migID != "" {
		mid = &migID
	}
	actor := audit.SystemActor("migrations")
	if userID != "" {
		actor = audit.UserActor(userID)
	}
	w.WriteBestEffort(ctx, audit.Entry{
		UserID: uid, MigrationID: mid, Actor: actor, Action: action,
		Details: details, RequestID: audit.RequestID(ctx),
	})
}

func (s *Service) createTx(ctx context.Context, userID, key, fp string, req *CreateRequest, opts appliedOptions, roots []SelectedItem, srcResults []fetchResult, destRootID string) (*Result, *Failure) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, retryableFailure()
	}
	defer tx.Rollback(ctx)

	// Idempotent replay check (also the fence for concurrent duplicates:
	// the PK insert below serialises true races, handled after rollback).
	var existingMig, existingFP string
	err = tx.QueryRow(ctx, `
		SELECT migration_id::text, request_fingerprint FROM migration_idempotency_keys
		WHERE user_id=$1 AND idempotency_key=$2`, userID, key).Scan(&existingMig, &existingFP)
	if err == nil {
		if existingFP != fp {
			// FR17 §3.1: idempotency conflicts are audited (safe fields only).
			s.auditEvent(ctx, userID, existingMig, "migration.idempotency_conflict",
				map[string]any{"migrationId": existingMig, "reused": true})
			return nil, fail(KindConflict, Detail{Field: "Idempotency-Key", Reason: "this idempotency key was already used with a different request"})
		}
		res, lerr := loadResult(ctx, tx, existingMig)
		if lerr != nil {
			return nil, retryableFailure()
		}
		return res, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, retryableFailure()
	}

	optsJSON, _ := json.Marshal(opts)
	var migID string
	var createdAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO migrations(user_id, source_account_id, destination_account_id,
			destination_folder_id, folder_structure, options, status, current_phase, scan_status)
		VALUES($1,$2,$3,$4,$5,$6::jsonb,'QUEUED','SCAN','PENDING')
		RETURNING id::text, created_at`,
		userID, req.SourceAccountID, req.DestinationAccountID, destRootID,
		req.FolderStructure, string(optsJSON)).Scan(&migID, &createdAt)
	if err != nil {
		return nil, retryableFailure()
	}

	for _, r := range srcResults {
		if err := insertRootRow(ctx, tx, migID, r.File); err != nil {
			return nil, retryableFailure()
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO migration_idempotency_keys(user_id, idempotency_key, request_fingerprint, migration_id)
		VALUES($1,$2,$3,$4)`, userID, key, fp, migID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			// Lost a concurrent-duplicate race: roll back and replay below.
			_ = tx.Rollback(ctx)
			return s.replayAfterRace(ctx, userID, key, fp)
		}
		return nil, retryableFailure()
	}
	payload, _ := json.Marshal(map[string]string{"migrationId": migID})
	if _, err := tx.Exec(ctx, `
		INSERT INTO migration_outbox(aggregate_type, aggregate_id, event_type, payload)
		VALUES('migration',$1,'migration.created',$2::jsonb)`, migID, string(payload)); err != nil {
		return nil, retryableFailure()
	}
	// FR17 §3.1: creation is audited inside the same transaction, so the
	// audit row exists iff the migration does (safe fields only: IDs and
	// counts — never tokens, codes, or provider bodies).
	if err := audit.WriteTx(ctx, tx, audit.Entry{
		UserID: &userID, MigrationID: &migID, Actor: audit.UserActor(userID),
		Action: "migration.created",
		Details: map[string]any{
			"sourceAccountId":      req.SourceAccountID,
			"destinationAccountId": req.DestinationAccountID,
			"folderStructure":      req.FolderStructure,
			"selectedRoots":        len(srcResults),
		},
		RequestID: audit.RequestID(ctx),
	}); err != nil {
		return nil, retryableFailure()
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, retryableFailure()
	}
	return &Result{MigrationID: migID, Status: "QUEUED", CurrentPhase: "SCAN", CreatedAt: createdAt}, nil
}

func (s *Service) replayAfterRace(ctx context.Context, userID, key, fp string) (*Result, *Failure) {
	var migID, existingFP string
	err := s.Pool.QueryRow(ctx, `
		SELECT migration_id::text, request_fingerprint FROM migration_idempotency_keys
		WHERE user_id=$1 AND idempotency_key=$2`, userID, key).Scan(&migID, &existingFP)
	if err != nil {
		return nil, retryableFailure()
	}
	if existingFP != fp {
		s.auditEvent(ctx, userID, migID, "migration.idempotency_conflict",
			map[string]any{"migrationId": migID, "reused": true})
		return nil, fail(KindConflict, Detail{Field: "Idempotency-Key", Reason: "this idempotency key was already used with a different request"})
	}
	res, err := loadResult(ctx, s.Pool, migID)
	if err != nil {
		return nil, retryableFailure()
	}
	return res, nil
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadResult(ctx context.Context, db rowQuerier, migID string) (*Result, error) {
	var res Result
	err := db.QueryRow(ctx, `
		SELECT id::text, status, current_phase, created_at FROM migrations WHERE id=$1`, migID).
		Scan(&res.MigrationID, &res.Status, &res.CurrentPhase, &res.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func insertRootRow(ctx context.Context, tx pgx.Tx, migrationID string, f *googledrive.File) error {
	id, err := randomUUID()
	if err != nil {
		return err
	}
	entryType := "FILE"
	copyStatus := "PENDING"
	var skipReason *string
	switch {
	case f.MimeType == "application/vnd.google-apps.folder":
		entryType = "FOLDER"
	case f.MimeType == shortcutMimeType:
		entryType = "SHORTCUT"
		copyStatus = "SKIPPED"
		reason := shortcutSkipReason
		skipReason = &reason
	}
	parentID := ""
	if len(f.Parents) > 0 {
		parentID = f.Parents[0]
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO migration_items(id, migration_id, source_entry_id, source_parent_id,
			entry_type, selection_type, name, mime_type, source_size_bytes, source_md5_checksum,
			source_modified_time, source_web_view_link, depth, copy_status, skip_reason)
		VALUES($1,$2,$3,$4,$5,'SELECTED',$6,$7,$8,$9,$10,$11,0,$12,$13)`,
		id, migrationID, f.ID, parentID, entryType, f.Name,
		nullIfEmpty(f.MimeType), parseSize(f.Size), nullIfEmpty(f.Md5Checksum),
		parseModified(f.ModifiedTime), nullIfEmpty(f.WebViewLink), copyStatus, skipReason)
	return err
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func parseSize(s *string) *int64 {
	if s == nil {
		return nil
	}
	n, err := parseInt64(*s)
	if err != nil {
		return nil
	}
	return &n
}

func parseInt64(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

func parseModified(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

func randomUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
