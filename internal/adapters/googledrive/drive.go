package googledrive

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"driveshift/internal/redact"
)

// File is the subset of a Drive file resource FR4 needs. Size is a pointer
// because Google omits it for native Workspace files/folders (FR4 E12).
type File struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	MimeType        string            `json:"mimeType"`
	Size            *string           `json:"size"`
	Md5Checksum     string            `json:"md5Checksum"`
	ModifiedTime    string            `json:"modifiedTime"`
	Parents         []string          `json:"parents"`
	ThumbnailLink   string            `json:"thumbnailLink"`
	WebViewLink     string            `json:"webViewLink"`
	IconLink        string            `json:"iconLink"`
	ShortcutDetails *ShortcutDetails  `json:"shortcutDetails"`
	Shared          bool              `json:"shared"`
	Trashed         bool              `json:"trashed"`
	AppProperties   map[string]string `json:"appProperties"`
	OwnedByMe       bool              `json:"ownedByMe"`
	Capabilities    *Capabilities     `json:"capabilities"`
}

// Capabilities is the subset of Drive capabilities FR15 cleanup checks.
type Capabilities struct {
	CanTrash  bool `json:"canTrash"`
	CanDelete bool `json:"canDelete"`
}

// Recovery markers stamped on every destination folder/file we create or
// copy (FR11 §3.1 / FR12 §3.1): the uncertain-outcome protocol searches by
// these to adopt a landed remote operation instead of duplicating it.
const (
	MarkerMigrationID    = "driveshift_migration_id"
	MarkerSourceFolderID = "driveshift_source_folder_id"
	MarkerSourceEntryID  = "driveshift_source_entry_id"
	FolderMimeType       = "application/vnd.google-apps.folder"
)

type ShortcutDetails struct {
	TargetID       string `json:"targetId"`
	TargetMimeType string `json:"targetMimeType"`
}

// fileFields is the selective field mask for browse calls (FR4 §3.2).
const fileFields = "id,name,mimeType,size,modifiedTime,parents,thumbnailLink,webViewLink,iconLink,shortcutDetails(targetId,targetMimeType),shared,trashed"

// scanFields is the manifest field mask for the FR6 scanner (incl.
// md5Checksum/size for FR9 estimates and FR13 verification).
const scanFields = "id,name,mimeType,size,md5Checksum,modifiedTime,parents,webViewLink,trashed,ownedByMe,shortcutDetails(targetId,targetMimeType)"

