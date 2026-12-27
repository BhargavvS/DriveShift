package scanner

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"driveshift/internal/adapters/googledrive"
)

// TC-SCAN-UNIT-*: FR6 pure planning (planSeed/planPage/retry classification).

func seqIDs() func() string {
	n := 0
	return func() string { n++; return fmt.Sprintf("id-%d", n) }
}

func strptr(s string) *string { return &s }

func TestEntryTypeAndFirstParent(t *testing.T) {
	if entryType(folderMimeType) != "FOLDER" || entryType(shortcutMimeType) != "SHORTCUT" ||
		entryType("application/pdf") != "FILE" || entryType("") != "FILE" {
		t.Fatal("entryType wrong")
	}
	if firstParent([]string{"p1", "p2"}, "fb") != "p1" {
		t.Fatal("first parent must win (FR6 E4)")
	}
	if firstParent(nil, "fb") != "fb" || firstParent([]string{""}, "fb") != "fb" || firstParent([]string{}, "fb") != "fb" {
		t.Fatal("fallback wrong: top-level items normalise to concrete root, never empty")
	}
}

func TestParseHelpers(t *testing.T) {
	if parseSize(nil) != nil {
		t.Fatal("nil size")
	}
	good := "42"
	if v := parseSize(&good); v == nil || *v != 42 {
		t.Fatalf("42 = %v", v)
	}
	bad := "notanumber"
	if parseSize(&bad) != nil {
		t.Fatal("bad size must be nil")
	}
	neg := "-5"
	if v := parseSize(&neg); v == nil || *v != -5 {
		t.Fatalf("neg size = %v (preserved; callers treat as-reported)", v)
	}
	if parseModified("") != nil || parseModified("garbage") != nil {
		t.Fatal("bad modified must be nil")
	}
	tm := parseModified("2026-12-20T10:00:00Z")
	if tm == nil || tm.Year() != 2026 {
		t.Fatalf("modified = %v", tm)
	}
	if strPtrOrNil("") != nil || *strPtrOrNil("x") != "x" {
		t.Fatal("strPtrOrNil wrong")
	}
	if nullIfEmpty("") != nil || *nullIfEmpty("v") != "v" {
		t.Fatal("nullIfEmpty wrong")
	}
}

func TestFromAdapterAndRowFromMeta(t *testing.T) {
	sz := "99"
	f := &googledrive.File{ID: "f1", Name: "n.pdf", MimeType: "application/pdf", Size: &sz, Md5Checksum: "md5x",
		ModifiedTime: "2026-01-01T00:00:00Z", Parents: []string{"p"}, WebViewLink: "https://wv", Trashed: false}
	m := fromAdapter(f)
	if m.Shortcut || m.MD5 != "md5x" || m.WebView != "https://wv" {
		t.Fatalf("meta = %+v", m)
	}
	row := rowFromMeta(m, "row1", "p", "parentSrc", selectionDiscovered, 3)
	if row.CopyStatus != "PENDING" || row.SkipReason != nil || row.EntryType != "FILE" ||
		row.SizeBytes == nil || *row.SizeBytes != 99 || row.MD5 == nil || *row.MD5 != "md5x" ||
		row.Depth != 3 || row.SelectionType != selectionDiscovered {
		t.Fatalf("row = %+v", row)
	}
	// Shortcut -> SKIPPED + reason, never PENDING (FR6 E5).
	sm := fromAdapter(&googledrive.File{ID: "s1", MimeType: shortcutMimeType})
	if !sm.Shortcut {
		t.Fatal("shortcut detection")
	}
	srow := rowFromMeta(sm, "row2", "p", "pp", selectionDiscovered, 1)
	if srow.CopyStatus != "SKIPPED" || srow.SkipReason == nil || *srow.SkipReason != reasonShortcutSkipped {
		t.Fatalf("shortcut row = %+v", srow)
	}
	// Empty optional fields -> nil pointers (DB NULL), not empty strings.
	erow := rowFromMeta(&metaFile{ID: "e"}, "r", "rp", "", selectionSelected, 0)
	if erow.MimeType != nil || erow.MD5 != nil || erow.Modified != nil || erow.WebViewLink != nil || erow.SizeBytes != nil {
		t.Fatalf("empty row = %+v", erow)
	}
}

