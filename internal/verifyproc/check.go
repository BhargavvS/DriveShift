// Package verifyproc implements FR13 file verification: independently
// checking what Google reports for every copied file against the FR6
// manifest snapshot + FR8 plan. Copy success is evidence, never the
// verdict — verification is a separate recorded outcome. The same pure
// checker powers FR12's efficient path (verify from the copy response,
// no extra call) and adoption after uncertainty (method RECONCILED).
package verifyproc

import (
	"strconv"

	"driveshift/internal/adapters/googledrive"
)

// Failure reason codes recorded in last_error_code.
const (
	ReasonDestinationMissing = "DESTINATION_MISSING"
	ReasonTrashed            = "DESTINATION_TRASHED"
	ReasonNameMismatch       = "NAME_MISMATCH"
	ReasonMimeMismatch       = "MIME_MISMATCH"
	ReasonParentMismatch     = "PARENT_MISMATCH"
	ReasonMarkerMismatch     = "MARKER_MISMATCH"
	ReasonIntegrityMismatch  = "SOURCE_CHANGED_OR_COPY_MISMATCH"
)

// Expect is the manifest-side expectation for one copied file.
type Expect struct {
	DestinationID    string
	Name             string
	MimeType         *string // manifest source MIME (nil = unknown, skip check)
	ExpectedParentID string
	DestRootID       string
	MigrationID      string
	SourceEntryID    string
	SourceSize       *int64
	SourceMD5        *string
}

// NormalizeParent applies the absent-parents ≡ destination-root convention
// and returns the parent to record as actual_destination_parent_id.
func NormalizeParent(parents []string, destRootID string) string {
	if len(parents) == 0 {
		return destRootID
	}
	return parents[0]
}

func parentsMatch(parents []string, expectedParent, destRootID string) bool {
	if len(parents) == 0 {
		return expectedParent == destRootID
	}
	return len(parents) == 1 && parents[0] == expectedParent
}

// CheckCopy runs the FR13 §3.2 file checks against a destination file
// representation (copy response or targeted files.get). On pass it returns
// the verification method: METADATA_CHECKSUM when both sides carry an MD5,
// else METADATA (native files verify on metadata alone, E7 — a report must
// never claim byte parity for them). On failure it returns a reason code.
func CheckCopy(f *googledrive.File, e Expect) (method, reason string) {
	if f == nil || f.ID == "" || (e.DestinationID != "" && f.ID != e.DestinationID) {
		return "", ReasonDestinationMissing
	}
	if f.Trashed {
		return "", ReasonTrashed
	}
	if f.Name != e.Name {
		return "", ReasonNameMismatch
	}
	if e.MimeType != nil && *e.MimeType != "" && f.MimeType != *e.MimeType {
		return "", ReasonMimeMismatch
	}
	if !parentsMatch(f.Parents, e.ExpectedParentID, e.DestRootID) {
		return "", ReasonParentMismatch
	}
	if f.AppProperties[googledrive.MarkerMigrationID] != e.MigrationID ||
		f.AppProperties[googledrive.MarkerSourceEntryID] != e.SourceEntryID {
		return "", ReasonMarkerMismatch
	}
	// Integrity when both sides provide it (E6: mismatch is honest failure —
	// the copy took current content, the snapshot is frozen).
	if e.SourceMD5 != nil && *e.SourceMD5 != "" && f.Md5Checksum != "" {
		if f.Md5Checksum != *e.SourceMD5 {
			return "", ReasonIntegrityMismatch
		}
		return "METADATA_CHECKSUM", ""
	}
	if e.SourceSize != nil && f.Size != nil {
		destSize, err := strconv.ParseInt(*f.Size, 10, 64)
		if err != nil || destSize != *e.SourceSize {
			return "", ReasonIntegrityMismatch
		}
	}
	return "METADATA", ""
}