// GetScanFile fetches one file's metadata with the scanner field mask.
func (c *Client) GetScanFile(ctx context.Context, accessToken, fileID string) (*File, error) {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "?fields=" + scanFields
	body, err := c.getBearer(ctx, u, accessToken)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// ListChildren returns one page (100/page, FR6 §3.1) of a folder's children
// for the scanner, My Drive only. The folder ID is escaped server-side.
func (c *Client) ListChildren(ctx context.Context, accessToken, folderID, pageToken string) ([]File, string, error) {
	escaped := strings.ReplaceAll(folderID, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	q := url.Values{
		"q":                         {"'" + escaped + "' in parents and trashed = false"},
		"fields":                    {"nextPageToken,files(" + scanFields + ")"},
		"pageSize":                  {"100"},
		"supportsAllDrives":         {"false"},
		"includeItemsFromAllDrives": {"false"},
	}
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	body, err := c.getBearer(ctx, "https://www.googleapis.com/drive/v3/files?"+q.Encode(), accessToken)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Files         []File `json:"files"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", err
	}
	return out.Files, out.NextPageToken, nil
}

// ListFiles runs one files.list page. MVP corpus is My Drive only:
// supportsAllDrives/includeItemsFromAllDrives stay false (FR4 §3.2, D-08).
// The query string is built (and escaped) by the caller; pageToken/orderBy
// are passed as proper query parameters, never interpolated raw.
func (c *Client) ListFiles(ctx context.Context, accessToken, query string, pageSize int, pageToken, orderBy string) ([]File, string, error) {
	q := url.Values{
		"q":                         {query},
		"fields":                    {"nextPageToken,files(" + fileFields + ")"},
		"pageSize":                  {strconv.Itoa(pageSize)},
		"orderBy":                   {orderBy},
		"supportsAllDrives":         {"false"},
		"includeItemsFromAllDrives": {"false"},
	}
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	body, err := c.getBearer(ctx, "https://www.googleapis.com/drive/v3/files?"+q.Encode(), accessToken)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Files         []File `json:"files"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", err
	}
	return out.Files, out.NextPageToken, nil
}

// GetFile fetches metadata for one file (fields include trashed — FR4 §3.4).
func (c *Client) GetFile(ctx context.Context, accessToken, fileID string) (*File, error) {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "?fields=" + fileFields
	body, err := c.getBearer(ctx, u, accessToken)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

func statusOr0(resp *http.Response, err error) int {
	if err != nil || resp == nil {
		return 0
	}
	return resp.StatusCode
}

func (c *Client) getBearer(ctx context.Context, u, accessToken string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	op := "get"
	if strings.Contains(u, "/files?") {
		op = "list"
	}
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record(op, 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record(op, resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	return body, nil
}

// MediaStream is an open Google media/export download. Any HTTP status is
// returned as a stream (caller inspects StatusCode and must close Body);
// only transport failures return an error. The request context governs the
// body, so a client disconnect cancels the upstream download (FR4 §3.6).
type MediaStream struct {
	StatusCode    int
	ContentType   string
	ContentLength int64
	ContentRange  string
	Body          io.ReadCloser
}

// OpenMedia opens files.get with alt=media (range-capable streaming).
// rangeHeader, when non-empty, is sent as-is (already intersected with the
// server-side cap by the caller).
func (c *Client) OpenMedia(ctx context.Context, accessToken, fileID, rangeHeader string) (*MediaStream, error) {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "?alt=media"
	return c.openStream(ctx, u, accessToken, rangeHeader)
}

// OpenExport opens files.export for a native file at the given mimeType
// (validated against the FR4 allowlist by the caller).
func (c *Client) OpenExport(ctx context.Context, accessToken, fileID, mimeType string) (*MediaStream, error) {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "/export?mimeType=" + url.QueryEscape(mimeType)
	return c.openStream(ctx, u, accessToken, "")
}

func (c *Client) openStream(ctx context.Context, u, accessToken, rangeHeader string) (*MediaStream, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	op := "media"
	if strings.Contains(u, "/export") {
		op = "export"
	}
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	c.record(op, statusOr0(resp, err), "", time.Since(start))
	if err != nil {
		return nil, err
	}
	return &MediaStream{
		StatusCode:    resp.StatusCode,
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
		ContentRange:  resp.Header.Get("Content-Range"),
		Body:          resp.Body,
	}, nil
}

// verifyFields is the selective field mask for destination verification
// (FR11 §3.3 / FR13): identity, name, type, parents, markers, trash state.
const verifyFields = "id,name,mimeType,parents,appProperties,trashed,size,md5Checksum"

// VerifyFields is the exported verification field mask (FR13 §3.2).
const VerifyFields = verifyFields

// GetFileFields fetches one file with an explicit selective field mask.
func (c *Client) GetFileFields(ctx context.Context, accessToken, fileID, fields string) (*File, error) {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "?fields=" + fields
	body, err := c.getBearer(ctx, u, accessToken)
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// SearchByAppProperties finds destination objects carrying our recovery
// markers (uncertain-outcome adoption, FR11 §3.1 / FR12 §3.1): both the
// migration marker and the per-object marker (folder or entry) must match.
func (c *Client) SearchByAppProperties(ctx context.Context, accessToken, migrationID, secondKey, secondValue string) ([]File, error) {
	esc := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		return strings.ReplaceAll(s, `'`, `\'`)
	}
	q := url.Values{
		"q": {fmt.Sprintf("appProperties has {key='%s' and value='%s'} and appProperties has {key='%s' and value='%s'}",
			MarkerMigrationID, esc(migrationID), secondKey, esc(secondValue))},
		"fields":   {"files(" + verifyFields + ")"},
		"pageSize": {"100"},
	}
	body, err := c.getBearer(ctx, "https://www.googleapis.com/drive/v3/files?"+q.Encode(), accessToken)
	if err != nil {
		return nil, err
	}
	var out struct {
		Files []File `json:"files"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out.Files, nil
}

func (c *Client) postJSON(ctx context.Context, hc *http.Client, u, accessToken string, payload any) (*File, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	op := "create_folder"
	if strings.Contains(u, "/copy") {
		op = "copy"
	}
	start := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		c.record(op, 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record(op, resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	var f File
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// RootFolderID resolves the caller's My Drive root folder ID via
// files.get("root"). Drive v3 about.get no longer accepts rootFolderId as a
// field selection (400 invalidParameter, verified live 2026-12-29), so
// root resolution goes through the file resource instead.
func (c *Client) RootFolderID(ctx context.Context, accessToken string) (string, error) {
	f, err := c.GetScanFile(ctx, accessToken, "root")
	if err != nil {
		return "", err
	}
	return f.ID, nil
}

// CreateFolder creates one destination folder (FR11 §3.2). parentID nil
// omits parents entirely — the FR7 destination-root convention (omitting
// parents iff the expected parent is the destination root ID).
func (c *Client) CreateFolder(ctx context.Context, accessToken, name string, parentID *string, markers map[string]string) (*File, error) {
	body := map[string]any{
		"name":          name,
		"mimeType":      FolderMimeType,
		"appProperties": markers,
	}
	if parentID != nil {
		body["parents"] = []string{*parentID}
	}
	u := "https://www.googleapis.com/drive/v3/files?fields=" + verifyFields
	return c.postJSON(ctx, c.HTTP, u, accessToken, body)
}

// CopyFile server-side copies one source file as the caller (the destination
// account, D-01/FR12). The HTTP client timeout is widened because large
// server-side copies are slow; the caller's context + FR10 lease heartbeat
// govern cancellation instead.
func (c *Client) CopyFile(ctx context.Context, accessToken, sourceID, name string, parentID *string, markers map[string]string) (*File, error) {
	body := map[string]any{
		"name":          name,
		"appProperties": markers,
	}
	if parentID != nil {
		body["parents"] = []string{*parentID}
	}
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(sourceID) + "/copy?fields=" + verifyFields
	hc := *c.HTTP
	hc.Timeout = 11 * time.Minute
	return c.postJSON(ctx, &hc, u, accessToken, body)
}

// ShareFile grants emailAddress reader access to one file as the caller
// (FR9 D-01 opt-in auto-share): the destination-authenticated copy can only
// read source items that are shared with the destination account, and only
// the owner can grant that. Sharing a folder covers its contents. The
// caller treats failures as best-effort — the authoritative destination
// access check that follows decides acceptance.
func (c *Client) ShareFile(ctx context.Context, accessToken, fileID, emailAddress string) error {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "/permissions?sendNotification=false&fields=id,role,emailAddress"
	raw := []byte(`{"role":"reader","type":"user","emailAddress":` + strconv.Quote(emailAddress) + `}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("share", 0, "", time.Since(start))
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record("share", resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	return nil
}

// TrashFile trashes (never permanently deletes) one file as the caller
// (FR15): PATCH files/{id} with trashed=true. Idempotent — trashing an
// already-trashed file succeeds, which the uncertain-outcome path relies on.
func (c *Client) TrashFile(ctx context.Context, accessToken, fileID string) (*File, error) {
	u := "https://www.googleapis.com/drive/v3/files/" + url.PathEscape(fileID) + "?fields=id,trashed"
	raw := []byte(`{"trashed":true}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, u, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("trash", 0, "", time.Since(start))
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.record("trash", resp.StatusCode, string(body), time.Since(start))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: redact.Truncate(string(body), 300), RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	var f File
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, err
	}
	return &f, nil
}
