package accounts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"driveshift/internal/adapters/googledrive"
)

var (
	// ErrBrowseValidation: bad pageSize/orderBy/search input (→ 400 VALIDATION_ERROR).
	ErrBrowseValidation = errors.New("invalid browse parameters")
	// ErrPageTokenInvalid: cursor tampered/expired/cross-context, or Google
	// invalidated its own token (→ 400 PAGE_TOKEN_INVALID, restart at page 1).
	ErrPageTokenInvalid = errors.New("page token invalid")
	// ErrNotSourceCapable: account lacks the source capability (→ 403 FORBIDDEN).
	ErrNotSourceCapable = errors.New("account cannot be used as a source")
	// ErrUpstreamForbidden: Google denied access to the item (→ 403 FORBIDDEN, FR4 E11).
	ErrUpstreamForbidden = errors.New("google denied access to this item")
	// ErrPreviewTooLarge (→ 413), ErrRangeNotSatisfiable (→ 416),
	// ErrExportUnsupported / ErrPreviewUnsupported (→ 422) — see preview.go.
	ErrPreviewTooLarge     = errors.New("preview exceeds size cap")
	ErrRangeNotSatisfiable = errors.New("range not satisfiable")
	ErrExportUnsupported   = errors.New("export combination unsupported")
	ErrPreviewUnsupported  = errors.New("preview unsupported for this type")
)

const (
	folderMimeType   = "application/vnd.google-apps.folder"
	shortcutMimeType = "application/vnd.google-apps.shortcut"

	defaultPageSize   = 50
	maxPageSize       = 100
	defaultOrderBy    = "name"
	maxSearchQueryLen = 200
	maxCursorLen      = 4096
	cursorTTL         = 15 * time.Minute
	operationList     = "LIST"
	operationSearch   = "SEARCH"
)

// browseOrderBys is the client-facing orderBy allowlist (FR4 §3.2): the
// tokens are Google orderBy strings, validated here, never passed through raw.
var browseOrderBys = map[string]bool{
	"name":                     true,
	"modifiedTime desc":        true,
	"folder,name":              true,
	"folder,modifiedTime desc": true,
}

// BrowseItem is the normalised FR4 wire shape for one Drive item. Byte/size
// fields are strings or null (native files report no size, E12); type is
// derived server-side from mimeType, never trusted from the client (§3.4).
type BrowseItem struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	MimeType               string   `json:"mimeType"`
	Type                   string   `json:"type"`
	SizeBytes              *string  `json:"sizeBytes"`
	ModifiedTime           string   `json:"modifiedTime"`
	Parents                []string `json:"parents"`
	ThumbnailURL           *string  `json:"thumbnailUrl"`
	WebViewLink            *string  `json:"webViewLink"`
	IconLink               *string  `json:"iconLink,omitempty"`
	Shared                 bool     `json:"shared"`
	Trashed                *bool    `json:"trashed,omitempty"`
	ShortcutTargetID       *string  `json:"shortcutTargetId,omitempty"`
	ShortcutTargetMimeType *string  `json:"shortcutTargetMimeType,omitempty"`
}

// BrowsePage is one cursor-style page (apiDesign §1.4): NextCursor is null
// when the listing/search is exhausted.
type BrowsePage struct {
	Items      []BrowseItem
	NextCursor *string
}

func strOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func isGoogleNative(mime string) bool {
	return strings.HasPrefix(mime, "application/vnd.google-apps.")
}

func normalizeItem(f *googledrive.File, includeTrashed bool) BrowseItem {
	itemType := "FILE"
	switch f.MimeType {
	case folderMimeType:
		itemType = "FOLDER"
	case shortcutMimeType:
		itemType = "SHORTCUT"
	}
	var size *string
	if !isGoogleNative(f.MimeType) && f.Size != nil {
		size = f.Size // Google-native files report no meaningful size (E12)
	}
	parents := f.Parents
	if parents == nil {
		parents = []string{}
	}
	item := BrowseItem{
		ID:           f.ID,
		Name:         f.Name,
		MimeType:     f.MimeType,
		Type:         itemType,
		SizeBytes:    size,
		ModifiedTime: f.ModifiedTime,
		Parents:      parents,
		ThumbnailURL: strOrNil(f.ThumbnailLink),
		WebViewLink:  strOrNil(f.WebViewLink),
		IconLink:     strOrNil(f.IconLink),
		Shared:       f.Shared,
	}
	if includeTrashed {
		trashed := f.Trashed
		item.Trashed = &trashed
	}
	if f.ShortcutDetails != nil {
		item.ShortcutTargetID = strOrNil(f.ShortcutDetails.TargetID)
		item.ShortcutTargetMimeType = strOrNil(f.ShortcutDetails.TargetMimeType)
	}
	return item
}

