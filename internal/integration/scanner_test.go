package integration

import (
	"context"
	"fmt"
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// TC-IT-SCAN-*: FR6 durable BFS scanner against real Postgres + fake Google.

type rootSpec struct {
	id, parentID, entryType string // entryType FILE|FOLDER
}

func seedScanMigration(t *testing.T, e *env, mode string, roots []rootSpec) (migID, srcID, dstID string) {
	t.Helper()
	u := e.seedUser(t, "sub-scan-"+mode, "scan-"+mode+"@example.com", "Scan")
	src, _, _ := e.seedAccount(t, u.ID, "gsub-scan-src-"+mode, "src@gmail.com", scopeRO)
	dst, _, _ := e.seedAccount(t, u.ID, "gsub-scan-dst-"+mode, "dst@gmail.com", scopeFile)
	migID = seedMigrationRow(t, e, u.ID, src.ID, dst.ID, mode, "QUEUED")
	for _, r := range roots {
		if _, err := e.acctSvc.Pool.Exec(context.Background(), `
			INSERT INTO migration_items(migration_id, source_entry_id, source_parent_id,
				entry_type, selection_type, name, depth, copy_status)
			VALUES($1,$2,$3,$4,'SELECTED',$2,0,'PENDING')`,
			migID, r.id, r.parentID, r.entryType); err != nil {
			t.Fatalf("seed root row: %v", err)
		}
	}
	// scanner resolves source root via about.get on the source token.
	e.fake.mu.Lock()
	e.fake.aboutRootID = "ROOTSRC"
	e.fake.mu.Unlock()
	return migID, src.ID, dst.ID
}

func migState(t *testing.T, e *env, migID string) (status, scanStatus, phase, errCode string) {
	t.Helper()
	err := e.acctSvc.Pool.QueryRow(context.Background(),
		"SELECT status, scan_status, current_phase, COALESCE(last_error_code,'') FROM migrations WHERE id=$1", migID).
		Scan(&status, &scanStatus, &phase, &errCode)
	if err != nil {
		t.Fatalf("mig state: %v", err)
	}
	return
}

func folderFile(id, name, parent string) googledrive.File {
	return googledrive.File{ID: id, Name: name, MimeType: "application/vnd.google-apps.folder", Parents: []string{parent}}
}
func plainFile(id, name, parent string) googledrive.File {
	return googledrive.File{ID: id, Name: name, MimeType: "application/pdf", Size: sizep("10"), Parents: []string{parent}}
}

func TestIntegrationScannerPreserveFolderTree(t *testing.T) {
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "PRESERVE", []rootSpec{
		{id: "College", parentID: "ROOTSRC", entryType: "FOLDER"},
	})
	e.fake.setChildren("College", []googledrive.File{
		folderFile("Projects", "Projects", "College"),
		plainFile("resume", "resume.pdf", "College"),
	})
	e.fake.setChildren("Projects", []googledrive.File{
		plainFile("p1", "Project1.pdf", "Projects"),
	})
	runScannerSteps(t, e.scanner(), 50)
	status, scanStatus, phase, _ := migState(t, e, migID)
	if status != "IN_PROGRESS" || scanStatus != "COMPLETED" || phase != "FOLDER_CREATE" {
		t.Fatalf("final = %s/%s/%s want IN_PROGRESS/COMPLETED/FOLDER_CREATE (PRESERVE)", status, scanStatus, phase)
	}
	// Manifest: College SELECTED depth0, Projects+files DISCOVERED with parents.
	if sel := e.queryString(t, "SELECT selection_type||':'||entry_type||':'||depth::text FROM migration_items WHERE migration_id=$1 AND source_entry_id='College'", migID); sel != "SELECTED:FOLDER:0" {
		t.Fatalf("College row = %q", sel)
	}
	if sel := e.queryString(t, "SELECT selection_type FROM migration_items WHERE migration_id=$1 AND source_entry_id='p1'", migID); sel != "DISCOVERED" {
		t.Fatalf("p1 selection = %q", sel)
	}
	// parent_item_id chain: p1 -> Projects -> College.
	chain := e.queryStrings(t, `
		WITH RECURSIVE c AS (
			SELECT id, source_entry_id, parent_item_id FROM migration_items WHERE migration_id=$1 AND source_entry_id='p1'
			UNION ALL
			SELECT mi.id, mi.source_entry_id, mi.parent_item_id FROM migration_items mi JOIN c ON mi.id = c.parent_item_id
		) SELECT source_entry_id FROM c`, migID)
	if fmt.Sprint(chain) != "[p1 Projects College]" {
		t.Fatalf("BFS parent chain = %v want [p1 Projects College]", chain)
	}
	// Counters match actual inserted rows (FR6 §3.5).
	var totItems, totFiles, totFolders int64
	err := e.acctSvc.Pool.QueryRow(context.Background(),
		"SELECT total_items, total_files, total_folders FROM migrations WHERE id=$1", migID).Scan(&totItems, &totFiles, &totFolders)
	if err != nil {
		t.Fatal(err)
	}
	if totItems != 4 || totFiles != 2 || totFolders != 2 {
		t.Fatalf("counters = %d/%d/%d want 4/2/2", totItems, totFiles, totFolders)
	}
	// All scan tasks COMPLETED, nothing RUNNING left behind.
	if n := e.queryInt(t, "SELECT count(*) FROM migration_scan_tasks WHERE migration_id=$1 AND status != 'COMPLETED'", migID); n != 0 {
		t.Fatalf("non-completed tasks = %d", n)
	}
	// Generic wakeup outbox row (IDs only) for the next phase delegate.
	if n := e.queryInt(t, "SELECT count(*) FROM migration_outbox WHERE aggregate_id=$1 AND event_type='migration.work_requested'", migID); n != 1 {
		t.Fatalf("work_requested outbox rows = %d want 1", n)
	}
}

