package integration

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/auth"
)

// TC-IT-MIG-*: FR9 migration creation + preflight creation gate (HTTP +
// service, real Postgres + fake Google). FR10 worker execution of the
// created QUEUED job is covered by the scanner suite.

type migFixture struct {
	user   *auth.User
	tok    string
	srcID  string
	dstID  string
	srcAt  string
	dstAt  string
	dstSub string
}

func migSetup(t *testing.T, e *env) migFixture {
	t.Helper()
	u := e.seedUser(t, "sub-mig", "mig@example.com", "Mig")
	tok := e.seedSession(t, u.ID)
	src, srcAt, _ := e.seedAccount(t, u.ID, "gsub-mig-src", "src@gmail.com", scopeRO)
	dst, dstAt, _ := e.seedAccount(t, u.ID, "gsub-mig-dst", "dst@gmail.com", scopeFile)
	e.fake.mu.Lock()
	e.fake.aboutRootID = "DROOT"
	e.fake.mu.Unlock()
	return migFixture{user: u, tok: tok, srcID: src.ID, dstID: dst.ID, srcAt: srcAt, dstAt: dstAt, dstSub: "gsub-mig-dst"}
}

func createBody(fx migFixture, mode string, items string) string {
	return fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":%q,"selectedItems":[%s]}`,
		fx.srcID, fx.dstID, mode, items)
}

func createMig(t *testing.T, e *env, fx migFixture, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	hdr := map[string]string{}
	if key != "" {
		hdr["Idempotency-Key"] = key
	}
	return e.doFull(t, "POST", "/api/v1/migrations", fx.tok, []byte(body), hdr)
}

