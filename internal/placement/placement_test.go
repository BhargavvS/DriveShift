package placement

import "testing"

// TC-FR8-01..06: FR8 §3.1 placement is a pure function of the frozen
// manifest + mode + the two concrete root IDs (no Google calls). The plan
// drives FR11 folder mappings and FR12 expected parents, so every kind
// boundary here is load-bearing.

const (
	sroot = "SRCROOT"
	droot = "DROOT"
)

func item(id, parent, entry, sel, status string) Item {
	return Item{
		SourceEntryID: id, SourceParentID: parent, EntryType: entry,
		SelectionType: sel, CopyStatus: status, Name: id,
	}
}

func TestResolvePreserveTree(t *testing.T) {
	// TC-FR8-01: College/Projects/Project1.pdf under a selected root.
	items := []Item{
		item("college", sroot, "FOLDER", "SELECTED", "DISCOVERED"),
		item("projects", "college", "FOLDER", "DISCOVERED", "DISCOVERED"),
		item("pdf", "projects", "FILE", "DISCOVERED", "DISCOVERED"),
	}
	plan := Resolve(items, "PRESERVE", sroot, droot)

	if r := plan.Resolutions["college"]; r.Kind != Resolved || r.ParentID != droot {
		t.Fatalf("college = %+v want RESOLVED@DROOT", r)
	}
	// Nested parents stay PENDING until FR11 verifies the parent mapping —
	// pending must never be mistaken for root (package doc).
	if r := plan.Resolutions["projects"]; r.Kind != Pending {
		t.Fatalf("projects = %+v want PENDING", r)
	}
	if r := plan.Resolutions["pdf"]; r.Kind != Pending {
		t.Fatalf("pdf = %+v want PENDING", r)
	}
	// Mappings exist for both folders; only the placement root carries a
	// concrete expected parent.
	if len(plan.Mappings) != 2 {
		t.Fatalf("mappings = %d want 2", len(plan.Mappings))
	}
	m := plan.Mappings[0]
	if m.ExpectedParentID == nil || *m.ExpectedParentID != droot {
		t.Fatalf("college mapping parent = %v want DROOT", m.ExpectedParentID)
	}
	if plan.Mappings[1].ExpectedParentID != nil {
		t.Fatalf("pending mapping must have nil parent, got %v", *plan.Mappings[1].ExpectedParentID)
	}
}

func TestResolvePreserveLooseFileRecreatesPath(t *testing.T) {
	// TC-FR8-02: A/B/file.pdf with structural ancestors → full path
	// recreated (D-02), each level pending on its parent.
	items := []Item{
		item("A", sroot, "FOLDER", "STRUCTURAL", "DISCOVERED"),
		item("B", "A", "FOLDER", "STRUCTURAL", "DISCOVERED"),
		item("f", "B", "FILE", "DISCOVERED", "DISCOVERED"),
	}
	plan := Resolve(items, "PRESERVE", sroot, droot)
	if r := plan.Resolutions["A"]; r.Kind != Resolved || r.ParentID != droot {
		t.Fatalf("A = %+v want RESOLVED@DROOT (root-level structural)", r)
	}
	if r := plan.Resolutions["B"]; r.Kind != Pending {
		t.Fatalf("B = %+v want PENDING", r)
	}
	if r := plan.Resolutions["f"]; r.Kind != Pending {
		t.Fatalf("f = %+v want PENDING", r)
	}
	if len(plan.Mappings) != 2 {
		t.Fatalf("mappings = %d want 2", len(plan.Mappings))
	}
}

func TestResolveFlatten(t *testing.T) {
	// TC-FR8-03: zero folder mappings; every file expected parent = DROOT.
	items := []Item{
		item("college", sroot, "FOLDER", "SELECTED", "DISCOVERED"),
		item("projects", "college", "FOLDER", "DISCOVERED", "DISCOVERED"),
		item("pdf", "projects", "FILE", "DISCOVERED", "DISCOVERED"),
		item("loose", sroot, "FILE", "DISCOVERED", "DISCOVERED"),
	}
	plan := Resolve(items, "FLATTEN", sroot, droot)
	if len(plan.Mappings) != 0 {
		t.Fatalf("FLATTEN mappings = %d want 0", len(plan.Mappings))
	}
	for _, id := range []string{"pdf", "loose"} {
		if r := plan.Resolutions[id]; r.Kind != Resolved || r.ParentID != droot {
			t.Fatalf("%s = %+v want RESOLVED@DROOT", id, r)
		}
	}
	// Folders are never created in FLATTEN.
	for _, id := range []string{"college", "projects"} {
		if r := plan.Resolutions[id]; r.Kind != None {
			t.Fatalf("%s = %+v want NONE", id, r)
		}
	}
}

