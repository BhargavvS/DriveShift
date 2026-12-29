package migrations

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"driveshift/internal/adapters/googledrive"
)

// TC-MIG-UNIT-*: FR9 pure validation/classification (DB+Google paths: integration pkg).

const (
	uuidA = "11111111-1111-4111-8111-111111111111"
	uuidB = "22222222-2222-4222-8222-222222222222"
)

func boolp(b bool) *bool { return &b }

func validReq() *CreateRequest {
	return &CreateRequest{
		SourceAccountID: uuidA, DestinationAccountID: uuidB,
		FolderStructure: "PRESERVE",
		SelectedItems:   []SelectedItem{{ID: "drv1", Type: "FILE"}},
	}
}

func TestValidUUID(t *testing.T) {
	for _, ok := range []string{uuidA, strings.ToUpper(uuidA), "abcdef00-1234-5678-9abc-def012345678"} {
		if !ValidUUID(ok) {
			t.Fatalf("%q must be valid", ok)
		}
	}
	for _, bad := range []string{"", "x", uuidA + " ", " " + uuidA,
		"11111111111141118111111111111111",       // no dashes (32)
		"11111111_1111_4111_8111_111111111111",   // wrong separators
		"11111111-1111-4111-8111-11111111111g",   // non-hex
		"11111111-1111-4111-8111-1111111111",     // short last group
		"11111111-1111-4111-8111-1111111111111",  // long last group
		"{11111111-1111-4111-8111-111111111111}", // braces
		"1111111-11111-4111-8111-111111111111",   // shifted dash
	} {
		if ValidUUID(bad) {
			t.Fatalf("%q must be invalid", bad)
		}
	}
}

func TestValidateShapeCollectsAllViolations(t *testing.T) {
	s := &Service{}
	// Everything wrong at once: all violations must be collected (no fail-on-first).
	req := &CreateRequest{
		SourceAccountID: "nope", DestinationAccountID: "",
		FolderStructure:     "preserve", // case-sensitive enum
		DestinationFolderID: strp("some-folder"),
		SelectedItems: []SelectedItem{
			{ID: " ", Type: "FILE"},
			{ID: "drv1", Type: "SHORTCUT"},
			{ID: "drv2", Type: ""},
		},
		Options: &Options{IncludeShortcuts: boolp(true), SourceCleanup: "DELETE_FOREVER"},
	}
	d := s.validateShape(req)
	fields := map[string]int{}
	for _, det := range d {
		fields[det.Field]++
	}
	for _, want := range []string{"sourceAccountId", "destinationAccountId", "folderStructure", "destinationFolderId", "selectedItems", "options.includeShortcuts", "options.sourceCleanup"} {
		if fields[want] == 0 {
			t.Fatalf("missing detail for %s in %+v", want, d)
		}
	}
	if fields["selectedItems"] < 3 { // blank id + 2 bad types
		t.Fatalf("selectedItems details = %d (%+v)", fields["selectedItems"], d)
	}
	// Valid request -> no details.
	if d := s.validateShape(validReq()); len(d) != 0 {
		t.Fatalf("valid req details = %+v", d)
	}
	// Empty DestinationFolderID pointer ("" ) is treated as absent (FR7: null/absent = root).
	r2 := validReq()
	r2.DestinationFolderID = strp("   ")
	if d := s.validateShape(r2); len(d) != 0 {
		t.Fatalf("blank dest folder must pass: %+v", d)
	}
	// FLATTEN valid; includeShortcuts=false valid; TRASH_SOURCE intent valid.
	r3 := validReq()
	r3.FolderStructure = "FLATTEN"
	r3.Options = &Options{IncludeShortcuts: boolp(false), SourceCleanup: "TRASH_SOURCE"}
	if d := s.validateShape(r3); len(d) != 0 {
		t.Fatalf("flatten/trash intent = %+v", d)
	}
}

func strp(s string) *string { return &s }

