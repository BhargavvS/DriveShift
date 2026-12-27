package integration

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// TC-IT-STORAGE/BROWSE/PREVIEW-*: FR3 + FR4 over HTTP with fake Google.

func strp2(s string) *string { return &s }
func sizep(s string) *string { return &s }

func TestIntegrationStorageEndpointMatrix(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-store", "store@example.com", "Store")
	tok := e.seedSession(t, u.ID)
	acc, at, _ := e.seedAccount(t, u.ID, "gsub-store", "store@gmail.com", scopeRO)
	get := func(id string) (int, map[string]any) {
		rec := e.do(t, "GET", "/api/v1/accounts/"+id+"/storage", tok, nil)
		var m map[string]any
		if rec.Code == 200 {
			m = mustJSON(t, rec)
		}
		return rec.Code, m
	}
	// Normal numbers (fake default quota).
	code, m := get(acc.ID)
	if code != 200 {
		t.Fatalf("storage = %d", code)
	}
	if m["quotaBytesTotal"] != "15000000000" || m["quotaBytesUsed"] != "8200000000" ||
		m["quotaBytesUsedInDrive"] != "7900000000" || m["quotaBytesUsedTrash"] != "300000000" ||
		m["quotaBytesFree"] != "6800000000" || m["unlimited"] != false || m["overQuota"] != false ||
		m["retrievedAt"] == nil || m["storageAvailable"] != true {
		t.Fatalf("storage body = %v", m)
	}
	// Byte fields must be JSON strings, never numbers (E8 JS precision).
	rec := e.do(t, "GET", "/api/v1/accounts/"+acc.ID+"/storage", tok, nil)
	if strings.Contains(rec.Body.String(), `"quotaBytesTotal":15000000000`) {
		t.Fatal("quotaBytesTotal emitted as number")
	}
	// Unlimited (-1): nulls, never negative (E1).
	e.fake.mu.Lock()
	e.fake.storageByToken[at] = googledrive.StorageQuota{Limit: "-1", Usage: "100", UsageInDrive: "90", UsageTrash: "10"}
	e.fake.mu.Unlock()
	code, m = get(acc.ID)
	if code != 200 || m["unlimited"] != true || m["quotaBytesTotal"] != nil || m["quotaBytesFree"] != nil || m["quotaBytesUsed"] != "100" {
		t.Fatalf("unlimited = %d %v", code, m)
	}
	// Over quota: clamp free to "0" + flag (E2).
	e.fake.mu.Lock()
	e.fake.storageByToken[at] = googledrive.StorageQuota{Limit: "100", Usage: "250"}
	e.fake.mu.Unlock()
	code, m = get(acc.ID)
	if code != 200 || m["quotaBytesFree"] != "0" || m["overQuota"] != true {
		t.Fatalf("overquota = %d %v", code, m)
	}
	// Scope denied (drive.file style 403, E6): degraded 200, storageAvailable=false.
	e.fake.mu.Lock()
	e.fake.storageStatusByTok[at] = 403
	e.fake.mu.Unlock()
	code, m = get(acc.ID)
	if code != 200 || m["storageAvailable"] != false || m["quotaBytesTotal"] != nil {
		t.Fatalf("403-degraded = %d %v", code, m)
	}
	e.fake.mu.Lock()
	delete(e.fake.storageStatusByTok, at)
	e.fake.mu.Unlock()
	// Transient 500 twice then success via adapter bounded retry (E7).
	e.fake.mu.Lock()
	e.fake.storageFailTimes[at] = 2
	delete(e.fake.storageByToken, at)
	e.fake.mu.Unlock()
	code, m = get(acc.ID)
	if code != 200 || m["quotaBytesTotal"] != "15000000000" {
		t.Fatalf("flaky storage = %d %v", code, m)
	}
	// 401 from Google: 409 ACCOUNT_REAUTH_REQUIRED, account marked REAUTH.
	e.fake.mu.Lock()
	e.fake.storageStatusByTok[at] = 401
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", "/api/v1/accounts/"+acc.ID+"/storage", tok, nil)
	if rec.Code != 409 || errCode(t, rec) != "ACCOUNT_REAUTH_REQUIRED" {
		t.Fatalf("401 storage = %d %q", rec.Code, rec.Body.String())
	}
	if st := e.queryString(t, "SELECT status FROM connected_accounts WHERE id=$1", acc.ID); st != "REAUTH_REQUIRED" {
		t.Fatalf("status after 401 = %q", st)
	}
	// Other user's account -> 404 (checked before any Google call).
	other := e.seedUser(t, "sub-store2", "s2@example.com", "S2")
	tok2 := e.seedSession(t, other.ID)
	rec = e.do(t, "GET", "/api/v1/accounts/"+acc.ID+"/storage", tok2, nil)
	if rec.Code != 404 {
		t.Fatalf("foreign storage = %d", rec.Code)
	}
	// Disconnected account -> 409 (no fabricated numbers, E4).
	acc2, _, _ := e.seedAccount(t, u.ID, "gsub-store2", "s2@gmail.com", scopeRO)
	rec = e.do(t, "DELETE", "/api/v1/accounts/"+acc2.ID, tok, []byte(`{"confirm":true}`))
	if rec.Code != 200 {
		t.Fatalf("disconnect = %d %q", rec.Code, rec.Body.String())
	}
	rec = e.do(t, "GET", "/api/v1/accounts/"+acc2.ID+"/storage", tok, nil)
	if rec.Code != 409 || errCode(t, rec) != "ACCOUNT_REAUTH_REQUIRED" {
		t.Fatalf("disconnected storage = %d %q", rec.Code, rec.Body.String())
	}
}

