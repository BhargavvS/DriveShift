// Package scanner implements FR6: the durable BFS discovery scanner that
// turns FR9's SELECTED root rows into a complete manifest (migration_items
// + migration_scan_tasks) before any folder/file phase runs. Later phases
// read only the manifest; discovery never recurs.
package scanner

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"time"

	"driveshift/internal/adapters/googledrive"
)

const (
	folderMimeType   = "application/vnd.google-apps.folder"
	shortcutMimeType = "application/vnd.google-apps.shortcut"

	// maxDepth caps manifest nesting (FR6 E9): beyond it the scan fails
	// INCOMPLETE rather than recursing without bound.
	maxDepth = 100

	selectionSelected   = "SELECTED"
	selectionDiscovered = "DISCOVERED"
	selectionStructural = "STRUCTURAL"

	reasonShortcutSkipped = "SHORTCUT_SKIPPED"
)

// metaFile is the scanner's view of one Drive file (from the adapter).
type metaFile struct {
	ID       string
	Name     string
	MimeType string
	Size     *string
	MD5      string
	Modified string
	Parents  []string
	WebView  string
	Trashed  bool
	Shortcut bool
}

func fromAdapter(f *googledrive.File) *metaFile {
	return &metaFile{
		ID: f.ID, Name: f.Name, MimeType: f.MimeType, Size: f.Size,
		MD5: f.Md5Checksum, Modified: f.ModifiedTime, Parents: f.Parents,
		WebView: f.WebViewLink, Trashed: f.Trashed,
		Shortcut: f.MimeType == shortcutMimeType,
	}
}

func entryType(mime string) string {
	switch mime {
	case folderMimeType:
		return "FOLDER"
	case shortcutMimeType:
		return "SHORTCUT"
	default:
		return "FILE"
	}
}

// firstParent is the Drive parent recorded for manifest rows: the first
// listed parent, normalised to the listed folder when Drive omits parents
// (top-level items carry the concrete source root ID, never NULL — FR6 §3.5).
func firstParent(parents []string, fallback string) string {
	if len(parents) > 0 && parents[0] != "" {
		return parents[0]
	}
	return fallback
}

func parseSize(s *string) *int64 {
	if s == nil {
		return nil
	}
	n, err := strconv.ParseInt(*s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func parseModified(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// itemRow is one planned migration_items insert. ParentSourceID references
// the parent manifest row by its Drive source ID ("" = no manifest parent);
// the executor resolves it to parent_item_id.
type itemRow struct {
	ID             string
	SourceEntryID  string
	SourceParentID string
	ParentSourceID string
	EntryType      string
	SelectionType  string
	Name           string
	MimeType       *string
	SizeBytes      *int64
	MD5            *string
	Modified       *time.Time
	WebViewLink    *string
	Depth          int
	CopyStatus     string
	SkipReason     *string
}

func rowFromMeta(m *metaFile, id string, sourceParentID, parentSourceID, selectionType string, depth int) itemRow {
	copyStatus := "PENDING"
	var skipReason *string
	if m.Shortcut {
		copyStatus = "SKIPPED"
		skipReason = strPtrOrNil(reasonShortcutSkipped)
	}
	return itemRow{
		ID: id, SourceEntryID: m.ID, SourceParentID: sourceParentID,
		ParentSourceID: parentSourceID, EntryType: entryType(m.MimeType),
		SelectionType: selectionType, Name: m.Name,
		MimeType: strPtrOrNil(m.MimeType), SizeBytes: parseSize(m.Size),
		MD5: strPtrOrNil(m.MD5), Modified: parseModified(m.Modified),
		WebViewLink: strPtrOrNil(m.WebView),
		Depth:       depth, CopyStatus: copyStatus, SkipReason: skipReason,
	}
}

// taskRow is one planned migration_scan_tasks insert.
type taskRow struct {
	ID             string
	SourceFolderID string
	Depth          int
}

// --- seed planning (FR6 §3.2) ------------------------------------------------

// seedRootRow is one SELECTED root row already stored by FR9.
type seedRootRow struct {
	ItemID         string
	SourceID       string
	SourceParentID string
	EntryType      string
}

type fileUpdate struct {
	ItemID         string
	ParentSourceID string // "" = no manifest parent (root-level)
	Depth          int
}

type seedPlan struct {
	Structural  []itemRow
	FileUpdates []fileUpdate
	Tasks       []taskRow
}

// planSeed is pure: it turns FR9's SELECTED roots plus (PRESERVE only) each
// selected file's root-first ancestor chain into structural manifest rows,
// file depth/parent refinements, and one scan task per selected folder.
// Ancestor chains are fetched by the caller; depths here are manifest depths
// (folder roots and top structural rows are depth 0).
func planSeed(roots []seedRootRow, chains map[string][]*metaFile, rootID, mode string, idGen func() string) seedPlan {
	plan := seedPlan{}
	seenStructural := map[string]bool{}
	for _, r := range roots {
		switch r.EntryType {
		case "FOLDER":
			plan.Tasks = append(plan.Tasks, taskRow{ID: idGen(), SourceFolderID: r.SourceID, Depth: 0})
		case "FILE":
			if mode != "PRESERVE" {
				continue
			}
			chain := chains[r.ItemID] // root-first ancestors
			for i, anc := range chain {
				if seenStructural[anc.ID] {
					continue
				}
				seenStructural[anc.ID] = true
				parentSourceID := rootID
				parentItemSource := ""
				if i > 0 {
					parentSourceID = chain[i-1].ID
					parentItemSource = chain[i-1].ID
				}
				plan.Structural = append(plan.Structural, rowFromMeta(anc, idGen(),
					parentSourceID, parentItemSource, selectionStructural, i))
			}
			upd := fileUpdate{ItemID: r.ItemID, Depth: len(chain)}
			if len(chain) > 0 {
				upd.ParentSourceID = chain[len(chain)-1].ID
			}
			plan.FileUpdates = append(plan.FileUpdates, upd)
		}
	}
	return plan
}

// --- scan page planning (FR6 §3.3) -------------------------------------------

type pagePlan struct {
	Rows          []itemRow
	Subtasks      []taskRow
	DepthExceeded bool
}

// planPage is pure: one Drive page under folderID becomes manifest rows
// (DISCOVERED, shortcuts SKIPPED and never traversed, trashed skipped
// defensively) plus one subtask per discovered folder. Depth beyond the
// cap still records the row but no subtask, and flags the task failed so
// the scan ends INCOMPLETE instead of recursing forever (E9).
func planPage(folderID string, folderDepth int, files []googledrive.File, idGen func() string) pagePlan {
	plan := pagePlan{}
	for i := range files {
		m := fromAdapter(&files[i])
		if m.Trashed {
			continue // belt and braces (E11); query already excludes trashed
		}
		depth := folderDepth + 1
		row := rowFromMeta(m, idGen(), firstParent(m.Parents, folderID), folderID, selectionDiscovered, depth)
		plan.Rows = append(plan.Rows, row)
		if row.EntryType == "FOLDER" {
			if depth > maxDepth {
				plan.DepthExceeded = true
				continue
			}
			plan.Subtasks = append(plan.Subtasks, taskRow{ID: idGen(), SourceFolderID: m.ID, Depth: depth})
		}
	}
	return plan
}

func randomUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func randomIDGen() func() string {
	return func() string {
		id, err := randomUUID()
		if err != nil {
			// crypto/rand failure is unrecoverable for UUID minting.
			panic(err)
		}
		return id
	}
}
