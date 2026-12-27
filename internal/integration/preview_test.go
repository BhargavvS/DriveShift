package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// TC-IT-PREVIEW-*: FR4 §3.6 streaming rules end-to-end (caps configured in
// helpers: text 1024B, pdf/stream 4096B).

func previewURL(accID, fileID, extra string) string {
	return "/api/v1/accounts/" + accID + "/files/" + fileID + "/preview" + extra
}

func repeatByte(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

func TestIntegrationPreviewTextTruncationAndDisposition(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	e.fake.addFile(googledrive.File{ID: "txt-big", Name: "big.txt", MimeType: "text/plain", Size: sizep("2000"), Parents: []string{"root"}})
	e.fake.addFile(googledrive.File{ID: "txt-small", Name: "small.txt", MimeType: "text/plain", Size: sizep("5"), Parents: []string{"root"}})
	e.fake.addFile(googledrive.File{ID: "json-1", Name: "data.json", MimeType: "application/json", Size: sizep("7"), Parents: []string{"root"}})
	e.fake.mu.Lock()
	e.fake.mediaBody["txt-big"] = repeatByte('a', 2000)
	e.fake.mediaBody["txt-small"] = []byte("hello")
	e.fake.mediaBody["json-1"] = []byte(`{"a":1}`)
	e.fake.mu.Unlock()
	// Over-cap text: truncated at cap with header + flag, never a 413 (FR4 table).
	rec := e.do(t, "GET", previewURL(accID, "txt-big", ""), tok, nil)
	if rec.Code != 200 || len(rec.Body.Bytes()) != 1024 {
		t.Fatalf("big text = %d len=%d", rec.Code, rec.Body.Len())
	}
	if rec.Header().Get("X-Preview-Truncated") != "true" {
		t.Fatalf("missing truncation header: %v", rec.Header())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("nosniff required on every preview")
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") || !strings.Contains(cd, "big.txt") {
		t.Fatalf("text disposition = %q", cd)
	}
	// Exactly-at-cap text is NOT truncated. (Fake body 1024 bytes.)
	e.fake.addFile(googledrive.File{ID: "txt-exact", Name: "exact.txt", MimeType: "text/plain", Size: sizep("1024")})
	e.fake.mu.Lock()
	e.fake.mediaBody["txt-exact"] = repeatByte('b', 1024)
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", previewURL(accID, "txt-exact", ""), tok, nil)
	if rec.Header().Get("X-Preview-Truncated") == "true" || len(rec.Body.Bytes()) != 1024 {
		t.Fatalf("exact-cap = %d len=%d trunc=%q", rec.Code, len(rec.Body.Bytes()), rec.Header().Get("X-Preview-Truncated"))
	}
	// Small text: full body, no truncation flag.
	rec = e.do(t, "GET", previewURL(accID, "txt-small", ""), tok, nil)
	if rec.Code != 200 || rec.Body.String() != "hello" || rec.Header().Get("X-Preview-Truncated") != "" {
		t.Fatalf("small text = %d %q", rec.Code, rec.Body.String())
	}
	// JSON served as text/plain (never executed/sniffed as JSON by browsers).
	rec = e.do(t, "GET", previewURL(accID, "json-1", ""), tok, nil)
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("json served ct = %q", ct)
	}
	// Explicit download of text: attachment, full bounded body.
	rec = e.do(t, "GET", previewURL(accID, "txt-small", "?disposition=download"), tok, nil)
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("download disposition = %q", cd)
	}
	// Invalid disposition value -> 400 before any upstream media call.
	before := e.fake.mediaCalls
	rec = e.do(t, "GET", previewURL(accID, "txt-small", "?disposition=execute"), tok, nil)
	if rec.Code != 400 || errCode(t, rec) != "VALIDATION_ERROR" {
		t.Fatalf("bad disposition = %d %q", rec.Code, rec.Body.String())
	}
	if e.fake.mediaCalls != before {
		t.Fatal("bad disposition reached Google media")
	}
}