// browseFixture seeds a source account whose fake Drive root contains the
// given items (children of "") plus per-folder children.
func browseFixture(t *testing.T, e *env) (tok string, accID string, at string) {
	t.Helper()
	u := e.seedUser(t, "sub-browse", "browse@example.com", "Browse")
	tok = e.seedSession(t, u.ID)
	acc, at2, _ := e.seedAccount(t, u.ID, "gsub-browse", "browse@gmail.com", scopeRO)
	return tok, acc.ID, at2
}

func rootItems() []googledrive.File {
	return []googledrive.File{
		{ID: "folder-college", Name: "College", MimeType: "application/vnd.google-apps.folder", Parents: []string{"root"}},
		{ID: "file-resume", Name: "resume.pdf", MimeType: "application/pdf", Size: sizep("204800"), Parents: []string{"root"}, ModifiedTime: "2026-12-18T12:00:00Z"},
		{ID: "file-doc", Name: "Notes", MimeType: "application/vnd.google-apps.document", Parents: []string{"root"}},
		{ID: "sc-team", Name: "Team Shared", MimeType: "application/vnd.google-apps.shortcut", Parents: []string{"root"},
			ShortcutDetails: &googledrive.ShortcutDetails{TargetID: "folder-college", TargetMimeType: "application/vnd.google-apps.folder"}},
	}
}