func TestResolveNestedSelectedFolderIsPlacementRoot(t *testing.T) {
	// TC-FR8-04: X/B with X unselected → B maps to DROOT; ancestors that
	// are not in the manifest are never recreated.
	items := []Item{
		item("B", "X", "FOLDER", "SELECTED", "DISCOVERED"),
		item("f", "B", "FILE", "DISCOVERED", "DISCOVERED"),
	}
	plan := Resolve(items, "PRESERVE", sroot, droot)
	if r := plan.Resolutions["B"]; r.Kind != Resolved || r.ParentID != droot {
		t.Fatalf("B = %+v want RESOLVED@DROOT (placement root)", r)
	}
	if r := plan.Resolutions["f"]; r.Kind != Pending {
		t.Fatalf("f = %+v want PENDING on B", r)
	}
}

func TestResolveShortcutAndEmptyFolder(t *testing.T) {
	// TC-FR8-05: shortcuts never placed (either mode); an empty selected
	// folder still gets a PRESERVE mapping (summary-only in FLATTEN).
	for _, mode := range []string{"PRESERVE", "FLATTEN"} {
		plan := Resolve([]Item{
			item("sc", sroot, "SHORTCUT", "DISCOVERED", "SKIPPED"),
		}, mode, sroot, droot)
		if r := plan.Resolutions["sc"]; r.Kind != None {
			t.Fatalf("%s shortcut = %+v want NONE", mode, r)
		}
	}
	empty := []Item{item("e", sroot, "FOLDER", "SELECTED", "DISCOVERED")}
	if plan := Resolve(empty, "PRESERVE", sroot, droot); len(plan.Mappings) != 1 {
		t.Fatalf("PRESERVE empty folder mappings = %d want 1", len(plan.Mappings))
	}
	if plan := Resolve(empty, "FLATTEN", sroot, droot); len(plan.Mappings) != 0 {
		t.Fatalf("FLATTEN empty folder mappings = %d want 0", len(plan.Mappings))
	}
}

func TestResolveUnresolvableParentIsBlocked(t *testing.T) {
	// TC-FR8-06 (FR8 E1): a parent that is neither the source root nor a
	// manifest folder is a scan-integrity error — never guessed to root.
	items := []Item{
		item("orphan", "GHOST", "FILE", "DISCOVERED", "DISCOVERED"),
		item("orphanFolder", "GHOST", "FOLDER", "DISCOVERED", "DISCOVERED"),
	}
	plan := Resolve(items, "PRESERVE", sroot, droot)
	for _, id := range []string{"orphan", "orphanFolder"} {
		r := plan.Resolutions[id]
		if r.Kind != Blocked {
			t.Fatalf("%s = %+v want BLOCKED", id, r)
		}
		if r.Reason == "" {
			t.Fatalf("%s blocked without a reason", id)
		}
		if r.ParentID != "" {
			t.Fatalf("%s blocked but carries parent %q", id, r.ParentID)
		}
	}
	// A SELECTED folder is exempt (placement root), a DISCOVERED one is not.
	got := Resolve([]Item{item("sel", "GHOST", "FOLDER", "SELECTED", "DISCOVERED")}, "PRESERVE", sroot, droot)
	if r := got.Resolutions["sel"]; r.Kind != Resolved || r.ParentID != droot {
		t.Fatalf("selected folder = %+v want RESOLVED@DROOT", r)
	}
}

func TestResolveCoversEveryItemAndKindString(t *testing.T) {
	// Every manifest row gets a resolution (no silent drops), and the Kind
	// labels used in audit/details stay stable.
	items := []Item{
		item("a", sroot, "FOLDER", "SELECTED", "DISCOVERED"),
		item("b", "a", "FILE", "DISCOVERED", "DISCOVERED"),
		item("c", "GHOST", "FILE", "DISCOVERED", "DISCOVERED"),
		item("d", sroot, "SHORTCUT", "DISCOVERED", "SKIPPED"),
	}
	plan := Resolve(items, "PRESERVE", sroot, droot)
	if len(plan.Resolutions) != len(items) {
		t.Fatalf("resolutions = %d want %d", len(plan.Resolutions), len(items))
	}
	if Kind(Resolved).String() != "RESOLVED" || Kind(Pending).String() != "PENDING" ||
		Kind(None).String() != "NONE" || Kind(Blocked).String() != "BLOCKED" ||
		Kind(99).String() != "UNKNOWN" {
		t.Fatal("Kind.String labels changed")
	}
}