func TestIntegrationPreviewStreamTypesAndRanges(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	seedMedia := func(id, name, mime string, size int, body []byte) {
		e.fake.addFile(googledrive.File{ID: id, Name: name, MimeType: mime, Size: sizep(strconv.Itoa(size)), Parents: []string{"root"}})
		e.fake.mu.Lock()
		e.fake.mediaBody[id] = body
		e.fake.mu.Unlock()
	}
	seedMedia("pdf-1", "doc.pdf", "application/pdf", 100, repeatByte('p', 100))
	seedMedia("vid-1", "clip.mp4", "video/mp4", 1000, repeatByte('v', 1000))
	seedMedia("png-1", "pic.png", "image/png", 50, repeatByte('i', 50))
	seedMedia("svg-1", "icon.svg", "image/svg+xml", 50, repeatByte('s', 50))
	seedMedia("zip-1", "archive.zip", "application/zip", 50, repeatByte('z', 50))
	seedMedia("exe-1", "innocent.pdf", "application/x-msdownload", 50, repeatByte('M', 50))
	// PDF inline stream, Accept-Ranges advertised.
	rec := e.do(t, "GET", previewURL(accID, "pdf-1", ""), tok, nil)
	if rec.Code != 200 || len(rec.Body.Bytes()) != 100 {
		t.Fatalf("pdf = %d len=%d", rec.Code, len(rec.Body.Bytes()))
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("pdf accept-ranges = %q", rec.Header().Get("Accept-Ranges"))
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") {
		t.Fatalf("pdf disposition = %q", cd)
	}
	// Video range inside cap: 416-free 206 with sliced body + Content-Range.
	e.fake.mu.Lock()
	e.fake.lastRange = ""
	e.fake.mu.Unlock()
	req := newReqWithRange("GET", previewURL(accID, "vid-1", ""), tok, "bytes=10-19")
	rec = serve(e, req)
	if rec.Code != 206 || rec.Body.String() != strings.Repeat("v", 10) {
		t.Fatalf("video range = %d bodylen=%d %q", rec.Code, len(rec.Body.Bytes()), rec.Body.String())
	}
	if cr := rec.Header().Get("Content-Range"); cr != "bytes 10-19/1000" {
		t.Fatalf("content-range = %q", cr)
	}
	// Open-ended range resolves against known size, clamped by cap is far away here.
	req = newReqWithRange("GET", previewURL(accID, "vid-1", ""), tok, "bytes=990-")
	rec = serve(e, req)
	if rec.Code != 206 || len(rec.Body.Bytes()) != 10 {
		t.Fatalf("open range = %d len=%d", rec.Code, len(rec.Body.Bytes()))
	}
	// Suffix range normalized to explicit start-end before upstream.
	req = newReqWithRange("GET", previewURL(accID, "vid-1", ""), tok, "bytes=-5")
	rec = serve(e, req)
	if rec.Code != 206 || len(rec.Body.Bytes()) != 5 || e.fake.lastRange != "bytes=995-999" {
		t.Fatalf("suffix = %d len=%d upstreamRange=%q", rec.Code, len(rec.Body.Bytes()), e.fake.lastRange)
	}
	// Range beyond cap (start > pdfCap-1=4095): 416-class JSON, zero media calls.
	before := e.fake.mediaCalls
	req = newReqWithRange("GET", previewURL(accID, "vid-1", ""), tok, "bytes=5000-6000")
	rec = serve(e, req)
	if rec.Code != 416 || errCode(t, rec) != "RANGE_NOT_SATISFIABLE" {
		t.Fatalf("beyond-cap range = %d %q", rec.Code, rec.Body.String())
	}
	if e.fake.mediaCalls != before {
		t.Fatal("beyond-cap range reached Google")
	}
	// Multi-range and garbage ranges -> 416.
	for _, h := range []string{"bytes=0-10,20-30", "bytes=abc", "items=0-10", "bytes=50-10"} {
		req = newReqWithRange("GET", previewURL(accID, "vid-1", ""), tok, h)
		rec = serve(e, req)
		if rec.Code != 416 {
			t.Fatalf("range %q = %d want 416", h, rec.Code)
		}
	}
	// Image inline; SVG forced to attachment (scriptable, FR4 §3.6).
	rec = e.do(t, "GET", previewURL(accID, "png-1", ""), tok, nil)
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") {
		t.Fatalf("png disposition = %q", cd)
	}
	rec = e.do(t, "GET", previewURL(accID, "svg-1", ""), tok, nil)
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("svg disposition = %q want attachment", cd)
	}
	// ZIP: controlled download only; asking inline is a typed 422.
	rec = e.do(t, "GET", previewURL(accID, "zip-1", ""), tok, nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("zip = %d disp=%q", rec.Code, rec.Header().Get("Content-Disposition"))
	}
	rec = e.do(t, "GET", previewURL(accID, "zip-1", "?disposition=inline"), tok, nil)
	if rec.Code != 422 || errCode(t, rec) != "PREVIEW_UNSUPPORTED" {
		t.Fatalf("zip inline = %d %q", rec.Code, rec.Body.String())
	}
	// MIME spoofing (E14): file NAMED .pdf but typed executable -> served by
	// Drive mimeType as attachment, content-type from upstream mime.
	rec = e.do(t, "GET", previewURL(accID, "exe-1", ""), tok, nil)
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("exe disposition = %q", cd)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/x-msdownload" {
		t.Fatalf("exe ct = %q (extension must not win)", ct)
	}
}