func TestIntegrationBrowseListAndPaging(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	e.fake.setChildren("", rootItems())
	e.fake.setChildren("folder-college", []googledrive.File{
		{ID: "file-proj", Name: "Project1.pdf", MimeType: "application/pdf", Size: sizep("10"), Parents: []string{"folder-college"}},
	})
	// Page 1 of root (pageSize=2): opaque cursor, folder/file types derived.
	rec := e.do(t, "GET", "/api/v1/accounts/"+accID+"/files?pageSize=2", tok, nil)
	if rec.Code != 200 {
		t.Fatalf("list p1 = %d %q", rec.Code, rec.Body.String())
	}
	page1 := mustJSON(t, rec)
	items1 := page1["items"].([]any)
	if len(items1) != 2 {
		t.Fatalf("p1 items = %v", items1)
	}
	cursor, _ := page1["nextCursor"].(string)
	if cursor == "" {
		t.Fatal("expected nextCursor on page 1")
	}
	// The raw Google page token ("2" from the fake) must not be the cursor,
	// and the cursor must not contain readable item names (encrypted).
	if cursor == "2" || strings.Contains(cursor, "College") || strings.Contains(cursor, "resume") {
		t.Fatalf("cursor not opaque: %q", cursor)
	}
	first := items1[0].(map[string]any)
	if first["type"] != "FOLDER" {
		t.Fatalf("first type = %v", first)
	}
	second := items1[1].(map[string]any)
	if second["type"] != "FILE" || second["sizeBytes"] != "204800" {
		t.Fatalf("second = %v", second)
	}
	// Page 2 via cursor: remaining items, native size null, shortcut flagged.
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/files?pageSize=2&cursor="+url.QueryEscape(cursor), tok, nil)
	if rec.Code != 200 {
		t.Fatalf("list p2 = %d %q", rec.Code, rec.Body.String())
	}
	page2 := mustJSON(t, rec)
	items2 := page2["items"].([]any)
	if len(items2) != 2 {
		t.Fatalf("p2 items = %v", items2)
	}
	third := items2[0].(map[string]any)
	if third["sizeBytes"] != nil {
		t.Fatalf("native doc size must be null (E12): %v", third)
	}
	fourth := items2[1].(map[string]any)
	if fourth["type"] != "SHORTCUT" || fourth["shortcutTargetId"] != "folder-college" {
		t.Fatalf("shortcut item = %v", fourth)
	}
	if page2["nextCursor"] != nil {
		t.Fatalf("last page nextCursor = %v want null", page2["nextCursor"])
	}
	// Folder navigation: parentId switches the listing.
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/files?parentId=folder-college", tok, nil)
	items := mustJSON(t, rec)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "file-proj" {
		t.Fatalf("folder items = %v", items)
	}
	// Empty folder: explicit empty page, not an error (E1).
	e.fake.setChildren("folder-empty", nil)
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/files?parentId=folder-empty", tok, nil)
	if rec.Code != 200 {
		t.Fatalf("empty folder = %d", rec.Code)
	}
	m := mustJSON(t, rec)
	if len(m["items"].([]any)) != 0 || m["nextCursor"] != nil {
		t.Fatalf("empty page = %v", m)
	}
}

func TestIntegrationBrowseValidationCapabilityAndUpstream(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-bv", "bv@example.com", "BV")
	tok := e.seedSession(t, u.ID)
	src, _, _ := e.seedAccount(t, u.ID, "gsub-bv-src", "bvsrc@gmail.com", scopeRO)
	dstOnly, _, _ := e.seedAccount(t, u.ID, "gsub-bv-dst", "bvdst@gmail.com", scopeFile)
	e.fake.setChildren("", rootItems())
	// pageSize abuse (E10).
	for path, want := range map[string]int{
		"/api/v1/accounts/" + src.ID + "/files?pageSize=0":          400,
		"/api/v1/accounts/" + src.ID + "/files?pageSize=-1":         400,
		"/api/v1/accounts/" + src.ID + "/files?pageSize=abc":        400,
		"/api/v1/accounts/" + src.ID + "/files?orderBy=bogus":       400,
		"/api/v1/accounts/" + src.ID + "/files?orderBy=name%20desc": 400,
	} {
		rec := e.do(t, "GET", path, tok, nil)
		if rec.Code != want {
			t.Fatalf("%s = %d want %d (%q)", path, rec.Code, want, rec.Body.String())
		}
	}
	// pageSize >100 clamps to 100 at Google (assert the fake saw 100).
	rec := e.do(t, "GET", "/api/v1/accounts/"+src.ID+"/files?pageSize=9999", tok, nil)
	if rec.Code != 200 || e.fake.lastListSize != "100" {
		t.Fatalf("clamp = %d saw pageSize %q", rec.Code, e.fake.lastListSize)
	}
	// Every allowlisted orderBy passes through; fake records it.
	for _, ob := range []string{"name", "modifiedTime%20desc", "folder,name", "folder,modifiedTime%20desc"} {
		rec := e.do(t, "GET", "/api/v1/accounts/"+src.ID+"/files?orderBy="+ob, tok, nil)
		if rec.Code != 200 {
			t.Fatalf("orderBy %s = %d", ob, rec.Code)
		}
	}
	// Destination-only account cannot browse as source (403 FORBIDDEN).
	rec = e.do(t, "GET", "/api/v1/accounts/"+dstOnly.ID+"/files", tok, nil)
	if rec.Code != 403 || errCode(t, rec) != "FORBIDDEN" {
		t.Fatalf("dst-only browse = %d %q", rec.Code, rec.Body.String())
	}
	rec = e.do(t, "GET", "/api/v1/accounts/"+dstOnly.ID+"/search?q=x", tok, nil)
	if rec.Code != 403 {
		t.Fatalf("dst-only search = %d", rec.Code)
	}
	// Upstream classifications for folder listing.
	e.fake.mu.Lock()
	e.fake.listStatus["folder-gone"] = 404
	e.fake.listStatus["folder-denied"] = 403
	e.fake.listStatus["folder-churned"] = 400
	e.fake.listStatus["folder-sick"] = 500
	e.fake.mu.Unlock()
	for folder, want := range map[string]int{"folder-gone": 404, "folder-denied": 403, "folder-churned": 400, "folder-sick": 502} {
		rec := e.do(t, "GET", "/api/v1/accounts/"+src.ID+"/files?parentId="+folder, tok, nil)
		if rec.Code != want {
			t.Fatalf("parent %s = %d want %d (%q)", folder, rec.Code, want, rec.Body.String())
		}
		if folder == "folder-churned" && errCode(t, rec) != "PAGE_TOKEN_INVALID" {
			t.Fatalf("google-invalidated token must map to PAGE_TOKEN_INVALID: %q", rec.Body.String())
		}
	}
	// REAUTH account (dead refresh): browse -> 409.
	e.exec(t, "UPDATE connected_accounts SET status='REAUTH_REQUIRED', token_expires_at=now()-interval '1 minute' WHERE id=$1", src.ID)
	e.fake.mu.Lock()
	e.fake.refreshStatus = 400
	e.fake.mu.Unlock()
	rec = e.do(t, "GET", "/api/v1/accounts/"+src.ID+"/files", tok, nil)
	if rec.Code != 409 || errCode(t, rec) != "ACCOUNT_REAUTH_REQUIRED" {
		t.Fatalf("reauth browse = %d %q", rec.Code, rec.Body.String())
	}
	e.fake.mu.Lock()
	e.fake.refreshStatus = 0
	e.fake.mu.Unlock()
}

