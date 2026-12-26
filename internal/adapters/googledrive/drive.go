package googledrive

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// File is the subset of a Drive file resource FR4 needs. Size is a pointer
// because Google omits it for native Workspace files/folders (FR4 E12).
type File struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	MimeType        string           `json:"mimeType"`
	Size            *string          `json:"size"`
	ModifiedTime    string           `json:"modifiedTime"`
	Parents         []string         `json:"parents"`
	ThumbnailLink   string           `json:"thumbnailLink"`
	WebViewLink     string           `json:"webViewLink"`
	IconLink        string           `json:"iconLink"`
	ShortcutDetails *ShortcutDetails `json:"shortcutDetails"`
	Shared          bool             `json:"shared"`
	Trashed         bool             `json:"trashed"`
}

type ShortcutDetails struct {
	TargetID       string `json:"targetId"`
	TargetMimeType string `json:"targetMimeType"`
}

// fileFields is the selective field mask for browse calls (FR4 §3.2).
const fileFields = "id,name,mimeType,size,modifiedTime,parents,thumbnailLink,webViewLink,iconLink,shortcutDetails(targetId,targetMimeType),shared,trashed"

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

func (c *Client) getBearer(ctx context.Context, u, accessToken string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode, Body: truncate(string(body), 300)}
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
	resp, err := c.HTTP.Do(req)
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