func TestIntegrationScannerLooseFilePreserveVsFlatten(t *testing.T) {
	// Loose nested file A/B/file.pdf: PRESERVE builds STRUCTURAL A,B chain;
	// FLATTEN records no structural rows. Same logical file set (FR6 S3).
	parent := func() {
	}
	_ = parent
	setupFake := func(e *env) {
		e.fake.addFile(folderFile("A", "A", "ROOTSRC"))
		e.fake.addFile(folderFile("B", "B", "A"))
		e.fake.addFile(plainFile("file1", "file.pdf", "B"))
	}
	// PRESERVE
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "PRESERVE", []rootSpec{{id: "file1", parentID: "B", entryType: "FILE"}})
	setupFake(e)
	runScannerSteps(t, e.scanner(), 50)
	_, scanStatus, phase, _ := migState(t, e, migID)
	if scanStatus != "COMPLETED" || phase != "FOLDER_CREATE" {
		t.Fatalf("preserve loose = scan=%s phase=%s", scanStatus, phase)
	}
	rows := e.queryStrings(t, "SELECT source_entry_id||':'||selection_type||':'||depth::text FROM migration_items WHERE migration_id=$1 ORDER BY depth, source_entry_id", migID)
	want := []string{"A:STRUCTURAL:0", "B:STRUCTURAL:1", "file1:SELECTED:2"}
	if fmt.Sprint(rows) != fmt.Sprint(want) {
		t.Fatalf("preserve rows = %v want %v", rows, want)
	}
	// Top structural row carries the concrete source root (never NULL/'').
	if p := e.queryString(t, "SELECT source_parent_id FROM migration_items WHERE migration_id=$1 AND source_entry_id='A'", migID); p != "ROOTSRC" {
		t.Fatalf("A source_parent = %q want ROOTSRC", p)
	}
	if p := e.queryString(t, "SELECT source_parent_id FROM migration_items WHERE migration_id=$1 AND source_entry_id='file1'", migID); p != "B" {
		t.Fatalf("file source_parent = %q want B (real parent retained)", p)
	}
	// FLATTEN (fresh DB state via new env/setup truncates).
	e2 := setup(t)
	mig2, _, _ := seedScanMigration(t, e2, "FLATTEN", []rootSpec{{id: "file1", parentID: "B", entryType: "FILE"}})
	setupFake(e2)
	runScannerSteps(t, e2.scanner(), 50)
	_, scanStatus, phase, _ = migState(t, e2, mig2)
	if scanStatus != "COMPLETED" || phase != "FILE_COPY" {
		t.Fatalf("flatten loose = scan=%s phase=%s want FILE_COPY (folder phase skipped)", scanStatus, phase)
	}
	if n := e2.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND selection_type='STRUCTURAL'", mig2); n != 0 {
		t.Fatalf("flatten structural rows = %d want 0", n)
	}
	if n := e2.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1", mig2); n != 1 {
		t.Fatalf("flatten rows = %d want just the file", n)
	}
}