func TestIntegrationBrowseCursorAbuseMatrix(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-cur", "cur@example.com", "Cur")
	tok := e.seedSession(t, u.ID)
	accA, _, _ := e.seedAccount(t, u.ID, "gsub-cur-a", "cura@gmail.com", scopeRO)
	accB, _, _ := e.seedAccount(t, u.ID, "gsub-cur-b", "curb@gmail.com", scopeRO)
	e.fake.setChildren("", rootItems())
	e.fake.setChildren("folder-college", []googledrive.File{
		{ID: "x1", Name: "x1.pdf", MimeType: "application/pdf", Parents: []string{"folder-college"}},
		{ID: "x2", Name: "x2.pdf", MimeType: "application/pdf", Parents: []string{"folder-college"}},
	})
	getCursor := func(path string) string {
		rec := e.do(t, "GET", path, tok, nil)
		if rec.Code != 200 {
			t.Fatalf("seed cursor path %s = %d %q", path, rec.Code, rec.Body.String())
		}
		c, _ := mustJSON(t, rec)["nextCursor"].(string)
		if c == "" {
			t.Fatalf("no cursor for %s", path)
		}
		return c
	}
	listCursor := getCursor(fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&orderBy=name", accA.ID))
	bad := func(name, path string) {
		t.Helper()
		rec := e.do(t, "GET", path, tok, nil)
		if rec.Code != 400 || errCode(t, rec) != "PAGE_TOKEN_INVALID" {
			t.Fatalf("%s = %d %q want 400 PAGE_TOKEN_INVALID", name, rec.Code, rec.Body.String())
		}
	}
	// Tampered cursor (flip one character mid-string).
	tampered := []byte(listCursor)
	tampered[len(tampered)/2] ^= 1
	bad("tampered", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&cursor=%s", accA.ID, url.QueryEscape(string(tampered))))
	// Cross-account replay.
	bad("cross-account", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&cursor=%s", accB.ID, url.QueryEscape(listCursor)))
	// Cross-operation: LIST cursor on SEARCH.
	bad("list->search", fmt.Sprintf("/api/v1/accounts/%s/search?q=e&pageSize=2&cursor=%s", accA.ID, url.QueryEscape(listCursor)))
	// Different parent context.
	bad("other-parent", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&parentId=folder-college&cursor=%s", accA.ID, url.QueryEscape(listCursor)))
	// Different pageSize / orderBy context.
	bad("other-pagesize", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=3&cursor=%s", accA.ID, url.QueryEscape(listCursor)))
	bad("other-orderby", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&orderBy=folder,name&cursor=%s", accA.ID, url.QueryEscape(listCursor)))
	// Garbage + oversized.
	bad("garbage", fmt.Sprintf("/api/v1/accounts/%s/files?cursor=!!!", accA.ID))
	bad("oversized", fmt.Sprintf("/api/v1/accounts/%s/files?cursor=%s", accA.ID, strings.Repeat("A", 5000)))
	// SEARCH cursor replayed with edited query text.
	searchCursor := getCursor(fmt.Sprintf("/api/v1/accounts/%s/search?q=e&pageSize=2", accA.ID))
	bad("search-edited-q", fmt.Sprintf("/api/v1/accounts/%s/search?q=other&pageSize=2&cursor=%s", accA.ID, url.QueryEscape(searchCursor)))
	// The untouched cursor still works (no false rejects).
	rec := e.do(t, "GET", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&orderBy=name&cursor=%s", accA.ID, url.QueryEscape(listCursor)), tok, nil)
	if rec.Code != 200 {
		t.Fatalf("valid cursor = %d %q", rec.Code, rec.Body.String())
	}
	// Cross-user: Bob learns Alice's cursor but cannot use his own id path
	// (ownership 404 comes first); with Alice's session path it would be AAD.
	bob := e.seedUser(t, "sub-cur-bob", "cb@example.com", "CB")
	tokBob := e.seedSession(t, bob.ID)
	rec = e.do(t, "GET", fmt.Sprintf("/api/v1/accounts/%s/files?pageSize=2&cursor=%s", accA.ID, url.QueryEscape(listCursor)), tokBob, nil)
	if rec.Code != 404 {
		t.Fatalf("cross-user cursor path = %d want 404", rec.Code)
	}
}

func TestIntegrationSearchEscapingAndPaging(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	e.fake.setChildren("", []googledrive.File{
		{ID: "s1", Name: `a'b\c report.pdf`, MimeType: "application/pdf", Parents: []string{"root"}},
		{ID: "s2", Name: "quarterly report.xlsx", MimeType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Parents: []string{"root"}},
		{ID: "s3", Name: "unrelated.txt", MimeType: "text/plain", Parents: []string{"root"}},
	})
	// Quotes/backslashes: escaped in the Drive query, never raw (FR4 E9).
	rec := e.do(t, "GET", "/api/v1/accounts/"+accID+"/search?q="+url.QueryEscape(`a'b\c`), tok, nil)
	if rec.Code != 200 {
		t.Fatalf("search escape = %d %q", rec.Code, rec.Body.String())
	}
	wantQ := `name contains 'a\'b\\c' and trashed = false`
	if e.fake.lastListQ != wantQ {
		t.Fatalf("drive q = %q want %q", e.fake.lastListQ, wantQ)
	}
	items := mustJSON(t, rec)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "s1" {
		t.Fatalf("escape search items = %v", items)
	}
	// Fixed ordering name (recorded by fake) + name-contains semantics.
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/search?q=REPORT&pageSize=1", tok, nil)
	if e.fake.lastListOrd != "name" {
		t.Fatalf("search orderBy = %q want fixed name", e.fake.lastListOrd)
	}
	items = mustJSON(t, rec)["items"].([]any)
	// Case-insensitive contains in fake; real Google name-contains is also
	// case-insensitive for the term. Both report files match over 2 pages.
	cursor, _ := mustJSON(t, rec)["nextCursor"].(string)
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/search?q=REPORT&pageSize=1&cursor="+url.QueryEscape(cursor), tok, nil)
	items2 := mustJSON(t, rec)["items"].([]any)
	if len(items)+len(items2) != 2 {
		t.Fatalf("search paging total = %d+%d", len(items), len(items2))
	}
	// Validation: empty/blank/overlong/control-char queries (FR4 §3.5).
	for _, q := range []string{"", "%20%20", url.QueryEscape(strings.Repeat("x", 201)), url.QueryEscape("a\nb")} {
		rec := e.do(t, "GET", "/api/v1/accounts/"+accID+"/search?q="+q, tok, nil)
		if rec.Code != 400 || errCode(t, rec) != "VALIDATION_ERROR" {
			t.Fatalf("q=%q = %d %q", q, rec.Code, rec.Body.String())
		}
	}
	// No hits -> explicit empty page (E1), parents[] present on hits (location).
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/search?q=zzz-no-hit", tok, nil)
	m := mustJSON(t, rec)
	if len(m["items"].([]any)) != 0 || m["nextCursor"] != nil {
		t.Fatalf("no-hit page = %v", m)
	}
	rec = e.do(t, "GET", "/api/v1/accounts/"+accID+"/search?q=unrelated", tok, nil)
	it := mustJSON(t, rec)["items"].([]any)[0].(map[string]any)
	if parents, ok := it["parents"].([]any); !ok || len(parents) != 1 || parents[0] != "root" {
		t.Fatalf("search parents = %v", it["parents"])
	}
}

func TestIntegrationFileMetadataMatrix(t *testing.T) {
	e := setup(t)
	tok, accID, _ := browseFixture(t, e)
	e.fake.setChildren("", rootItems())
	e.fake.addFile(googledrive.File{ID: "trashed-1", Name: "gone.pdf", MimeType: "application/pdf", Trashed: true, Parents: []string{"root"}})
	e.fake.mu.Lock()
	e.fake.fileStatus["denied-meta"] = 403
	e.fake.mu.Unlock()
	e.fake.addFile(googledrive.File{ID: "denied-meta", Name: "secret.pdf", MimeType: "application/pdf"})
	get := func(id string) (int, map[string]any) {
		rec := e.do(t, "GET", "/api/v1/accounts/"+accID+"/files/"+id, tok, nil)
		var m map[string]any
		if rec.Code == 200 {
			m = mustJSON(t, rec)
		}
		return rec.Code, m
	}
	code, m := get("file-doc")
	if code != 200 || m["sizeBytes"] != nil || m["trashed"] != false || m["type"] != "FILE" {
		t.Fatalf("native meta = %d %v", code, m)
	}
	code, m = get("sc-team")
	if code != 200 || m["type"] != "SHORTCUT" || m["shortcutTargetId"] != "folder-college" || m["shortcutTargetMimeType"] != "application/vnd.google-apps.folder" {
		t.Fatalf("shortcut meta = %d %v", code, m)
	}
	// Trashed by direct ID -> 404 (FR4 §3.4), unknown -> 404, denied -> 403.
	if code, _ := get("trashed-1"); code != 404 {
		t.Fatalf("trashed meta = %d want 404", code)
	}
	if code, _ := get("no-such-id"); code != 404 {
		t.Fatalf("unknown meta = %d want 404", code)
	}
	rec := e.do(t, "GET", "/api/v1/accounts/"+accID+"/files/denied-meta", tok, nil)
	if rec.Code != 403 || errCode(t, rec) != "FORBIDDEN" {
		t.Fatalf("denied meta = %d %q", rec.Code, rec.Body.String())
	}
	// Duplicate names in one folder both resolve by ID (E5).
	e.fake.setChildren("folder-dup", []googledrive.File{
		{ID: "dup-1", Name: "same.pdf", MimeType: "application/pdf", Parents: []string{"folder-dup"}},
		{ID: "dup-2", Name: "same.pdf", MimeType: "application/pdf", Parents: []string{"folder-dup"}},
	})
	for _, id := range []string{"dup-1", "dup-2"} {
		if code, m := get(id); code != 200 || m["id"] != id || m["name"] != "same.pdf" {
			t.Fatalf("dup %s = %d %v", id, code, m)
		}
	}
}
