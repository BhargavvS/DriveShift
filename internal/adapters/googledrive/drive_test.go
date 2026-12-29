package googledrive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TC-ADAPTER-FR4/FR6-*: files.list/get/media/export request construction.

func TestListFilesQueryParamsAndParsing(t *testing.T) {
	var gotQuery, gotFields, gotPageSize, gotOrder, gotToken string
	var allDrives string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		gotQuery, gotFields, gotPageSize, gotOrder, gotToken = q.Get("q"), q.Get("fields"), q.Get("pageSize"), q.Get("orderBy"), q.Get("pageToken")
		allDrives = q.Get("supportsAllDrives") + "/" + q.Get("includeItemsFromAllDrives")
		if r.Header.Get("Authorization") != "Bearer tok1" {
			t.Fatalf("authz = %q", r.Header.Get("Authorization"))
		}
		return respJSON(200, `{"files":[{"id":"f1","name":"a.pdf","mimeType":"application/pdf","size":"42","parents":["root"],"trashed":false}],"nextPageToken":"tok-next"}`), nil
	})
	files, next, err := c.ListFiles(context.Background(), "tok1", "'root' in parents and trashed = false", 50, "", "name")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].ID != "f1" || files[0].Size == nil || *files[0].Size != "42" || next != "tok-next" {
		t.Fatalf("files = %+v next=%q", files, next)
	}
	if gotQuery == "" || gotPageSize != "50" || gotOrder != "name" || gotToken != "" {
		t.Fatalf("q=%q size=%q order=%q token=%q", gotQuery, gotPageSize, gotOrder, gotToken)
	}
	if !strings.Contains(gotFields, "shortcutDetails") || !strings.Contains(gotFields, "nextPageToken") {
		t.Fatalf("fields = %q", gotFields)
	}
	// My Drive only in MVP (FR4 §3.2 / D-08): Shared Drives flags stay false.
	if allDrives != "false/false" {
		t.Fatalf("allDrives = %q", allDrives)
	}
	// pageToken forwarded as its own param when present.
	_, _, err = c.ListFiles(context.Background(), "tok1", "q", 100, "tok-next", "folder,name")
	if err != nil || gotToken != "tok-next" || gotPageSize != "100" {
		t.Fatalf("page2 token=%q err=%v", gotToken, err)
	}
}

func TestShareFilePostsReaderPermission(t *testing.T) {
	var gotMethod, gotPath, gotAuth, gotNotif, gotBody string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.EscapedPath(), r.Header.Get("Authorization")
		gotNotif = r.URL.Query().Get("sendNotification")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		return respJSON(200, `{"id":"perm1","role":"reader","emailAddress":"dst@example.com"}`), nil
	})
	if err := c.ShareFile(context.Background(), "tok1", "file/1", "dst@example.com"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/drive/v3/files/file%2F1/permissions" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer tok1" || gotNotif != "false" {
		t.Fatalf("auth=%q sendNotification=%q", gotAuth, gotNotif)
	}
	for _, want := range []string{`"role":"reader"`, `"type":"user"`, `"emailAddress":"dst@example.com"`} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("body %q missing %s", gotBody, want)
		}
	}
	// Non-2xx surfaces as HTTPError with the status for caller classification.
	bad := fakeClient(func(r *http.Request) (*http.Response, error) { return respJSON(403, `{"error":"denied"}`), nil })
	err := bad.ShareFile(context.Background(), "t", "f", "d@e.c")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 403 {
		t.Fatalf("share 403 err = %v", err)
	}
}

func TestListFilesErrors(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 500} {
		c := fakeClient(func(r *http.Request) (*http.Response, error) { return respJSON(status, `{"error":1}`), nil })
		_, _, err := c.ListFiles(context.Background(), "t", "q", 10, "", "name")
		var he *HTTPError
		if !errors.As(err, &he) || he.Status != status {
			t.Fatalf("status %d err=%v", status, err)
		}
	}
	boom := fakeClient(func(r *http.Request) (*http.Response, error) { return nil, errors.New("net boom") })
	if _, _, err := boom.ListFiles(context.Background(), "t", "q", 10, "", "name"); err == nil {
		t.Fatal("transport must error")
	}
	badJSON := fakeClient(func(r *http.Request) (*http.Response, error) { return respJSON(200, `{`), nil })
	if _, _, err := badJSON.ListFiles(context.Background(), "t", "q", 10, "", "name"); err == nil {
		t.Fatal("bad json must error")
	}
}