// effectivePageSize applies FR4 §3.2: ≤0 is a validation error, >100 clamps.
func effectivePageSize(n int) (int, error) {
	if n <= 0 {
		return 0, ErrBrowseValidation
	}
	if n > maxPageSize {
		return maxPageSize, nil
	}
	return n, nil
}

func effectiveOrderBy(orderBy string) (string, error) {
	if orderBy == "" {
		return defaultOrderBy, nil
	}
	if !browseOrderBys[orderBy] {
		return "", ErrBrowseValidation
	}
	return orderBy, nil
}

// escapeDriveQueryValue escapes a literal for a single-quoted Google Drive
// query term, in spec order: backslashes first, then apostrophes (FR4 §3.5).
// User input is never raw-interpolated into a query.
func escapeDriveQueryValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}

// normalizeSearchQuery trims q and rejects empty/overlong/control-char input.
func normalizeSearchQuery(q string) (string, error) {
	q = strings.TrimSpace(q)
	if q == "" || utf8.RuneCountInString(q) > maxSearchQueryLen {
		return "", ErrBrowseValidation
	}
	for _, r := range q {
		if unicode.IsControl(r) {
			return "", ErrBrowseValidation
		}
	}
	return q, nil
}

// --- pagination cursor (FR4 §3.3) -------------------------------------------
// Google's pageToken is never exposed raw. The cursor is
// base64url(nonce ‖ AES-256-GCM ciphertext) over a unified JSON payload,
// encrypted with a key separate from token storage, AAD-bound to
// user+operation+account, expiring after 15 minutes. Any mismatch,
// tampering, or expiry → ErrPageTokenInvalid (client restarts at page 1).