func TestValidateShapeSelectionCaps(t *testing.T) {
	s := &Service{} // default cap 1000
	r := validReq()
	r.SelectedItems = nil
	if d := s.validateShape(r); len(d) == 0 {
		t.Fatal("empty selection must reject")
	}
	// At cap passes shape; over cap rejects (FR5 E10 / FR9 §3.1 step 1).
	mk := func(n int) []SelectedItem {
		out := make([]SelectedItem, n)
		for i := range out {
			out[i] = SelectedItem{ID: fmt.Sprintf("drv-%d", i), Type: "FILE"}
		}
		return out
	}
	r.SelectedItems = mk(1000)
	if d := s.validateShape(r); len(d) != 0 {
		t.Fatalf("1000 at cap must pass: %+v", d)
	}
	r.SelectedItems = mk(1001)
	if d := s.validateShape(r); len(d) == 0 {
		t.Fatal("1001 over cap must reject")
	}
	// Custom cap is honored (configurable, FR9).
	s2 := &Service{MaxRoots: 2}
	r.SelectedItems = mk(3)
	if d := s2.validateShape(r); len(d) == 0 {
		t.Fatal("custom cap 2 with 3 items must reject")
	}
	if s.maxRoots() != 1000 {
		t.Fatalf("default maxRoots = %d", s.maxRoots())
	}
	s.MaxRoots = -5
	if s.maxRoots() != 1000 {
		t.Fatal("non-positive MaxRoots must fall back to default")
	}
}

func TestApplyOptionsDefaults(t *testing.T) {
	a := applyOptions(nil)
	if !a.VerifyChecksumsWhenAvailable || a.IncludeShortcuts || a.SourceCleanup != "KEEP_SOURCE" {
		t.Fatalf("defaults = %+v", a)
	}
	a = applyOptions(&Options{VerifyChecksumsWhenAvailable: boolp(false)})
	if a.VerifyChecksumsWhenAvailable {
		t.Fatalf("explicit false must win = %+v", a)
	}
	a = applyOptions(&Options{SourceCleanup: "TRASH_SOURCE"})
	if a.SourceCleanup != "TRASH_SOURCE" {
		t.Fatalf("intent = %+v", a)
	}
	// IncludeShortcuts pointer is validated (must be false) but not applied
	// into appliedOptions (always false in MVP) — fingerprint stability.
	a = applyOptions(&Options{IncludeShortcuts: boolp(true)})
	if a.IncludeShortcuts {
		t.Fatal("applied IncludeShortcuts must stay false in MVP")
	}
}

func TestDedupeRootsFirstWins(t *testing.T) {
	in := []SelectedItem{{ID: "a", Type: "FILE"}, {ID: "b", Type: "FOLDER"}, {ID: "a", Type: "FOLDER"}}
	out := dedupeRoots(in)
	if len(out) != 2 || out[0].Type != "FILE" || out[1].ID != "b" {
		t.Fatalf("dedupe = %+v", out)
	}
	if got := dedupeRoots(nil); len(got) != 0 {
		t.Fatalf("nil dedupe = %v", got)
	}
}