func newReqWithRange(method, path, token, rangeHdr string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.AddCookie(&http.Cookie{Name: "driveshift_session", Value: token})
	req.Header.Set("Range", rangeHdr)
	req.Header.Set("Origin", "http://frontend.test")
	return req
}

func serve(e *env, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// codeOf returns (status, error.code or "") tolerating non-JSON bodies.
func codeOf(rec *httptest.ResponseRecorder) (int, string) {
	ec := ""
	var m map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &m) == nil {
		if errObj, ok := m["error"].(map[string]any); ok {
			ec, _ = errObj["code"].(string)
		}
	}
	return rec.Code, ec
}

func TestIntegrationPreviewCapsPreStream(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	// Binary image over the 1024B cap by metadata size: 413 with ZERO media calls.
	e.fake.addFile(googledrive.File{ID: "img-huge", Name: "huge.png", MimeType: "image/png", Size: sizep("5000")})
	e.fake.mu.Lock()
	e.fake.mediaBody["img-huge"] = repeatByte('i', 5000)
	e.fake.mu.Unlock()
	before := e.fake.mediaCalls
	rec := e.do(t, "GET", previewURL(accID, "img-huge", ""), tok, nil)
	if rec.Code != 413 || errCode(t, rec) != "PREVIEW_TOO_LARGE" {
		t.Fatalf("huge image = %d %q", rec.Code, rec.Body.String())
	}
	if e.fake.mediaCalls != before {
		t.Fatal("oversized preview streamed bytes before rejecting")
	}
	// Same file WITH a range inside the cap -> sliced 206 serves fine.
	req := newReqWithRange("GET", previewURL(accID, "img-huge", ""), tok, "bytes=0-99")
	rec = serve(e, req)
	if rec.Code != 206 || len(rec.Body.Bytes()) != 100 {
		t.Fatalf("ranged huge = %d len=%d", rec.Code, len(rec.Body.Bytes()))
	}
	// Unknown-size file whose upstream Content-Length exceeds cap -> 413
	// before any byte reaches the client (integration: recorder stays empty
	// of media bytes; error is JSON).
	e.fake.addFile(googledrive.File{ID: "img-unk", Name: "unk.png", MimeType: "image/png"}) // no size
	e.fake.mu.Lock()
	e.fake.mediaBody["img-unk"] = repeatByte('u', 5000)
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", previewURL(accID, "img-unk", ""), tok, nil)
	if rec.Code != 413 {
		t.Fatalf("unknown-size huge = %d len=%d", rec.Code, len(rec.Body.Bytes()))
	}
}