type cursorPayload struct {
	UserID          string    `json:"userId"`
	AccountID       string    `json:"accountId"`
	Operation       string    `json:"operation"`
	ParentID        *string   `json:"parentId"`
	Query           *string   `json:"query"`
	OrderBy         string    `json:"orderBy"`
	PageSize        int       `json:"pageSize"`
	GooglePageToken string    `json:"googlePageToken"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

func cursorAAD(userID, operation, accountID string) []byte {
	return []byte(fmt.Sprintf("driveshift:cursor:v1:%s:%s:%s", userID, operation, accountID))
}

func equalStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *Service) encodeCursor(p cursorPayload) (string, error) {
	if s.CursorBox == nil {
		return "", errors.New("cursor encryption not configured")
	}
	p.ExpiresAt = time.Now().UTC().Add(cursorTTL)
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	ct, err := s.CursorBox.Encrypt(string(raw), cursorAAD(p.UserID, p.Operation, p.AccountID))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(ct), nil
}

func (s *Service) decodeCursor(raw, userID, operation, accountID string, parentID, query *string, orderBy string, pageSize int) (string, error) {
	// Length guard before any decoding (cheap abuse bound, FR4 §3.3).
	if len(raw) > maxCursorLen || s.CursorBox == nil {
		return "", ErrPageTokenInvalid
	}
	ct, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return "", ErrPageTokenInvalid
	}
	pt, err := s.CursorBox.Decrypt(ct, cursorAAD(userID, operation, accountID))
	if err != nil {
		return "", ErrPageTokenInvalid
	}
	var p cursorPayload
	if err := json.Unmarshal([]byte(pt), &p); err != nil {
		return "", ErrPageTokenInvalid
	}
	if p.UserID != userID || p.AccountID != accountID || p.Operation != operation ||
		p.OrderBy != orderBy || p.PageSize != pageSize ||
		!equalStrPtr(p.ParentID, parentID) || !equalStrPtr(p.Query, query) ||
		time.Now().UTC().After(p.ExpiresAt) {
		return "", ErrPageTokenInvalid
	}
	return p.GooglePageToken, nil
}

// mapBrowseErr classifies a Google browse-call error into the FR4 outcomes.
// Anything unclassified propagates as-is (handler maps it to 502).
func (s *Service) mapBrowseErr(ctx context.Context, accountID string, err error) error {
	var he *googledrive.HTTPError
	if !errors.As(err, &he) {
		return err
	}
	switch he.Status {
	case http.StatusBadRequest:
		// Google-side invalidated page token behaves like a bad cursor (E2).
		return ErrPageTokenInvalid
	case http.StatusUnauthorized:
		_ = s.markReauth(ctx, accountID)
		return ErrReauthRequired
	case http.StatusForbidden:
		return ErrUpstreamForbidden
	case http.StatusNotFound:
		return ErrNotFound
	}
	return err
}

func (s *Service) pageFromFiles(files []googledrive.File, nextCursor string) *BrowsePage {
	items := make([]BrowseItem, 0, len(files))
	for i := range files {
		items = append(items, normalizeItem(&files[i], false))
	}
	page := &BrowsePage{Items: items}
	if nextCursor != "" {
		page.NextCursor = &nextCursor
	}
	return page
}

// ListFiles returns one page of a folder's children (root when parentID is
// nil). The account must be owned by the user and pass the source-capability
// check (FR4 §3.2). pageSize/orderBy are validated here; cursor contexts are
// checked against the effective values.
func (s *Service) ListFiles(ctx context.Context, userID, accountID string, parentID *string, pageSize int, cursor, orderBy string) (*BrowsePage, error) {
	acc, err := s.Get(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if !acc.CanSource {
		return nil, ErrNotSourceCapable
	}
	pageSize, err = effectivePageSize(pageSize)
	if err != nil {
		return nil, err
	}
	orderBy, err = effectiveOrderBy(orderBy)
	if err != nil {
		return nil, err
	}
	googleToken := ""
	if cursor != "" {
		googleToken, err = s.decodeCursor(cursor, userID, operationList, accountID, parentID, nil, orderBy, pageSize)
		if err != nil {
			return nil, err
		}
	}
	parent := "'root'"
	if parentID != nil {
		parent = "'" + escapeDriveQueryValue(*parentID) + "'"
	}
	query := parent + " in parents and trashed = false"

	tok, err := s.EnsureAccessToken(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	files, next, err := s.Google.ListFiles(ctx, tok, query, pageSize, googleToken, orderBy)
	if err != nil {
		return nil, s.mapBrowseErr(ctx, accountID, err)
	}
	nextCursor := ""
	if next != "" {
		nextCursor, err = s.encodeCursor(cursorPayload{
			UserID: userID, AccountID: accountID, Operation: operationList,
			ParentID: parentID, Query: nil, OrderBy: orderBy, PageSize: pageSize,
			GooglePageToken: next,
		})
		if err != nil {
			return nil, err
		}
	}
	return s.pageFromFiles(files, nextCursor), nil
}

// SearchFiles returns one page of name-contains matches scoped to the one
// account, fixed `name` ordering (FR4 §3.5). Cursors are SEARCH-bound and
// can never be replayed against LIST (or vice versa).
func (s *Service) SearchFiles(ctx context.Context, userID, accountID, rawQuery string, pageSize int, cursor string) (*BrowsePage, error) {
	acc, err := s.Get(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if !acc.CanSource {
		return nil, ErrNotSourceCapable
	}
	pageSize, err = effectivePageSize(pageSize)
	if err != nil {
		return nil, err
	}
	q, err := normalizeSearchQuery(rawQuery)
	if err != nil {
		return nil, err
	}
	googleToken := ""
	if cursor != "" {
		googleToken, err = s.decodeCursor(cursor, userID, operationSearch, accountID, nil, &q, defaultOrderBy, pageSize)
		if err != nil {
			return nil, err
		}
	}
	query := "name contains '" + escapeDriveQueryValue(q) + "' and trashed = false"

	tok, err := s.EnsureAccessToken(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	files, next, err := s.Google.ListFiles(ctx, tok, query, pageSize, googleToken, defaultOrderBy)
	if err != nil {
		return nil, s.mapBrowseErr(ctx, accountID, err)
	}
	nextCursor := ""
	if next != "" {
		nextCursor, err = s.encodeCursor(cursorPayload{
			UserID: userID, AccountID: accountID, Operation: operationSearch,
			ParentID: nil, Query: &q, OrderBy: defaultOrderBy, PageSize: pageSize,
			GooglePageToken: next,
		})
		if err != nil {
			return nil, err
		}
	}
	return s.pageFromFiles(files, nextCursor), nil
}

// FileMetadata returns the normalised shape for one item. The request
// explicitly includes trashed; a trashed item is rejected as not-found
// (FR4 §3.4). No source-capability check (apiDesign §4: session+ownership).
func (s *Service) FileMetadata(ctx context.Context, userID, accountID, fileID string) (*BrowseItem, error) {
	if _, err := s.Get(ctx, userID, accountID); err != nil {
		return nil, err
	}
	tok, err := s.EnsureAccessToken(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	f, err := s.Google.GetFile(ctx, tok, fileID)
	if err != nil {
		return nil, s.mapBrowseErr(ctx, accountID, err)
	}
	if f.Trashed {
		return nil, ErrNotFound
	}
	item := normalizeItem(f, true)
	return &item, nil
}
