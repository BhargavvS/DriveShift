package integration

import (
	"net/http"
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// Regression: a migration whose scan failed during seeding
// (SCAN/INCOMPLETE + ACTION_REQUIRED, zero scan tasks) could never resume —
// Resume set status=SCANNING but seeding only claims QUEUED+PENDING, so it
// wedged forever. Resume must reset the scan to QUEUED/PENDING when no scan
// tasks exist, letting seeding run again.
func TestIntegrationResumeReseedsAfterSeedFailure(t *testing.T) {
	e := setup(t)
	fx := migSetup(t, e)
	e.fake.addFile(googledrive.File{ID: "rootfile", Name: "real-name.pdf", MimeType: "application/pdf", Size: sizep("123"), Md5Checksum: "md5real", Parents: []string{"ROOTSRC"}, OwnedByMe: true})

	rec := createMig(t, e, fx, newUUID(88), createBody(fx, "FLATTEN", `{"id":"rootfile","type":"FILE"}`))
	if rec.Code != 202 {
		t.Fatalf("create = %d %q", rec.Code, rec.Body.String())
	}
	migID := mustJSON(t, rec)["migrationId"].(string)

	// Simulate the seed failure exactly as failSeed leaves it.
	e.exec(t, `UPDATE migrations SET scan_status='INCOMPLETE', status='ACTION_REQUIRED',
		last_error_code='SOURCE_UNAVAILABLE', last_error_message='Could not resolve the source account root folder.'
		WHERE id=$1`, migID)

	rec = e.do(t, "POST", "/api/v1/migrations/"+migID+"/resume", fx.tok, []byte(`{}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("resume = %d %q", rec.Code, rec.Body.String())
	}
	if got := mustJSON(t, rec)["status"]; got != "QUEUED" {
		t.Fatalf("resume status = %v want QUEUED", got)
	}
	status, scanStatus, _, errCode := migState(t, e, migID)
	if status != "QUEUED" || scanStatus != "PENDING" || errCode != "" {
		t.Fatalf("after resume = %s/%s err=%q want QUEUED/PENDING/no-error", status, scanStatus, errCode)
	}

	// Seeding now runs to completion (FLATTEN: straight to FILE_COPY).
	runScannerSteps(t, e.scanner(), 50)
	status, scanStatus, phase, _ := migState(t, e, migID)
	if status != "IN_PROGRESS" || scanStatus != "COMPLETED" || phase != "FILE_COPY" {
		t.Fatalf("after scan = %s/%s/%s want IN_PROGRESS/COMPLETED/FILE_COPY", status, scanStatus, phase)
	}
}