func TestFingerprintCanonicalisation(t *testing.T) {
	req := validReq()
	roots := []SelectedItem{{ID: "z9", Type: "FILE"}, {ID: "a1", Type: "FOLDER"}}
	f1 := fingerprint(req, roots, applyOptions(nil))
	// Order-insensitive.
	rev := []SelectedItem{roots[1], roots[0]}
	if fingerprint(req, rev, applyOptions(nil)) != f1 {
		t.Fatal("fingerprint must be order-insensitive (sorted ids)")
	}
	// Sensitive to: accounts, mode, selected set, applied options.
	r2 := validReq()
	r2.FolderStructure = "FLATTEN"
	if fingerprint(r2, roots, applyOptions(nil)) == f1 {
		t.Fatal("mode change must change fingerprint")
	}
	r3 := validReq()
	r3.SourceAccountID = uuidB
	if fingerprint(r3, roots, applyOptions(nil)) == f1 {
		t.Fatal("account change must change fingerprint")
	}
	if fingerprint(req, roots, applyOptions(&Options{VerifyChecksumsWhenAvailable: boolp(false)})) == f1 {
		t.Fatal("options change must change fingerprint")
	}
	if fingerprint(req, []SelectedItem{{ID: "a1", Type: "FOLDER"}}, applyOptions(nil)) == f1 {
		t.Fatal("selection change must change fingerprint")
	}
	if len(f1) != 64 {
		t.Fatalf("fingerprint must be sha256 hex (64): %q", f1)
	}
	// nil options and explicit-defaults options fingerprint identically
	// (applied defaults fold in — a retry that spells defaults still replays).
	fa := fingerprint(req, roots, applyOptions(nil))
	fb := fingerprint(req, roots, applyOptions(&Options{
		VerifyChecksumsWhenAvailable: boolp(true), IncludeShortcuts: boolp(false), SourceCleanup: "KEEP_SOURCE"}))
	if fa != fb {
		t.Fatal("explicit defaults must replay-identical to omitted options")
	}
}

func TestClassifySourceFetchMatrix(t *testing.T) {
	folder := &googledrive.File{ID: "f", MimeType: "application/vnd.google-apps.folder"}
	file := &googledrive.File{ID: "f", MimeType: "application/pdf"}
	shortcut := &googledrive.File{ID: "f", MimeType: shortcutMimeType}
	cases := []struct {
		name string
		f    *googledrive.File
		err  error
		decl string
		want fetchOutcome
	}{
		{"file ok", file, nil, "FILE", fetchOK},
		{"folder ok", folder, nil, "FOLDER", fetchOK},
		{"declared folder actual file", file, nil, "FOLDER", fetchInvalid},
		{"declared file actual folder", folder, nil, "FILE", fetchInvalid},
		{"shortcut exception accepted", shortcut, nil, "FILE", fetchOK},
		{"shortcut exception any declared", shortcut, nil, "FOLDER", fetchOK},
		{"trashed", &googledrive.File{ID: "f", MimeType: "application/pdf", Trashed: true}, nil, "FILE", fetchInvalid},
		{"404 gone", nil, &googledrive.HTTPError{Status: 404}, "FILE", fetchInvalid},
		{"403 denied", nil, &googledrive.HTTPError{Status: 403}, "FILE", fetchInvalid},
		{"429 rate limited retryable", nil, &googledrive.HTTPError{Status: 429}, "FILE", fetchRetryable},
		{"500 retryable", nil, &googledrive.HTTPError{Status: 500}, "FILE", fetchRetryable},
		{"401 retryable (re-ensure next request)", nil, &googledrive.HTTPError{Status: 401}, "FILE", fetchRetryable},
		{"transport retryable", nil, errors.New("boom"), "FILE", fetchRetryable},
	}
	for _, tc := range cases {
		got := classifySourceFetch(tc.f, tc.err, tc.decl)
		if got.Outcome != tc.want {
			t.Fatalf("%s: outcome = %v want %v (reason %q)", tc.name, got.Outcome, tc.want, got.Reason)
		}
		if tc.want == fetchInvalid && got.Reason == "" {
			t.Fatalf("%s: invalid must carry a reason", tc.name)
		}
	}
	// Type mismatch reason names declared vs actual (FR9 E4 reporting).
	r := classifySourceFetch(file, nil, "FOLDER")
	if !strings.Contains(r.Reason, "declared FOLDER, actual FILE") {
		t.Fatalf("reason = %q", r.Reason)
	}
}

