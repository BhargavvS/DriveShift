// Package placement implements FR8: automatic placement of the frozen FR6
// manifest. Resolve is a pure function of manifest + mode + the two concrete
// root IDs (no Google calls); the scanner's post-scan planning step persists
// its output (FR8 §3.3 moment 1): concrete expected parents for root-level
// and FLATTEN items, folder mappings for PRESERVE, and BLOCKED stamps for
// unresolvable items. Nested PRESERVE parents stay pending (NULL) until the
// parent folder mapping verifies in FR11 — then the barrier stamps the rest.
// Pending must never be mistaken for root: root is always the concrete
// destination root ID, never NULL or a sentinel.
package placement

import "fmt"

// Item is one manifest row's placement-relevant projection.
type Item struct {
	SourceEntryID  string
	SourceParentID string
	EntryType      string // FILE | FOLDER | SHORTCUT
	SelectionType  string // SELECTED | DISCOVERED | STRUCTURAL
	CopyStatus     string // SKIPPED for shortcut rows
	Name           string
}

type Kind int

const (
	// Resolved: expected destination parent is concrete (ParentID set).
	Resolved Kind = iota
	// Pending: parent is a manifest folder whose destination ID is not
	// known yet (FR11 stamps it when the parent mapping verifies).
	Pending
	// None: never placed (FLATTEN folders, skipped shortcuts).
	None
	// Blocked: source parent is neither the source root nor a manifest
	// folder — a scan-integrity error, never guessed to root (FR8 E1).
	Blocked
)

func (k Kind) String() string {
	switch k {
	case Resolved:
		return "RESOLVED"
	case Pending:
		return "PENDING"
	case None:
		return "NONE"
	case Blocked:
		return "BLOCKED"
	}
	return "UNKNOWN"
}

type Resolution struct {
	Kind     Kind
	ParentID string // set iff Kind == Resolved
	Reason   string // set iff Kind == Blocked
}

// Mapping is one planned migration_folder_mappings row (PRESERVE only).
type Mapping struct {
	SourceFolderID       string
	SourceParentFolderID string
	FolderName           string
	// ExpectedParentID is the destination root for root-level and
	// placement-root folders, nil while pending parent verification.
	ExpectedParentID *string
}

type Plan struct {
	Resolutions map[string]Resolution // source entry ID → resolution
	Mappings    []Mapping             // PRESERVE only; empty in FLATTEN
}

// Resolve computes the FR8 placement plan (§3.1):
//
//	SKIPPED shortcut                    → NONE
//	FLATTEN file                        → destination root
//	FLATTEN folder                      → NONE (not created)
//	PRESERVE, source_parent == SROOT    → destination root
//	PRESERVE, parent is manifest folder → PENDING (via parent mapping)
//	PRESERVE, SELECTED folder whose parent is unselected/not in manifest
//	                                    → destination root (placement root, §2)
//	otherwise                           → BLOCKED (E1, never guessed to root)
func Resolve(items []Item, mode, sourceRootID, destRootID string) Plan {
	plan := Plan{Resolutions: make(map[string]Resolution, len(items))}
	folderIDs := map[string]bool{}
	for _, it := range items {
		if it.EntryType == "FOLDER" {
			folderIDs[it.SourceEntryID] = true
		}
	}
	for _, it := range items {
		plan.Resolutions[it.SourceEntryID] = resolveItem(it, mode, sourceRootID, destRootID, folderIDs)
	}
	if mode == "PRESERVE" {
		for _, it := range items {
			if it.EntryType != "FOLDER" {
				continue
			}
			m := Mapping{
				SourceFolderID:       it.SourceEntryID,
				SourceParentFolderID: it.SourceParentID,
				FolderName:           it.Name,
			}
			if r := plan.Resolutions[it.SourceEntryID]; r.Kind == Resolved {
				dest := r.ParentID
				m.ExpectedParentID = &dest
			}
			plan.Mappings = append(plan.Mappings, m)
		}
	}
	return plan
}

func resolveItem(it Item, mode, sourceRootID, destRootID string, folderIDs map[string]bool) Resolution {
	if it.EntryType == "SHORTCUT" || it.CopyStatus == "SKIPPED" {
		return Resolution{Kind: None}
	}
	if mode == "FLATTEN" {
		if it.EntryType == "FILE" {
			return Resolution{Kind: Resolved, ParentID: destRootID}
		}
		return Resolution{Kind: None}
	}
	// PRESERVE
	switch {
	case it.SourceParentID == sourceRootID:
		return Resolution{Kind: Resolved, ParentID: destRootID}
	case folderIDs[it.SourceParentID]:
		return Resolution{Kind: Pending}
	case it.EntryType == "FOLDER" && it.SelectionType == "SELECTED":
		// Placement root (§2/E5): a selected folder maps directly under the
		// destination root; its unselected ancestors are not recreated.
		return Resolution{Kind: Resolved, ParentID: destRootID}
	default:
		return Resolution{Kind: Blocked, Reason: fmt.Sprintf(
			"source parent %q is neither the source root nor a manifest folder", it.SourceParentID)}
	}
}