func TestListChildrenEscapesFolderIDAndScannerShape(t *testing.T) {
	var gotQ, gotSize, gotToken string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		gotQ, gotSize, gotToken = q.Get("q"), q.Get("pageSize"), q.Get("pageToken")
		return respJSON(200, `{"files":[{"id":"k1","name":"kid","mimeType":"text/plain","md5Checksum":"abc"}],"nextPageToken":""}`), nil
	})
	files, next, err := c.ListChildren(context.Background(), "tok", `fold'er\with'quotes`, "")
	if err != nil {
		t.Fatal(err)
	}
	// Backslash first, then quote (FR6/FR4 escaping order).
	want := `'fold\'er\\with\'quotes' in parents and trashed = false`
	if gotQ != want {
		t.Fatalf("q =\n%q\nwant %q", gotQ, want)
	}
	if gotSize != "100" {
		t.Fatalf("scanner pageSize = %q want 100", gotSize)
	}
	if len(files) != 1 || files[0].Md5Checksum != "abc" || next != "" {
		t.Fatalf("files=%+v next=%q", files, next)
	}
	if _, _, err := c.ListChildren(context.Background(), "tok", "f", "pt9"); err != nil || gotToken != "pt9" {
		t.Fatalf("token=%q err=%v", gotToken, err)
	}
}

func TestGetFileAndScanFilePathEscapeAndFields(t *testing.T) {
	var gotPath, gotFields string
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		gotPath = r.URL.EscapedPath() // Path is decoded; the wire form must stay escaped
		gotFields = r.URL.Query().Get("fields")
		return respJSON(200, `{"id":"x","name":"n","mimeType":"application/vnd.google-apps.folder","trashed":true,"shortcutDetails":{"targetId":"t1","targetMimeType":"application/pdf"}}`), nil
	})
	f, err := c.GetFile(context.Background(), "tok", "a/b c?d")
	if err != nil {
		t.Fatal(err)
	}
	// ID must be path-escaped: no raw separators/query chars in the path segment.
	if strings.Contains(gotPath, "a/b") || strings.Contains(gotPath, "?d") {
		t.Fatalf("unescaped path = %q", gotPath)
	}
	if !strings.Contains(gotFields, "trashed") {
		t.Fatalf("GetFile fields must include trashed: %q", gotFields)
	}
	if !f.Trashed || f.ShortcutDetails == nil || f.ShortcutDetails.TargetID != "t1" {
		t.Fatalf("file = %+v", f)
	}
	// Scanner mask includes md5Checksum (FR6 §3.1).
	if _, err := c.GetScanFile(context.Background(), "tok", "id1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotFields, "md5Checksum") || !strings.Contains(gotFields, "size") {
		t.Fatalf("scan fields = %q", gotFields)
	}
}

func TestOpenMediaAndExportStreaming(t *testing.T) {
	var gotRange, gotPath, gotMime string
	var call int
	c := fakeClient(func(r *http.Request) (*http.Response, error) {
		call++
		gotRange = r.Header.Get("Range")
		gotPath = r.URL.Path
		gotMime = r.URL.Query().Get("mimeType")
		alt := r.URL.Query().Get("alt")
		body := []byte("hello-media-bytes")
		resp := respBytes(200, body)
		resp.Header.Set("Content-Type", "video/mp4")
		if alt != "media" && !strings.HasSuffix(gotPath, "/export") {
			t.Fatalf("alt=%q path=%q", alt, gotPath)
		}
		// Simulate a ranged 206 when Range present.
		if gotRange != "" {
			resp.StatusCode = 206
			resp.Status = "206 Partial Content"
			resp.Header.Set("Content-Range", "bytes 2-5/17")
			resp.Body = io.NopCloser(strings.NewReader("llo-"))
			resp.ContentLength = 4
		}
		return resp, nil
	})
	st, err := c.OpenMedia(context.Background(), "tok", "file1", "")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(st.Body)
	st.Body.Close()
	if st.StatusCode != 200 || st.ContentType != "video/mp4" || string(b) != "hello-media-bytes" || gotRange != "" {
		t.Fatalf("stream = %+v body=%q range=%q", st, b, gotRange)
	}
	st2, err := c.OpenExport(context.Background(), "tok", "file1", "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	st2.Body.Close()
	if !strings.HasSuffix(gotPath, "/export") || gotMime != "application/pdf" {
		t.Fatalf("export path=%q mime=%q", gotPath, gotMime)
	}
	_ = call
	// Transport failure -> error, nil stream.
	boom := fakeClient(func(r *http.Request) (*http.Response, error) { return nil, errors.New("boom") })
	if st, err := boom.OpenMedia(context.Background(), "t", "f", "bytes=0-1"); err == nil || st != nil {
		t.Fatalf("boom stream=%v err=%v", st, err)
	}
	// Non-2xx is returned as a stream for caller classification (FR4 preview mapping).
	nf := fakeClient(func(r *http.Request) (*http.Response, error) { return respBytes(404, []byte("nope")), nil })
	st3, err := nf.OpenMedia(context.Background(), "t", "f", "")
	if err != nil || st3.StatusCode != 404 {
		t.Fatalf("404 stream = %+v err=%v", st3, err)
	}
	st3.Body.Close()
	if http.StatusNotFound != 404 {
		t.Fatal("sanity")
	}
}
