package accounts

import (
	"testing"
	"time"

	"driveshift/internal/adapters/googledrive"
)

// TC-STORAGE-UNIT-*: FR3 §3.2 normalisation (E1/E2/E8).

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestNormalizeStorageNormal(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	snap := normalizeStorage(googledrive.StorageQuota{
		Limit: "15000000000", Usage: "8200000000", UsageInDrive: "7900000000", UsageTrash: "300000000",
	}, at)
	if deref(snap.QuotaBytesTotal) != "15000000000" || deref(snap.QuotaBytesUsed) != "8200000000" ||
		deref(snap.QuotaBytesUsedInDrive) != "7900000000" || deref(snap.QuotaBytesUsedTrash) != "300000000" ||
		deref(snap.QuotaBytesFree) != "6800000000" {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.Unlimited || snap.OverQuota || !snap.StorageAvailable || !snap.RetrievedAt.Equal(at) {
		t.Fatalf("flags = %+v", snap)
	}
}

func TestNormalizeStorageUnlimitedVariants(t *testing.T) {
	// "-1", absent, and unparsable limits all mean unlimited-unknown (E1):
	// null total/free, never negative bytes.
	for _, limit := range []string{"-1", "", "garbage", "1.5"} {
		snap := normalizeStorage(googledrive.StorageQuota{Limit: limit, Usage: "100"}, time.Now())
		if !snap.Unlimited || snap.QuotaBytesTotal != nil || snap.QuotaBytesFree != nil {
			t.Fatalf("limit %q snap = %+v", limit, snap)
		}
		if deref(snap.QuotaBytesUsed) != "100" {
			t.Fatalf("usage lost for limit %q: %q", limit, deref(snap.QuotaBytesUsed))
		}
	}
}

func TestNormalizeStorageOverQuotaClamps(t *testing.T) {
	snap := normalizeStorage(googledrive.StorageQuota{Limit: "100", Usage: "250"}, time.Now())
	if deref(snap.QuotaBytesFree) != "0" || !snap.OverQuota {
		t.Fatalf("over-quota snap = %+v free=%q", snap, deref(snap.QuotaBytesFree))
	}
	// Exactly full: free 0 but NOT over quota.
	snap = normalizeStorage(googledrive.StorageQuota{Limit: "100", Usage: "100"}, time.Now())
	if deref(snap.QuotaBytesFree) != "0" || snap.OverQuota {
		t.Fatalf("exactly-full = %+v", snap)
	}
	// Limit 0 transient (E2): used>0 -> clamp 0 + overQuota; used 0 -> free 0.
	snap = normalizeStorage(googledrive.StorageQuota{Limit: "0", Usage: "5"}, time.Now())
	if deref(snap.QuotaBytesTotal) != "0" || deref(snap.QuotaBytesFree) != "0" || !snap.OverQuota {
		t.Fatalf("limit0 = %+v", snap)
	}
}

func TestNormalizeStorageMissingUsageFields(t *testing.T) {
	// Usage unreported: total known, free unknown (null) — never fabricated  (FR3 E1/E5 spirit).
	snap := normalizeStorage(googledrive.StorageQuota{Limit: "1000"}, time.Now())
	if snap.QuotaBytesUsed != nil || snap.QuotaBytesFree != nil || snap.QuotaBytesUsedInDrive != nil || snap.QuotaBytesUsedTrash != nil {
		t.Fatalf("missing-usage snap = %+v", snap)
	}
	if deref(snap.QuotaBytesTotal) != "1000" || snap.Unlimited {
		t.Fatalf("total = %+v", snap)
	}
	// Unparsable subfields -> null individually, others preserved.
	snap = normalizeStorage(googledrive.StorageQuota{Limit: "1000", Usage: "x", UsageInDrive: "10", UsageTrash: "y"}, time.Now())
	if snap.QuotaBytesUsed != nil || deref(snap.QuotaBytesUsedInDrive) != "10" || snap.QuotaBytesUsedTrash != nil {
		t.Fatalf("partial snap = %+v", snap)
	}
}

func TestNormalizeStorageHugeValuesPreservedAsStrings(t *testing.T) {
	// >2^53 (PB-scale Workspace, FR3 E8): string wire values must round-trip exactly.
	big := "9007199254740993000" // > 2^53
	snap := normalizeStorage(googledrive.StorageQuota{Limit: big, Usage: "1"}, time.Now())
	if deref(snap.QuotaBytesTotal) != big {
		t.Fatalf("total = %q", deref(snap.QuotaBytesTotal))
	}
	if deref(snap.QuotaBytesFree) != "9007199254740992999" {
		t.Fatalf("free = %q", deref(snap.QuotaBytesFree))
	}
}

func TestParseBytesAndStrPtr(t *testing.T) {
	if parseBytes("") != nil || parseBytes("x") != nil || parseBytes("1.5") != nil {
		t.Fatal("bad inputs must be nil")
	}
	if v := parseBytes("-5"); v == nil || *v != -5 {
		t.Fatalf("negative parse = %v (normalizeStorage guards -1 limit separately)", v)
	}
	if v := parseBytes("007"); v == nil || *v != 7 {
		t.Fatalf("leading zeros = %v", v)
	}
	if strPtr(nil) != nil {
		t.Fatal("strPtr(nil) must be nil")
	}
	seven := int64(7)
	if s := strPtr(&seven); s == nil || *s != "7" {
		t.Fatalf("strPtr = %v", s)
	}
}