func TestPlanSeedFolderAndFilePreserve(t *testing.T) {
	roots := []seedRootRow{
		{ItemID: "item-folder", SourceID: "College", SourceParentID: "ROOT", EntryType: "FOLDER"},
		{ItemID: "item-file", SourceID: "file1", SourceParentID: "B", EntryType: "FILE"},
	}
	ancA := &metaFile{ID: "A", Name: "A", MimeType: folderMimeType}
	ancB := &metaFile{ID: "B", Name: "B", MimeType: folderMimeType, Parents: []string{"A"}}
	chains := map[string][]*metaFile{"item-file": {ancA, ancB}} // root-first
	plan := planSeed(roots, chains, "ROOT", "PRESERVE", seqIDs())
	if len(plan.Tasks) != 1 || plan.Tasks[0].SourceFolderID != "College" || plan.Tasks[0].Depth != 0 {
		t.Fatalf("tasks = %+v", plan.Tasks)
	}
	if len(plan.Structural) != 2 {
		t.Fatalf("structural = %+v", plan.Structural)
	}
	top, second := plan.Structural[0], plan.Structural[1]
	if top.SourceEntryID != "A" || top.SourceParentID != "ROOT" || top.ParentSourceID != "" || top.Depth != 0 || top.SelectionType != selectionStructural {
		t.Fatalf("top structural = %+v", top)
	}
	if second.SourceEntryID != "B" || second.SourceParentID != "A" || second.ParentSourceID != "A" || second.Depth != 1 {
		t.Fatalf("second structural = %+v", second)
	}
	if len(plan.FileUpdates) != 1 {
		t.Fatalf("updates = %+v", plan.FileUpdates)
	}
	up := plan.FileUpdates[0]
	if up.ItemID != "item-file" || up.ParentSourceID != "B" || up.Depth != 2 {
		t.Fatalf("file update = %+v (want depth=len(chain), parent=deepest ancestor)", up)
	}
}

func TestPlanSeedFlattenSkipsStructuralAndDedupes(t *testing.T) {
	roots := []seedRootRow{
		{ItemID: "f1", SourceID: "file1", SourceParentID: "B", EntryType: "FILE"},
		{ItemID: "f2", SourceID: "file2", SourceParentID: "B", EntryType: "FILE"},
	}
	ancB := &metaFile{ID: "B", MimeType: folderMimeType}
	chains := map[string][]*metaFile{"f1": {ancB}, "f2": {ancB}}
	// FLATTEN: no structural rows, no file updates (D-03/FR6 §3.2).
	plan := planSeed(roots, chains, "ROOT", "FLATTEN", seqIDs())
	if len(plan.Structural) != 0 || len(plan.FileUpdates) != 0 || len(plan.Tasks) != 0 {
		t.Fatalf("flatten plan = %+v", plan)
	}
	// PRESERVE with shared ancestor: structural B created once (dedupe).
	plan = planSeed(roots, chains, "ROOT", "PRESERVE", seqIDs())
	if len(plan.Structural) != 1 {
		t.Fatalf("shared-ancestor structural count = %d (%+v)", len(plan.Structural), plan.Structural)
	}
	if len(plan.FileUpdates) != 2 {
		t.Fatalf("updates = %+v", plan.FileUpdates)
	}
	// Root-level file (empty chain): depth 0, no parent.
	plan = planSeed([]seedRootRow{{ItemID: "fx", SourceID: "fx", EntryType: "FILE"}}, map[string][]*metaFile{}, "ROOT", "PRESERVE", seqIDs())
	if len(plan.FileUpdates) != 1 || plan.FileUpdates[0].Depth != 0 || plan.FileUpdates[0].ParentSourceID != "" {
		t.Fatalf("root file update = %+v", plan.FileUpdates)
	}
	// Unknown entry types are ignored (no task, no crash).
	plan = planSeed([]seedRootRow{{ItemID: "u", SourceID: "u", EntryType: "SHORTCUT"}}, nil, "ROOT", "PRESERVE", seqIDs())
	if len(plan.Tasks) != 0 || len(plan.Structural) != 0 {
		t.Fatalf("unknown-type plan = %+v", plan)
	}
}

func TestPlanPageDiscovery(t *testing.T) {
	files := []googledrive.File{
		{ID: "f1", Name: "a.pdf", MimeType: "application/pdf", Parents: []string{"folderX"}},
		{ID: "sub", Name: "Sub", MimeType: folderMimeType, Parents: []string{"folderX"}},
		{ID: "sc1", Name: "Link", MimeType: shortcutMimeType, Parents: []string{"folderX"}},
		{ID: "trash1", Name: "gone", MimeType: "text/plain", Trashed: true},
	}
	plan := planPage("folderX", 2, files, seqIDs())
	// Trashed defensively skipped (E11); shortcut row present but SKIPPED, no subtask.
	if len(plan.Rows) != 3 {
		t.Fatalf("rows = %+v", plan.Rows)
	}
	for _, r := range plan.Rows {
		if r.Depth != 3 || r.SourceParentID != "folderX" || r.ParentSourceID != "folderX" || r.SelectionType != selectionDiscovered {
			t.Fatalf("row = %+v", r)
		}
	}
	if len(plan.Subtasks) != 1 || plan.Subtasks[0].SourceFolderID != "sub" || plan.Subtasks[0].Depth != 3 {
		t.Fatalf("subtasks = %+v (shortcut must never be traversed)", plan.Subtasks)
	}
	if plan.DepthExceeded {
		t.Fatal("depth 3 must not exceed")
	}
	// Empty page.
	empty := planPage("folderX", 0, nil, seqIDs())
	if len(empty.Rows) != 0 || len(empty.Subtasks) != 0 || empty.DepthExceeded {
		t.Fatalf("empty plan = %+v", empty)
	}
}