func TestIntegrationScannerShortcutTrashedAndEmptyFolder(t *testing.T) {
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "PRESERVE", []rootSpec{
		{id: "Race", parentID: "ROOTSRC", entryType: "FOLDER"},
		{id: "EmptyDir", parentID: "ROOTSRC", entryType: "FOLDER"},
	})
	e.fake.setChildren("Race", []googledrive.File{
		{ID: "sc-fold", Name: "ShortcutFolder", MimeType: "application/vnd.google-apps.shortcut", Parents: []string{"Race"},
			ShortcutDetails: &googledrive.ShortcutDetails{TargetID: "Race", TargetMimeType: "application/vnd.google-apps.folder"}},
		{ID: "trashed-kid", Name: "gone.txt", MimeType: "text/plain", Trashed: true, Parents: []string{"Race"}},
		plainFile("real-1", "real.pdf", "Race"),
	})
	e.fake.setChildren("EmptyDir", nil)
	runScannerSteps(t, e.scanner(), 50)
	_, scanStatus, _, _ := migState(t, e, migID)
	if scanStatus != "COMPLETED" {
		t.Fatalf("scan = %s want COMPLETED", scanStatus)
	}
	// Shortcut: visible SKIPPED row, never traversed (no scan task for it).
	row := e.queryStrings(t, "SELECT entry_type||':'||copy_status||':'||COALESCE(skip_reason,'') FROM migration_items WHERE migration_id=$1 AND source_entry_id='sc-fold'", migID)
	if len(row) != 1 || row[0] != "SHORTCUT:SKIPPED:SHORTCUT_SKIPPED" {
		t.Fatalf("shortcut row = %v", row)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_scan_tasks WHERE migration_id=$1 AND source_folder_id='sc-fold'", migID); n != 0 {
		t.Fatalf("shortcut traversed: %d tasks for sc-fold", n)
	}
	// Trashed defensively excluded from the manifest (E11).
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND source_entry_id='trashed-kid'", migID); n != 0 {
		t.Fatalf("trashed item in manifest: %d", n)
	}
	// Empty folder completes with just its SELECTED row (E-empty deliverable).
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND source_entry_id='EmptyDir'", migID); n != 1 {
		t.Fatalf("empty folder row missing")
	}
	// Counters: Race, EmptyDir, sc-fold(SHORTCUT not file/folder), real-1.
	var totItems, totFiles, totFolders int64
	_ = e.acctSvc.Pool.QueryRow(context.Background(),
		"SELECT total_items, total_files, total_folders FROM migrations WHERE id=$1", migID).Scan(&totItems, &totFiles, &totFolders)
	if totItems != 4 || totFiles != 1 || totFolders != 2 {
		t.Fatalf("counters = %d/%d/%d want 4/1/2", totItems, totFiles, totFolders)
	}
}