func TestClassifyDestFetchAndCollect(t *testing.T) {
	if classifyDestFetch(nil) != fetchOK {
		t.Fatal("nil err must OK")
	}
	if classifyDestFetch(&googledrive.HTTPError{Status: 403}) != fetchInvalid ||
		classifyDestFetch(&googledrive.HTTPError{Status: 404}) != fetchInvalid {
		t.Fatal("403/404 dest = invalid (unshared)")
	}
	if classifyDestFetch(&googledrive.HTTPError{Status: 429}) != fetchRetryable ||
		classifyDestFetch(errors.New("boom")) != fetchRetryable {
		t.Fatal("transient dest = retryable")
	}
	roots := []SelectedItem{{ID: "a", Type: "FILE"}, {ID: "b", Type: "FILE"}, {ID: "c", Type: "FILE"}}
	// All invalid collected together (never fail-on-first for roots).
	res := []fetchResult{
		{Outcome: fetchInvalid, Reason: "gone"},
		{Outcome: fetchOK},
		{Outcome: fetchInvalid, Reason: "trashed"},
	}
	f := collectFetchFailure(res, roots)
	if f == nil || f.Kind != KindUnprocessable || len(f.Details) != 2 {
		t.Fatalf("collect = %+v", f)
	}
	if f.Details[0].ItemID != "a" || f.Details[1].ItemID != "c" {
		t.Fatalf("detail ids = %+v", f.Details)
	}
	// Any retryable -> whole request retryable (nothing created).
	res[1] = fetchResult{Outcome: fetchRetryable}
	if f := collectFetchFailure(res, roots); f == nil || f.Kind != KindRetryable {
		t.Fatalf("retryable collect = %+v", f)
	}
	// All OK -> nil.
	res = []fetchResult{{Outcome: fetchOK}, {Outcome: fetchOK}}
	if f := collectFetchFailure(res, roots[:2]); f != nil {
		t.Fatalf("ok collect = %+v", f)
	}
}

func TestFailureErrorAndParseHelpers(t *testing.T) {
	f := fail(KindValidation, Detail{Field: "x", Reason: "y"})
	if !strings.Contains(f.Error(), KindValidation) {
		t.Fatalf("Error() = %q", f.Error())
	}
	if parseSize(nil) != nil {
		t.Fatal("nil size")
	}
	s := "123"
	if v := parseSize(&s); v == nil || *v != 123 {
		t.Fatalf("size = %v", v)
	}
	bad := "x"
	if parseSize(&bad) != nil {
		t.Fatal("bad size nil expected")
	}
	if parseModified("") != nil || parseModified("bad") != nil || parseModified("2026-01-01T00:00:00Z") == nil {
		t.Fatal("parseModified wrong")
	}
	if nullIfEmpty("") != nil || *nullIfEmpty("v") != "v" {
		t.Fatal("nullIfEmpty wrong")
	}
	if httpStatus(nil) != 0 {
		t.Fatal("nil err status 0")
	}
	var nilFailure *Failure
	_ = nilFailure
}

func TestComputeScopeIncludesStructuralAncestorsAsShells(t *testing.T) {
	strp := func(s string) *string { return &s }
	dst := strp("dst-file")
	items := []scopeItem{
		{ID: "a", SelectionType: "STRUCTURAL", EntryType: "FOLDER"},
		{ID: "b", ParentItemID: strp("a"), SelectionType: "STRUCTURAL", EntryType: "FOLDER"},
		{ID: "f", ParentItemID: strp("b"), SelectionType: "SELECTED", EntryType: "FILE", VerificationStatus: "VERIFIED", DestinationEntryID: dst},
		{ID: "orphan", SelectionType: "STRUCTURAL", EntryType: "FOLDER"},
	}
	_, eligible, _ := computeScope(items)
	set := map[string]bool{}
	for _, id := range eligible {
		set[id] = true
	}
	// Verified file plus its structural ancestor shells (a, b) are eligible;
	// an unrelated structural folder is not.
	for _, want := range []string{"f", "a", "b"} {
		if !set[want] {
			t.Fatalf("eligible = %v, missing %q", eligible, want)
		}
	}
	if set["orphan"] {
		t.Fatalf("eligible = %v, orphan structural must be excluded", eligible)
	}
}