func TestPlanPageDepthCapAndParents(t *testing.T) {
	// Folder at depth maxDepth+... : folderDepth=100 -> child folder depth 101 > cap:
	// row recorded, no subtask, DepthExceeded flagged (E9).
	files := []googledrive.File{
		{ID: "deep", MimeType: folderMimeType},
		{ID: "leaf", MimeType: "text/plain"},
	}
	plan := planPage("fd", maxDepth, files, seqIDs())
	if !plan.DepthExceeded || len(plan.Subtasks) != 0 {
		t.Fatalf("depth plan = %+v", plan)
	}
	if len(plan.Rows) != 2 {
		t.Fatalf("rows still recorded = %+v", plan.Rows)
	}
	// Boundary: child folder depth exactly == maxDepth still gets a subtask.
	plan2 := planPage("fd", maxDepth-1, files[:1], seqIDs())
	if plan2.DepthExceeded || len(plan2.Subtasks) != 1 {
		t.Fatalf("boundary plan = %+v", plan2)
	}
	// Missing Drive parents fall back to the listed folder (never "").
	if plan.Rows[0].SourceParentID != "fd" {
		t.Fatalf("fallback parent = %q", plan.Rows[0].SourceParentID)
	}
}

func TestRetryDecisionBudgetAndBackoff(t *testing.T) {
	// Exhausted (attempt+1 >= max) -> FAILED, no retry time.
	st, next := retryDecision(4, 5, 0)
	if st != "FAILED" || next != nil {
		t.Fatalf("exhausted = %q %v", st, next)
	}
	st, next = retryDecision(9, 5, 0) // already over budget
	if st != "FAILED" || next != nil {
		t.Fatalf("over-budget = %q %v", st, next)
	}
	// FR14 §3.2 backoff: min(1s × 2^(attempt-1), 120s) + jitter (<= +25%):
	// pre-increment attempts 0.. -> 1,2,4,8,16,32s (+jitter).
	wantSecs := []int64{1, 2, 4, 8, 16, 32}
	for attempt, want := range wantSecs {
		before := time.Now().UTC()
		st, next := retryDecision(attempt, 20, 0)
		if st != "RETRY_WAIT" || next == nil {
			t.Fatalf("attempt %d = %q %v", attempt, st, next)
		}
		got := int64(next.Sub(before) / time.Second)
		if got < want || got > want*5/4+2 { // jitter + CI clock slack
			t.Fatalf("attempt %d backoff = %ds want ~%ds", attempt, got, want)
		}
	}
	// maxAttempts=1: first failure is terminal.
	if st, _ := retryDecision(0, 1, 0); st != "FAILED" {
		t.Fatalf("single-attempt = %q", st)
	}
}

func TestPermanentGoogleErrClassification(t *testing.T) {
	for _, st := range []int{400, 401, 403, 404} {
		if !isPermanentGoogleErr(&googledrive.HTTPError{Status: st}) {
			t.Fatalf("%d must be permanent", st)
		}
	}
	for _, st := range []int{429, 500, 502, 503} {
		if isPermanentGoogleErr(&googledrive.HTTPError{Status: st}) {
			t.Fatalf("%d must be transient", st)
		}
	}
	if isPermanentGoogleErr(errors.New("network boom")) {
		t.Fatal("transport errors are transient")
	}
	if httpStatus(errors.New("x")) != 0 || httpStatus(&googledrive.HTTPError{Status: 403}) != 403 {
		t.Fatal("httpStatus wrong")
	}
	// Wrapped HTTPError still classified.
	wrapped := fmt.Errorf("list: %w", &googledrive.HTTPError{Status: 404})
	if !isPermanentGoogleErr(wrapped) {
		t.Fatal("wrapped 404 must be permanent")
	}
}

func TestScannerNewWorkerID(t *testing.T) {
	s := New(nil, nil, nil, "")
	if !strings.HasPrefix(s.WorkerID, "worker-") || s.WorkerID == "worker-unknown" {
		t.Fatalf("generated id = %q", s.WorkerID)
	}
	s2 := New(nil, nil, nil, "worker-fixed")
	if s2.WorkerID != "worker-fixed" {
		t.Fatalf("explicit id = %q", s2.WorkerID)
	}
	s3 := New(nil, nil, nil, "")
	if s3.WorkerID == s.WorkerID {
		t.Fatal("worker ids must differ across instances")
	}
	if got, err := randomUUID(); err != nil || len(got) != 36 {
		t.Fatalf("uuid = %q %v", got, err)
	}
	gen := randomIDGen()
	if a, b := gen(), gen(); a == b {
		t.Fatal("randomIDGen must mint distinct ids")
	}
}