func TestIntegrationScannerTransientRetryThenSuccess(t *testing.T) {
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "FLATTEN", []rootSpec{{id: "Flaky", parentID: "ROOTSRC", entryType: "FOLDER"}})
	e.fake.setChildren("Flaky", []googledrive.File{plainFile("flaky-1", "a.pdf", "Flaky")})
	// First listing of Flaky (page 1) fails 500 once.
	e.fake.mu.Lock()
	e.fake.listFail["Flaky|"] = 1
	e.fake.listFailCode["Flaky|"] = 500
	e.fake.mu.Unlock()
	sc := e.scanner()
	// Step through seed + first (failing) page attempt.
	for i := 0; i < 10; i++ {
		progressed, err := sc.Step(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !progressed {
			break
		}
	}
	// Task should be in RETRY_WAIT with the classified code, scan not complete
	// erroneously, and no manifest rows yet for the child.
	st := e.queryString(t, "SELECT status||':'||COALESCE(last_error_code,'') FROM migration_scan_tasks WHERE migration_id=$1 AND source_folder_id='Flaky'", migID)
	if st != "RETRY_WAIT:UPSTREAM_UNAVAILABLE" {
		t.Fatalf("after 500 task = %q want RETRY_WAIT:UPSTREAM_UNAVAILABLE", st)
	}
	// Simulate the backoff elapsing (next_retry_at in the past) — in prod the
	// clock does this; tests must not sleep 5s.
	e.exec(t, "UPDATE migration_scan_tasks SET next_retry_at = now() - interval '1 second' WHERE migration_id=$1", migID)
	runScannerSteps(t, sc, 50)
	_, scanStatus, phase, _ := migState(t, e, migID)
	if scanStatus != "COMPLETED" || phase != "FILE_COPY" {
		t.Fatalf("after retry = scan %s phase %s", scanStatus, phase)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND source_entry_id='flaky-1'", migID); n != 1 {
		t.Fatalf("flaky-1 rows = %d want exactly 1 (no dup after retry)", n)
	}
}

func TestIntegrationScannerPermanentFolderFailureBlocksPhase(t *testing.T) {
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "PRESERVE", []rootSpec{
		{id: "Good", parentID: "ROOTSRC", entryType: "FOLDER"},
		{id: "Bad", parentID: "ROOTSRC", entryType: "FOLDER"},
	})
	e.fake.setChildren("Good", []googledrive.File{plainFile("good-1", "g.pdf", "Good")})
	e.fake.mu.Lock()
	e.fake.listStatus["Bad"] = 403
	e.fake.mu.Unlock()
	runScannerSteps(t, e.scanner(), 50)
	status, scanStatus, _, _ := migState(t, e, migID)
	if status != "ACTION_REQUIRED" || scanStatus != "INCOMPLETE" {
		t.Fatalf("permanent failure final = %s/%s want ACTION_REQUIRED/INCOMPLETE (never proceed on partial inventory)", status, scanStatus)
	}
	// Sibling branch still maximised the known manifest (FR6 §3.4).
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND source_entry_id='good-1'", migID); n != 1 {
		t.Fatalf("good sibling rows = %d want 1", n)
	}
	code := e.queryString(t, "SELECT COALESCE(last_error_code,'') FROM migration_scan_tasks WHERE migration_id=$1 AND source_folder_id='Bad'", migID)
	if code != "PERMISSION_DENIED" {
		t.Fatalf("Bad task code = %q want PERMISSION_DENIED", code)
	}
	// phase must NOT have advanced to FOLDER_CREATE.
	if _, _, phase, _ := migState(t, e, migID); phase != "SCAN" {
		t.Fatalf("phase advanced despite failed scan: %s", phase)
	}
}

func TestIntegrationScannerInvalidPageTokenRestartsAndDedupes(t *testing.T) {
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "FLATTEN", []rootSpec{{id: "Big", parentID: "ROOTSRC", entryType: "FOLDER"}})
	// 150 children -> scanner pages at 100: page2 token invalidated once (400),
	// task restarts at page 1, upserts dedupe (E3/E10).
	kids := make([]googledrive.File, 150)
	for i := range kids {
		kids[i] = plainFile(fmt.Sprintf("kid-%03d", i), fmt.Sprintf("k%03d.pdf", i), "Big")
	}
	e.fake.setChildren("Big", kids)
	e.fake.mu.Lock()
	e.fake.listFail["Big|100"] = 1
	e.fake.listFailCode["Big|100"] = 400
	e.fake.mu.Unlock()
	sc := e.scanner()
	for i := 0; i < 20; i++ {
		progressed, err := sc.Step(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !progressed {
			break
		}
		// If the task parked in RETRY_WAIT (400 path uses retryDecision),
		// fast-forward its backoff so the test does not sleep.
		e.exec(t, "UPDATE migration_scan_tasks SET next_retry_at = now() - interval '1 second' WHERE migration_id=$1 AND status='RETRY_WAIT'", migID)
	}
	runScannerSteps(t, sc, 50)
	_, scanStatus, _, _ := migState(t, e, migID)
	if scanStatus != "COMPLETED" {
		t.Fatalf("scan after token restart = %s", scanStatus)
	}
	distinct := e.queryInt(t, "SELECT count(DISTINCT source_entry_id) FROM migration_items WHERE migration_id=$1", migID)
	total := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1", migID)
	if distinct != 151 || total != 151 { // Big folder + 150 kids, zero duplicates
		t.Fatalf("rows total=%d distinct=%d want 151/151 (restart must dedupe)", total, distinct)
	}
	var totItems int64
	_ = e.acctSvc.Pool.QueryRow(context.Background(), "SELECT total_items FROM migrations WHERE id=$1", migID).Scan(&totItems)
	if totItems != 151 {
		t.Fatalf("counter total_items=%d want 151 (replays must not inflate)", totItems)
	}
}

