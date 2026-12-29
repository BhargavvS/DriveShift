package integration

import (
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// Regression: GET /api/v1/migrations returned 502 UPSTREAM_UNAVAILABLE
// because the List counts subqueries compared migration_id (uuid) to
// m.id::text — Postgres has no uuid = text operator. The empty list and a
// populated list must both answer 200 with the summary shape the frontend
// consumes (source/destination emails + file/folder totals).
func TestIntegrationMigrationListSummary(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)

	// Empty list first: also exercises the counts SQL (parse-time failure).
	rec := e.doFull(t, "GET", "/api/v1/migrations?pageSize=20", fx.tok, nil, nil)
	if rec.Code != 200 {
		t.Fatalf("empty list = %d %q", rec.Code, rec.Body.String())
	}
	body := mustJSON(t, rec)
	items, _ := body["items"].([]any)
	if len(items) != 0 {
		t.Fatalf("empty list items = %v", body["items"])
	}

	e.fake.addFile(googledrive.File{ID: "rootfile", Name: "real-name.pdf", MimeType: "application/pdf", Size: sizep("123"), Md5Checksum: "md5real", Parents: []string{"ROOTSRC"}})
	e.fake.addFile(googledrive.File{ID: "rootfolder", Name: "College", MimeType: "application/vnd.google-apps.folder", Parents: []string{"ROOTSRC"}})
	rec = createMig(t, e, fx, newUUID(42), createBody(fx, "PRESERVE", `{"id":"rootfile","type":"FILE"},{"id":"rootfolder","type":"FOLDER"}`))
	if rec.Code != 202 {
		t.Fatalf("create = %d %q", rec.Code, rec.Body.String())
	}

	rec = e.doFull(t, "GET", "/api/v1/migrations?pageSize=20", fx.tok, nil, nil)
	if rec.Code != 200 {
		t.Fatalf("list = %d %q", rec.Code, rec.Body.String())
	}
	body = mustJSON(t, rec)
	items, _ = body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list items = %v", body["items"])
	}
	row, _ := items[0].(map[string]any)
	if row == nil {
		t.Fatalf("list row type = %T", items[0])
	}
	if row["sourceEmail"] != "src@gmail.com" || row["destinationEmail"] != "dst@gmail.com" {
		t.Fatalf("list emails = %v / %v", row["sourceEmail"], row["destinationEmail"])
	}
	if row["sourceAccountId"] != fx.srcID || row["destinationAccountId"] != fx.dstID {
		t.Fatalf("list account ids = %v / %v", row["sourceAccountId"], row["destinationAccountId"])
	}
	if row["totalFiles"] != float64(1) || row["totalFolders"] != float64(1) {
		t.Fatalf("list totals files=%v folders=%v", row["totalFiles"], row["totalFolders"])
	}
	pagination, _ := body["pagination"].(map[string]any)
	if pagination == nil || pagination["total"] != float64(1) {
		t.Fatalf("list pagination = %v", body["pagination"])
	}
}