func TestIntegrationPreviewTypeGatesAndUpstreamErrors(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	e.fake.addFile(googledrive.File{ID: "folder-1", Name: "Folder", MimeType: "application/vnd.google-apps.folder"})
	e.fake.addFile(googledrive.File{ID: "sc-1", Name: "Link", MimeType: "application/vnd.google-apps.shortcut"})
	e.fake.addFile(googledrive.File{ID: "trashed-2", Name: "gone.txt", MimeType: "text/plain", Trashed: true})
	e.fake.addFile(googledrive.File{ID: "draw-1", Name: "Drawing", MimeType: "application/vnd.google-apps.drawing"})
	get := func(path string) (int, string) {
		rec := e.do(t, "GET", path, tok, nil)
		return codeOf(rec)
	}
	if code, ec := get(previewURL(accID, "folder-1", "")); code != 422 || ec != "PREVIEW_UNSUPPORTED" {
		t.Fatalf("folder preview = %d %s", code, ec)
	}
	if code, _ := get(previewURL(accID, "sc-1", "")); code != 422 {
		t.Fatalf("shortcut preview = %d want 422", code)
	}
	if code, _ := get(previewURL(accID, "trashed-2", "")); code != 404 {
		t.Fatalf("trashed preview = %d want 404", code)
	}
	if code, _ := get(previewURL(accID, "no-such-file", "")); code != 404 {
		t.Fatalf("unknown preview = %d want 404", code)
	}
	if code, _ := get(previewURL(accID, "draw-1", "")); code != 422 {
		t.Fatalf("drawing (native non-exportable) = %d want 422", code)
	}
	// Upstream media status mapping (FR4 §3.6 errors).
	e.fake.addFile(googledrive.File{ID: "vid-err", Name: "v.mp4", MimeType: "video/mp4", Size: sizep("10")})
	e.fake.mu.Lock()
	e.fake.mediaBody["vid-err"] = repeatByte('v', 10)
	e.fake.mediaStatus["vid-err"] = 403
	e.fake.mu.Unlock()
	if code, ec := get(previewURL(accID, "vid-err", "")); code != 403 || ec != "FORBIDDEN" {
		t.Fatalf("media 403 = %d %s", code, ec)
	}
	e.fake.mu.Lock()
	e.fake.mediaStatus["vid-err"] = 416
	e.fake.mu.Unlock()
	if code, ec := get(previewURL(accID, "vid-err", "")); code != 416 || ec != "RANGE_NOT_SATISFIABLE" {
		t.Fatalf("media 416 = %d %s", code, ec)
	}
	e.fake.mu.Lock()
	e.fake.mediaStatus["vid-err"] = 404
	e.fake.mu.Unlock()
	if code, _ := get(previewURL(accID, "vid-err", "")); code != 404 {
		t.Fatalf("media 404 = %d", code)
	}
	e.fake.mu.Lock()
	e.fake.mediaStatus["vid-err"] = 401
	e.fake.mu.Unlock()
	if code, ec := get(previewURL(accID, "vid-err", "")); code != 409 || ec != "ACCOUNT_REAUTH_REQUIRED" {
		t.Fatalf("media 401 = %d %s want 409 reauth", code, ec)
	}
	// Filename sanitisation over HTTP: hostile name cannot inject headers;
	// dots-only name falls back to download<ext>.
	e.fake.addFile(googledrive.File{ID: "evil-1", Name: "a\"\r\nX-Injected: 1.pdf", MimeType: "application/pdf", Size: sizep("3")})
	e.fake.mu.Lock()
	e.fake.mediaBody["evil-1"] = []byte("pdf")
	e.fake.mu.Unlock()
	rec := e.do(t, "GET", previewURL(accID, "evil-1", ""), tok, nil)
	cd := rec.Header().Get("Content-Disposition")
	if strings.ContainsAny(cd, "\r\n") || strings.Count(cd, "\"") != 2 {
		t.Fatalf("hostile filename survived: %q", cd)
	}
	e.fake.addFile(googledrive.File{ID: "dots-1", Name: "...", MimeType: "application/pdf", Size: sizep("3")})
	e.fake.mu.Lock()
	e.fake.mediaBody["dots-1"] = []byte("pdf")
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", previewURL(accID, "dots-1", ""), tok, nil)
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="download.pdf"`) {
		t.Fatalf("dots-name disposition = %q want download.pdf fallback", cd)
	}
	// Cross-user preview: Bob cannot preview Alice's account file (404).
	bob := e.seedUser(t, "sub-prev-bob", "pb@example.com", "PB")
	tokBob := e.seedSession(t, bob.ID)
	rec = e.do(t, "GET", previewURL(accID, "pdf-1", ""), tokBob, nil)
	if rec.Code != 404 {
		t.Fatalf("cross-user preview = %d want 404", rec.Code)
	}
}

func TestIntegrationPreviewNativeExportAllowlist(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	e.fake.addFile(googledrive.File{ID: "gdoc-1", Name: "Doc", MimeType: "application/vnd.google-apps.document"})
	e.fake.addFile(googledrive.File{ID: "gsheet-1", Name: "Sheet", MimeType: "application/vnd.google-apps.spreadsheet"})
	e.fake.addFile(googledrive.File{ID: "bin-1", Name: "bin.dat", MimeType: "application/octet-stream", Size: sizep("3")})
	e.fake.mu.Lock()
	e.fake.exportBody = []byte("exported-content")
	e.fake.mu.Unlock()
	// Default export is PDF, inline stream.
	rec := e.do(t, "GET", previewURL(accID, "gdoc-1", ""), tok, nil)
	if rec.Code != 200 || rec.Body.String() != "exported-content" {
		t.Fatalf("doc default export = %d %q", rec.Code, rec.Body.String())
	}
	if e.fake.lastExportMime != "application/pdf" {
		t.Fatalf("default export mime = %q want application/pdf", e.fake.lastExportMime)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") {
		t.Fatalf("pdf export disposition = %q", cd)
	}
	// Allowed text export -> text preview path (inline, full small body).
	rec = e.do(t, "GET", previewURL(accID, "gdoc-1", "?exportMimeType=text/plain"), tok, nil)
	if rec.Code != 200 || e.fake.lastExportMime != "text/plain" {
		t.Fatalf("doc text export = %d mime=%q", rec.Code, e.fake.lastExportMime)
	}
	// Allowed Office export -> controlled download (attachment).
	rec = e.do(t, "GET", previewURL(accID, "gsheet-1", "?exportMimeType=application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"), tok, nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("sheet xlsx export = %d disp=%q", rec.Code, rec.Header().Get("Content-Disposition"))
	}
	// Unsupported combos rejected BEFORE any upstream export call (E/§3.6).
	for _, tc := range []struct{ path, wantCode string }{
		{previewURL(accID, "gdoc-1", "?exportMimeType=text/csv"), "PREVIEW_EXPORT_UNSUPPORTED"},        // csv is Sheets-only
		{previewURL(accID, "gsheet-1", "?exportMimeType=text/plain"), "PREVIEW_EXPORT_UNSUPPORTED"},    // plain is Docs/Slides
		{previewURL(accID, "gdoc-1", "?exportMimeType=application/zip"), "PREVIEW_EXPORT_UNSUPPORTED"}, // never allowlisted
		{previewURL(accID, "bin-1", "?exportMimeType=application/pdf"), "PREVIEW_EXPORT_UNSUPPORTED"},  // export param on non-native
	} {
		before := e.fake.exportCalls
		rec := e.do(t, "GET", tc.path, tok, nil)
		if rec.Code != 422 || errCode(t, rec) != tc.wantCode {
			t.Fatalf("%s = %d %q", tc.path, rec.Code, rec.Body.String())
		}
		if e.fake.exportCalls != before {
			t.Fatalf("%s reached the Google export endpoint (must validate pre-upstream)", tc.path)
		}
	}
	// Oversized export (Content-Length > pdf cap) -> 413, no partial body.
	e.fake.mu.Lock()
	e.fake.exportBody = repeatByte('x', 5000)
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", previewURL(accID, "gdoc-1", ""), tok, nil)
	if rec.Code != 413 || errCode(t, rec) != "PREVIEW_TOO_LARGE" {
		t.Fatalf("huge export = %d %q", rec.Code, rec.Body.String())
	}
	// Upstream export failure -> 502-class (generic upstream error).
	e.fake.mu.Lock()
	e.fake.exportBody = []byte("x")
	e.fake.exportStatus = 500
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", previewURL(accID, "gdoc-1", ""), tok, nil)
	if rec.Code != 502 {
		t.Fatalf("export 500 = %d %q want 502", rec.Code, rec.Body.String())
	}
}