func newUUID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func TestIntegrationCreateMigrationHappyIdempotentConcurrent(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	e.fake.addFile(googledrive.File{ID: "rootfile", Name: "real-name.pdf", MimeType: "application/pdf", Size: sizep("123"), Md5Checksum: "md5real", Parents: []string{"ROOTSRC"}})
	e.fake.addFile(googledrive.File{ID: "rootfolder", Name: "College", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}})
	body := createBody(fx, "PRESERVE", `{"id":"rootfile","type":"FILE","name":"HACKED.pdf","size":"999999"},{"id":"rootfolder","type":"FOLDER"}`)
	key := newUUID(1)
	rec := createMig(t, e, fx, key, body)
	if rec.Code != 202 {
		t.Fatalf("create = %d %q", rec.Code, rec.Body.String())
	}
	m := mustJSON(t, rec)
	migID, _ := m["migrationId"].(string)
	if migID == "" || m["status"] != "QUEUED" || m["currentPhase"] != "SCAN" || m["createdAt"] == nil {
		t.Fatalf("create body = %v", m)
	}
	// Atomic artifacts: migration + SELECTED root rows (server-fetched
	// metadata, client "HACKED" name/size ignored) + outbox event (FR9 §3.2).
	if got := e.queryString(t, "SELECT destination_folder_id||':'||status||':'||current_phase||':'||scan_status FROM migrations WHERE id=$1", migID); got != "DROOT:QUEUED:SCAN:PENDING" {
		t.Fatalf("migration row = %q", got)
	}
	name := e.queryString(t, "SELECT name FROM migration_items WHERE migration_id=$1 AND source_entry_id='rootfile'", migID)
	if name != "real-name.pdf" {
		t.Fatalf("client metadata trusted! stored name = %q", name)
	}
	size := e.queryInt(t, "SELECT source_size_bytes FROM migration_items WHERE migration_id=$1 AND source_entry_id='rootfile'", migID)
	if size != 123 {
		t.Fatalf("stored size = %d want server-fetched 123", size)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND selection_type='SELECTED'", migID); n != 2 {
		t.Fatalf("root rows = %d want 2", n)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_outbox WHERE aggregate_id=$1 AND event_type='migration.created'", migID); n != 1 {
		t.Fatalf("outbox rows = %d want 1", n)
	}
	// Idempotent replay: same key+body -> same 202, nothing duplicated.
	rec = createMig(t, e, fx, key, body)
	if rec.Code != 202 || mustJSON(t, rec)["migrationId"] != migID {
		t.Fatalf("replay = %d %q", rec.Code, rec.Body.String())
	}
	// Same key, semantically identical but reordered items + options spelled
	// as defaults -> still a replay (canonical fingerprint: sorted ids).
	body2 := fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[{"id":"rootfolder","type":"FOLDER"},{"id":"rootfile","type":"FILE"}],"options":{"verifyChecksumsWhenAvailable":true,"includeShortcuts":false,"sourceCleanup":"KEEP_SOURCE"}}`, fx.srcID, fx.dstID)
	rec = createMig(t, e, fx, key, body2)
	if rec.Code != 202 || mustJSON(t, rec)["migrationId"] != migID {
		t.Fatalf("canonical replay = %d %q", rec.Code, rec.Body.String())
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migrations"); n != 1 {
		t.Fatalf("replays created duplicates: %d migrations", n)
	}
	// Same key + different body (mode flip) -> 409 IDEMPOTENCY_CONFLICT.
	rec = createMig(t, e, fx, key, createBody(fx, "FLATTEN", `{"id":"rootfile","type":"FILE"}`))
	if rec.Code != 409 || errCode(t, rec) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("key reuse diff body = %d %q", rec.Code, rec.Body.String())
	}
	// Duplicate selected IDs in one request dedupe to one root row (FR5).
	key2 := newUUID(2)
	rec = createMig(t, e, fx, key2, createBody(fx, "FLATTEN", `{"id":"rootfile","type":"FILE"},{"id":"rootfile","type":"FILE"}`))
	if rec.Code != 202 {
		t.Fatalf("dup-items create = %d %q", rec.Code, rec.Body.String())
	}
	mig2 := mustJSON(t, rec)["migrationId"].(string)
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1", mig2); n != 1 {
		t.Fatalf("dup root rows = %d want 1", n)
	}
	// Concurrent duplicates: exactly one migration wins, all callers get it.
	key3 := newUUID(3)
	body3 := createBody(fx, "PRESERVE", `{"id":"rootfile","type":"FILE"}`)
	const n = 8
	codes := make([]int, n)
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := createMig(t, e, fx, key3, body3)
			codes[i] = rec.Code
			var mm map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &mm)
			ids[i], _ = mm["migrationId"].(string)
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if codes[i] != 202 {
			t.Fatalf("concurrent %d = %d", i, codes[i])
		}
		if ids[i] != ids[0] || ids[i] == "" {
			t.Fatalf("concurrent ids diverge: %v", ids)
		}
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_idempotency_keys WHERE idempotency_key=$1", key3); n != 1 {
		t.Fatalf("idempotency rows for concurrent key = %d want 1", n)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migrations m JOIN migration_idempotency_keys k ON k.migration_id=m.id WHERE k.idempotency_key=$1", key3); n != 1 {
		t.Fatalf("concurrent migrations created = %d want exactly 1", n)
	}
	// Missing / malformed key and malformed JSON -> 400, nothing created.
	before := e.queryInt(t, "SELECT count(*) FROM migrations")
	if rec := createMig(t, e, fx, "", body3); rec.Code != 400 {
		t.Fatalf("missing key = %d", rec.Code)
	}
	if rec := createMig(t, e, fx, "not-a-uuid", body3); rec.Code != 400 || errCode(t, rec) != "VALIDATION_ERROR" {
		t.Fatalf("malformed key = %d %q", rec.Code, rec.Body.String())
	}
	rec = e.doFull(t, "POST", "/api/v1/migrations", fx.tok, []byte(`{broken`), map[string]string{"Idempotency-Key": newUUID(9)})
	if rec.Code != 400 {
		t.Fatalf("broken json = %d", rec.Code)
	}
	if after := e.queryInt(t, "SELECT count(*) FROM migrations"); after != before {
		t.Fatalf("rejected creates left rows: %d -> %d", before, after)
	}
	// Wrong Origin -> 403; unauthenticated -> 401 (guards before handler).
	rec = e.doFull(t, "POST", "/api/v1/migrations", fx.tok, []byte(body3), map[string]string{"Idempotency-Key": newUUID(10), "Origin": "http://evil.test"})
	if rec.Code != 403 {
		t.Fatalf("evil origin create = %d", rec.Code)
	}
	rec = e.doFull(t, "POST", "/api/v1/migrations", "", []byte(body3), map[string]string{"Idempotency-Key": newUUID(11)})
	if rec.Code != 401 {
		t.Fatalf("unauth create = %d", rec.Code)
	}
}

func TestIntegrationCreateMigrationValidationMatrix(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	e.fake.addFile(googledrive.File{ID: "goodfile", Name: "good.pdf", MimeType: "application/pdf", Parents: []string{"ROOTSRC"}})
	e.fake.addFile(googledrive.File{ID: "goodfolder", Name: "Fold", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}})
	e.fake.addFile(googledrive.File{ID: "trashedfile", Name: "t.pdf", MimeType: "application/pdf", Trashed: true, Parents: []string{"ROOTSRC"}})
	e.fake.addFile(googledrive.File{ID: "shortcut1", Name: "sc", MimeType: "application/vnd.google-apps.shortcut", Parents: []string{"ROOTSRC"}})
	countMigs := func() int64 { return e.queryInt(t, "SELECT count(*) FROM migrations") }
	seq := 100
	key := func() string { seq++; return newUUID(seq) }
	expect := func(name string, body string, wantStatus int, wantCode string) {
		t.Helper()
		before := countMigs()
		rec := createMig(t, e, fx, key(), body)
		if rec.Code != wantStatus {
			t.Fatalf("%s = %d want %d (%q)", name, rec.Code, wantStatus, rec.Body.String())
		}
		if wantCode != "" && errCode(t, rec) != wantCode {
			t.Fatalf("%s code = %s want %s (%q)", name, errCode(t, rec), wantCode, rec.Body.String())
		}
		if after := countMigs(); after != before && !(wantStatus == 202) {
			t.Fatalf("%s created a migration on rejection (%d -> %d)", name, before, after)
		}
	}
	goodItems := `{"id":"goodfile","type":"FILE"}`
	// Shape (400).
	expect("bad mode", createBody(fx, "preserve", goodItems), 400, "VALIDATION_ERROR")
	expect("empty selection", createBody(fx, "PRESERVE", ``), 400, "VALIDATION_ERROR")
	expect("bad item type", createBody(fx, "PRESERVE", `{"id":"goodfile","type":"SHORTCUT"}`), 400, "VALIDATION_ERROR")
	expect("blank item id", createBody(fx, "PRESERVE", `{"id":" ","type":"FILE"}`), 400, "VALIDATION_ERROR")
	expect("dest folder supplied", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"destinationFolderId":"somefolder","folderStructure":"PRESERVE","selectedItems":[%s]}`, fx.srcID, fx.dstID, goodItems), 400, "VALIDATION_ERROR")
	expect("includeShortcuts true", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s],"options":{"includeShortcuts":true}}`, fx.srcID, fx.dstID, goodItems), 400, "VALIDATION_ERROR")
	expect("bad sourceCleanup", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s],"options":{"sourceCleanup":"DELETE"}}`, fx.srcID, fx.dstID, goodItems), 400, "VALIDATION_ERROR")
	// Over-cap selection (1001 explicit roots, FR9 step 1).
	big := ""
	for i := 0; i < 1001; i++ {
		if i > 0 {
			big += ","
		}
		big += fmt.Sprintf(`{"id":"f%d","type":"FILE"}`, i)
	}
	expect("over 1000 roots", createBody(fx, "PRESERVE", big), 400, "VALIDATION_ERROR")
	// Accounts (404 / 422).
	expect("src not owned", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s]}`, newUUID(777), fx.dstID, goodItems), 404, "NOT_FOUND")
	expect("dst not owned", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s]}`, fx.srcID, newUUID(778), goodItems), 404, "NOT_FOUND")
	expect("src==dst same account", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s]}`, fx.srcID, fx.srcID, goodItems), 422, "VALIDATION_ERROR")
	// Destination-only account as source / readonly-only as destination.
	dstOnlyAsSrc := fx.dstID
	expect("dst-only as source", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s]}`, dstOnlyAsSrc, fx.dstID, goodItems), 422, "VALIDATION_ERROR")
	expect("readonly as destination", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s]}`, fx.srcID, fx.srcID, goodItems), 422, "VALIDATION_ERROR")
	// REAUTH_REQUIRED source (status flip) -> 422 reconnect guidance.
	e.exec(t, "UPDATE connected_accounts SET status='REAUTH_REQUIRED' WHERE id=$1", fx.srcID)
	expect("reauth source", createBody(fx, "PRESERVE", goodItems), 422, "VALIDATION_ERROR")
	e.exec(t, "UPDATE connected_accounts SET status='ACTIVE' WHERE id=$1", fx.srcID)
	// Identical Google identity on both sides (two rows, same sub) -> 422.
	u2acc, _, _ := e.seedAccount(t, fx.user.ID, "gsub-mig-src", "src@gmail.com", scopeFile) // same sub as src, dest-capable row
	expect("same google identity both sides", fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[%s]}`, fx.srcID, u2acc.ID, goodItems), 422, "VALIDATION_ERROR")
	// Roots (422 UNPROCESSABLE_SELECTION, all offenders named together).
	expect("root trashed", createBody(fx, "PRESERVE", `{"id":"trashedfile","type":"FILE"}`), 422, "UNPROCESSABLE_SELECTION")
	expect("root gone", createBody(fx, "PRESERVE", `{"id":"no-such-root","type":"FILE"}`), 422, "UNPROCESSABLE_SELECTION")
	expect("type mismatch", createBody(fx, "PRESERVE", `{"id":"goodfile","type":"FOLDER"}`), 422, "UNPROCESSABLE_SELECTION")
	// Multiple invalid roots collected in ONE response (never fail-on-first).
	before := countMigs()
	rec := createMig(t, e, fx, key(), createBody(fx, "PRESERVE", `{"id":"trashedfile","type":"FILE"},{"id":"goodfile","type":"FILE"},{"id":"no-such-root","type":"FILE"}`))
	if rec.Code != 422 {
		t.Fatalf("multi-invalid = %d %q", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	if !containsAll(bodyStr, []string{"trashedfile", "no-such-root"}) {
		t.Fatalf("multi-invalid must name every offending root: %q", bodyStr)
	}
	if containsAll(bodyStr, []string{`"itemId":"goodfile"`}) {
		t.Fatalf("valid root wrongly blamed: %q", bodyStr)
	}
	if countMigs() != before {
		t.Fatal("multi-invalid created a migration")
	}
	// Unshared root (destination denied): whole request rejected naming the
	// destination email to share with (D-01 / Scenario 2).
	e.fake.mu.Lock()
	e.fake.deniedByTok[fx.dstAt+"|goodfolder"] = true
	e.fake.mu.Unlock()
	rec = createMig(t, e, fx, key(), createBody(fx, "PRESERVE", `{"id":"goodfile","type":"FILE"},{"id":"goodfolder","type":"FOLDER"}`))
	if rec.Code != 422 || errCode(t, rec) != "UNPROCESSABLE_SELECTION" {
		t.Fatalf("unshared = %d %q", rec.Code, rec.Body.String())
	}
	if !containsAll(rec.Body.String(), []string{"goodfolder", "dst@gmail.com"}) {
		t.Fatalf("unshared must name root + destination email: %q", rec.Body.String())
	}
	if countMigs() != before {
		t.Fatal("unshared created a migration (partial scope must never queue)")
	}
	e.fake.mu.Lock()
	delete(e.fake.deniedByTok, fx.dstAt+"|goodfolder")
	e.fake.mu.Unlock()
	// All-shortcut selection rejected; shortcut+valid accepted with SKIPPED row.
	expect("all shortcuts", createBody(fx, "PRESERVE", `{"id":"shortcut1","type":"FILE"}`), 422, "UNPROCESSABLE_SELECTION")
	rec = createMig(t, e, fx, key(), createBody(fx, "PRESERVE", `{"id":"shortcut1","type":"FILE"},{"id":"goodfile","type":"FILE"}`))
	if rec.Code != 202 {
		t.Fatalf("shortcut+valid = %d %q", rec.Code, rec.Body.String())
	}
	migID := mustJSON(t, rec)["migrationId"].(string)
	if row := e.queryString(t, "SELECT entry_type||':'||copy_status FROM migration_items WHERE migration_id=$1 AND source_entry_id='shortcut1'", migID); row != "SHORTCUT:SKIPPED" {
		t.Fatalf("shortcut root row = %q want SHORTCUT:SKIPPED", row)
	}
	// Google 500 during root validation -> 502 retryable, nothing created;
	// retry with SAME key after recovery succeeds (no idempotency record left).
	e.fake.mu.Lock()
	e.fake.fileStatus["goodfile"] = 500
	e.fake.mu.Unlock()
	retryKey := key()
	before = countMigs()
	rec = createMig(t, e, fx, retryKey, createBody(fx, "PRESERVE", goodItems))
	if rec.Code != 502 || errCode(t, rec) != "UPSTREAM_UNAVAILABLE" {
		t.Fatalf("google 500 = %d %q", rec.Code, rec.Body.String())
	}
	if countMigs() != before {
		t.Fatal("502 left a migration behind")
	}
	e.fake.mu.Lock()
	delete(e.fake.fileStatus, "goodfile")
	e.fake.mu.Unlock()
	rec = createMig(t, e, fx, retryKey, createBody(fx, "PRESERVE", goodItems))
	if rec.Code != 202 {
		t.Fatalf("same-key retry after 502 = %d %q", rec.Code, rec.Body.String())
	}
	// Destination root resolution failure -> 502, nothing created (FR7 E8).
	e.fake.mu.Lock()
	e.fake.aboutRootID = ""
	e.fake.mu.Unlock()
	before = countMigs()
	rec = createMig(t, e, fx, key(), createBody(fx, "PRESERVE", goodItems))
	if rec.Code != 502 {
		t.Fatalf("empty dst root = %d %q", rec.Code, rec.Body.String())
	}
	if countMigs() != before {
		t.Fatal("root-resolution failure created a migration")
	}
	e.fake.mu.Lock()
	e.fake.aboutRootID = "DROOT"
	e.fake.mu.Unlock()
}

func containsAll(s string, subs []string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestIntegrationCreateThenScanEndToEnd(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	// Tree: College/{Projects/p1.pdf, resume.pdf}
	e.fake.addFile(googledrive.File{ID: "College", Name: "College", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}})
	e.fake.setChildren("College", []googledrive.File{
		folderFile("Projects", "Projects", "College"),
		plainFile("resume", "resume.pdf", "College"),
	})
	e.fake.setChildren("Projects", []googledrive.File{plainFile("p1", "Project1.pdf", "Projects")})
	// Note: fake aboutRootID is DROOT (destination); scanner resolves the
	// SOURCE root via the source token's About call — same fake constant is
	// used for both here, so source top-level parent normalizes to DROOT.
	// That is a fake limitation, not product behavior (real Google returns
	// each account's own root). Assertions below avoid depending on it.
	rec := createMig(t, e, fx, newUUID(42), createBody(fx, "PRESERVE", `{"id":"College","type":"FOLDER"}`))
	if rec.Code != 202 {
		t.Fatalf("e2e create = %d %q", rec.Code, rec.Body.String())
	}
	migID := mustJSON(t, rec)["migrationId"].(string)
	runScannerSteps(t, e.scanner(), 50)
	status, _, phase, _ := migState(t, e, migID)
	if status != "IN_PROGRESS" || phase != "FOLDER_CREATE" {
		t.Fatalf("e2e after scan = %s phase=%s (want IN_PROGRESS/FOLDER_CREATE)", status, phase)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1", migID); n != 4 {
		t.Fatalf("e2e manifest rows = %d want 4 (College, Projects, resume, p1)", n)
	}
	// FLATTEN variant goes straight to FILE_COPY.
	e2 := setup(t)
	fx2 := migSetup(t, e2)
	e2.fake.addFile(googledrive.File{ID: "College", Name: "College", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}})
	e2.fake.setChildren("College", []googledrive.File{plainFile("resume", "resume.pdf", "College")})
	rec = createMig(t, e2, fx2, newUUID(43), createBody(fx2, "FLATTEN", `{"id":"College","type":"FOLDER"}`))
	if rec.Code != 202 {
		t.Fatalf("e2e flatten create = %d %q", rec.Code, rec.Body.String())
	}
	mig2 := mustJSON(t, rec)["migrationId"].(string)
	runScannerSteps(t, e2.scanner(), 50)
	if _, _, phase, _ := migState(t, e2, mig2); phase != "FILE_COPY" {
		t.Fatalf("flatten e2e phase = %s want FILE_COPY", phase)
	}
}
