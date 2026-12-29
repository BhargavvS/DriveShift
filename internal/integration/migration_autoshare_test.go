package integration

import (
	"fmt"
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// FR9 D-01 opt-in auto-share: with options.autoShareWithDestination the
// create preflight grants the destination reader access to owned roots
// (as the source account) before the destination-access check, so an
// otherwise-unshared selection creates successfully. Without the option
// the same selection is rejected 422 (covered by the TC-IT-MIG matrix).
func TestIntegrationCreateMigrationAutoShare(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	e.fake.addFile(googledrive.File{ID: "goodfolder", Name: "College", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}, OwnedByMe: true})
	e.fake.mu.Lock()
	e.fake.deniedByTok[fx.dstAt+"|goodfolder"] = true
	e.fake.mu.Unlock()

	body := fmt.Sprintf(`{"sourceAccountId":%q,"destinationAccountId":%q,"folderStructure":"PRESERVE","selectedItems":[{"id":"goodfolder","type":"FOLDER"}],"options":{"autoShareWithDestination":true}}`,
		fx.srcID, fx.dstID)
	rec := createMig(t, e, fx, newUUID(77), body)
	if rec.Code != 202 {
		t.Fatalf("auto-share create = %d %q", rec.Code, rec.Body.String())
	}
	if e.fake.shareCalls != 1 || e.fake.lastShareEmail != "dst@gmail.com" || e.fake.lastShareRole != "reader" {
		t.Fatalf("share calls=%d email=%q role=%q", e.fake.shareCalls, e.fake.lastShareEmail, e.fake.lastShareRole)
	}
	if n := e.queryInt(t, "SELECT count(*) FROM migrations"); n != 1 {
		t.Fatalf("migrations = %d want 1", n)
	}
}
