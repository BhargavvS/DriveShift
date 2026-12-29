package integration

import (
	"context"
	"fmt"
	"testing"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/cleanupproc"
)

// FR15 folder shells: after verified contents are trashed, an empty
// structural folder is trashed too — but a folder still holding an
// unselected file in Drive is kept (SKIPPED/FOLDER_NOT_EMPTY_AFTER_CLEANUP),
// never cascade-trashed.
func TestIntegrationCleanupTrashesEmptyStructuralFolders(t *testing.T) {
	e := setup(t)
	u := e.seedUser(t, "sub-clean", "clean@example.com", "Clean")
	src, _, _ := e.seedAccount(t, u.ID, "gsub-clean-src", "src@gmail.com", "openid profile email https://www.googleapis.com/auth/drive")
	dst, _, _ := e.seedAccount(t, u.ID, "gsub-clean-dst", "dst@gmail.com", scopeFile)
	migID := seedMigrationRow(t, e, u.ID, src.ID, dst.ID, "PRESERVE", "CLEANING_UP")
	e.exec(t, `UPDATE migrations SET current_phase='SOURCE_CLEANUP', scan_status='COMPLETED' WHERE id=$1`, migID)

	insert := func(entryID, parentGoogleID, parentItemID, entryType, selType, verif string, destID any, depth int) string {
		var parentItem any
		if parentItemID != "" {
			parentItem = parentItemID
		}
		var id string
		err := e.acctSvc.Pool.QueryRow(context.Background(), `
			INSERT INTO migration_items(migration_id, source_entry_id, source_parent_id, parent_item_id,
				entry_type, selection_type, name, depth, copy_status, verification_status, destination_entry_id)
			VALUES($1,$2,$3,$4,$5,$6,$2,$7,'COMPLETED',$8,$9) RETURNING id::text`,
			migID, entryID, parentGoogleID, parentItem, entryType, selType, depth, verif, destID).Scan(&id)
		if err != nil {
			t.Fatalf("insert item %s: %v", entryID, err)
		}
		return id
	}
	aID := insert("A", "ROOTSRC", "", "FOLDER", "STRUCTURAL", "PENDING", nil, 0)
	bID := insert("B", "A", aID, "FOLDER", "STRUCTURAL", "PENDING", nil, 1)
	fileItemID := insert("file1", "B", bID, "FILE", "SELECTED", "VERIFIED", "dstfile1", 2)

	// Approval snapshot as Approve now produces it: verified file + shells.
	scope := fmt.Sprintf(`{"eligibleItemIds":[%q,%q,%q]}`, fileItemID, bID, aID)
	e.exec(t, `INSERT INTO migration_approvals(migration_id, user_id, action, scope) VALUES($1,$2,'TRASH_SOURCE',$3::jsonb)`,
		migID, u.ID, scope)

	e.fake.addFile(googledrive.File{ID: "A", Name: "A", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}, OwnedByMe: true})
	e.fake.addFile(googledrive.File{ID: "B", Name: "B", MimeType: "application/vnd.google-apps.folder", Parents: []string{"A"}, OwnedByMe: true})
	e.fake.addFile(googledrive.File{ID: "file1", Name: "f.pdf", MimeType: "application/pdf", Size: sizep("10"), Parents: []string{"B"}, OwnedByMe: true})
	e.fake.addFile(googledrive.File{ID: "keepme", Name: "keepme.txt", MimeType: "text/plain", Size: sizep("10"), Parents: []string{"A"}, OwnedByMe: true})
	e.fake.setChildren("A", []googledrive.File{
		folderFile("B", "B", "A"),
		plainFile("keepme", "keepme.txt", "A"),
	})
	e.fake.setChildren("B", []googledrive.File{
		plainFile("file1", "f.pdf", "B"),
	})

	p := &cleanupproc.Processor{
		Pool: e.acctSvc.Pool, Tokens: e.acctSvc, Google: e.google, WorkerID: "worker-it",
	}
	// Step does one unit of work per call — loop until the coordinator
	// hands off to FINALIZE.
	for i := 0; i < 20; i++ {
		if _, err := p.Step(context.Background(), migID); err != nil {
			t.Fatalf("cleanup step %d: %v", i, err)
		}
		if e.queryString(t, "SELECT current_phase FROM migrations WHERE id=$1", migID) == "FINALIZE" {
			break
		}
	}
	phase := e.queryString(t, "SELECT current_phase FROM migrations WHERE id=$1", migID)
	if phase != "FINALIZE" {
		t.Fatalf("phase after cleanup = %q want FINALIZE", phase)
	}
	if got := e.queryString(t, "SELECT cleanup_status FROM migration_items WHERE source_entry_id='file1'"); got != "COMPLETED" {
		t.Fatalf("file1 cleanup = %q want COMPLETED", got)
	}
	if got := e.queryString(t, "SELECT cleanup_status FROM migration_items WHERE source_entry_id='B'"); got != "COMPLETED" {
		t.Fatalf("B cleanup = %q want COMPLETED (empty shell trashed)", got)
	}
	if got := e.queryString(t, "SELECT cleanup_status||':'||COALESCE(cleanup_skip_reason,'') FROM migration_items WHERE source_entry_id='A'"); got != "SKIPPED:FOLDER_NOT_EMPTY_AFTER_CLEANUP" {
		t.Fatalf("A cleanup = %q want SKIPPED:FOLDER_NOT_EMPTY_AFTER_CLEANUP (unselected keepme.txt remains)", got)
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if !e.fake.files["file1"].Trashed || !e.fake.files["B"].Trashed {
		t.Fatalf("file1 trashed=%v B trashed=%v want both true", e.fake.files["file1"].Trashed, e.fake.files["B"].Trashed)
	}
	if e.fake.files["A"].Trashed || e.fake.files["keepme"].Trashed {
		t.Fatalf("A trashed=%v keepme trashed=%v want both false", e.fake.files["A"].Trashed, e.fake.files["keepme"].Trashed)
	}
}