func TestIntegrationScannerOverlapResumeAndSeedFailures(t *testing.T) {
	// Overlapping roots: folder + a file inside it also SELECTED. The file
	// keeps SELECTED (never downgraded), one row total (FR6 E8).
	e := setup(t)
	migID, _, _ := seedScanMigration(t, e, "PRESERVE", []rootSpec{
		{id: "College", parentID: "ROOTSRC", entryType: "FOLDER"},
		{id: "resume", parentID: "College", entryType: "FILE"},
	})
	e.fake.addFile(folderFile("College", "College", "ROOTSRC")) // ancestor walk needs College metadata
	e.fake.setChildren("College", []googledrive.File{
		plainFile("resume", "resume.pdf", "College"),
		plainFile("other", "other.pdf", "College"),
	})
	// Worker #1 does only the seed step, then "crashes" (new instance resumes).
	sc1 := e.scanner()
	progressed, err := sc1.Step(context.Background())
	if err != nil || !progressed {
		t.Fatalf("seed step = %v,%v", progressed, err)
	}
	sc2 := e.scanner()
	runScannerSteps(t, sc2, 50)
	if sel := e.queryString(t, "SELECT selection_type FROM migration_items WHERE migration_id=$1 AND source_entry_id='resume'", migID); sel != "SELECTED" {
		t.Fatalf("overlap file selection = %q want SELECTED (not downgraded)", sel)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migration_items WHERE migration_id=$1 AND source_entry_id='resume'", migID); n != 1 {
		t.Fatalf("overlap rows = %d want 1", n)
	}
	_, scanStatus, _, _ := migState(t, e, migID)
	if scanStatus != "COMPLETED" {
		t.Fatalf("resumed scan = %s", scanStatus)
	}

	// Root resolution failure: about.get returns no rootFolderId (FR7 E8):
	// ACTION_REQUIRED with SOURCE_ROOT_UNKNOWN, no tasks seeded.
	e2 := setup(t)
	mig2, _, _ := seedScanMigration(t, e2, "FLATTEN", []rootSpec{{id: "f1", parentID: "ROOTSRC", entryType: "FILE"}})
	e2.fake.mu.Lock()
	e2.fake.aboutRootID = ""
	e2.fake.mu.Unlock()
	runScannerSteps(t, e2.scanner(), 10)
	status, scanStatus, _, code := migState(t, e2, mig2)
	if status != "ACTION_REQUIRED" || scanStatus != "INCOMPLETE" || code != "SOURCE_ROOT_UNKNOWN" {
		t.Fatalf("root-unknown = %s/%s code=%q", status, scanStatus, code)
	}

	// Broken PRESERVE ancestor chain (deleted parent folder): seed fails
	// ANCESTOR_UNAVAILABLE, scan INCOMPLETE; FLATTEN same file is fine.
	e3 := setup(t)
	mig3, _, _ := seedScanMigration(t, e3, "PRESERVE", []rootSpec{{id: "file1", parentID: "GhostDir", entryType: "FILE"}})
	// GhostDir deliberately absent from fake metadata -> GetScanFile 404.
	runScannerSteps(t, e3.scanner(), 10)
	status, scanStatus, _, code = migState(t, e3, mig3)
	if status != "ACTION_REQUIRED" || scanStatus != "INCOMPLETE" || code != "ANCESTOR_UNAVAILABLE" {
		t.Fatalf("broken chain = %s/%s code=%q want ACTION_REQUIRED/INCOMPLETE/ANCESTOR_UNAVAILABLE", status, scanStatus, code)
	}
}
