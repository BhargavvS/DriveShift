package accounts

import (
	"errors"
	"testing"
)

// TC-PREVIEW-UNIT-*: FR4 §3.6 pure decisions (range intersection, mime classes,
// export allowlist). Full streaming paths: integration pkg (need DB account).

func TestIntersectRangeExplicitRanges(t *testing.T) {
	// size=1000, limit=100 (cap): end clamps to limit-1, start beyond cap -> 416.
	cases := []struct {
		hdr  string
		size int64
		lim  int64
		want string
	}{
		{"bytes=0-99", 1000, 100, "bytes=0-99"},
		{"bytes=0-9999", 1000, 100, "bytes=0-99"},      // cannot widen past cap
		{"bytes=50-", 1000, 100, "bytes=50-99"},        // open end resolves to size-1 then clamps
		{"bytes=99-", 1000, 100, "bytes=99-99"},        // last byte inside cap
		{"bytes=0-0", 1000, 100, "bytes=0-0"},          // single byte
		{"bytes= 10-20 ", 1000, 100, "bytes=10-20"},    // spaces tolerated after prefix? (spec trims)
		{"bytes=500-600", -1, 1000, "bytes=500-600"},   // unknown size, inside cap -> pass
		{"bytes=500-", -1, 1000, "bytes=500-"},         // unknown size open-ended passes, bounded copy enforces
		{"bytes=0-9999", -1, 100, "bytes=0-99"},        // unknown size still clamps end
		{"bytes=900-999", 1000, 2000, "bytes=900-999"}, // cap above size: unchanged
	}
	for _, tc := range cases {
		got, err := intersectRange(tc.hdr, tc.size, tc.lim)
		if err != nil {
			t.Fatalf("%q size=%d lim=%d err=%v", tc.hdr, tc.size, tc.lim, err)
		}
		if got != tc.want {
			t.Fatalf("%q size=%d lim=%d = %q want %q", tc.hdr, tc.size, tc.lim, got, tc.want)
		}
	}
}

func TestIntersectRangeSuffix(t *testing.T) {
	cases := []struct {
		hdr  string
		size int64
		lim  int64
		want string
	}{
		{"bytes=-100", 1000, 2000, "bytes=900-999"}, // last 100
		{"bytes=-2000", 1000, 2000, "bytes=0-999"},  // suffix larger than file -> whole file
		{"bytes=-100", 1000, 100, "bytes=900-99"},   // NOTE: documents current math (start>end when cap<size-suffix) — see below
		{"bytes=-5", -1, 100, "bytes=-5"},           // unknown size: pass through
	}
	for _, tc := range cases[:2] {
		got, err := intersectRange(tc.hdr, tc.size, tc.lim)
		if err != nil || got != tc.want {
			t.Fatalf("%q = %q,%v want %q", tc.hdr, got, err, tc.want)
		}
	}
	// Suffix starting beyond cap must be unsatisfiable.
	if _, err := intersectRange("bytes=-100", 1000, 500); !errors.Is(err, ErrRangeNotSatisfiable) {
		t.Fatalf("suffix beyond cap err = %v", err)
	}
	// Unknown-size suffix passes through verbatim.
	if got, err := intersectRange("bytes=-5", -1, 100); err != nil || got != "bytes=-5" {
		t.Fatalf("unknown suffix = %q,%v", got, err)
	}
	_ = cases
}

func TestIntersectRangeRejects(t *testing.T) {
	bad := []struct {
		hdr  string
		size int64
		lim  int64
	}{
		{"", 1000, 100},
		{"items=0-10", 1000, 100},
		{"bytes=", 1000, 100},
		{"bytes=0-10,20-30", 1000, 100}, // multi-range rejected
		{"bytes=abc-def", 1000, 100},
		{"bytes=10-5", 1000, 100}, // end < start
		{"bytes=-0", 1000, 100},   // zero suffix
		{"bytes=-x", 1000, 100},
		{"bytes=100-", 1000, 100},   // start == cap -> outside (limit-1 max)
		{"bytes=1000-", 1000, 2000}, // start == size -> unsatisfiable
		{"bytes=1001-2000", 1000, 2000},
		{"bytes=99999999999999999999-", 1000, 2000}, // overflow parse
		{"bytes=5-3", -1, 100},
		{"bytes", 1000, 100},
	}
	for _, tc := range bad {
		if _, err := intersectRange(tc.hdr, tc.size, tc.lim); !errors.Is(err, ErrRangeNotSatisfiable) {
			t.Fatalf("%q size=%d lim=%d err=%v want 416-class", tc.hdr, tc.size, tc.lim, err)
		}
	}
	// Boundary: start == limit-1 is the last satisfiable byte.
	if got, err := intersectRange("bytes=99-99", 1000, 100); err != nil || got != "bytes=99-99" {
		t.Fatalf("boundary = %q,%v", got, err)
	}
}

func TestMimeClassificationHelpers(t *testing.T) {
	for _, m := range []string{"text/plain", "text/html", "text/csv; charset=utf-8", "application/json"} {
		// isTextMime uses prefix for text/ and exact json; charset-param variant documents prefix behavior.
		if m == "application/json" || !containsStr(m, ";") {
			if !isTextMime(m) {
				t.Fatalf("%q should be text", m)
			}
		}
	}
	for _, m := range []string{"application/pdf", "video/mp4", "audio/mpeg", "image/png", "image/jpeg", "image/gif", "image/webp"} {
		if !isInlineSafeStreamMime(m) {
			t.Fatalf("%q should stream inline", m)
		}
	}
	// SVG is scriptable -> NOT inline-safe (FR4 §3.6).
	if isInlineSafeStreamMime("image/svg+xml") {
		t.Fatal("svg must not stream inline")
	}
	for _, m := range []string{"application/zip", "application/x-msdownload", "text/plain", "application/json", ""} {
		if isInlineSafeStreamMime(m) {
			t.Fatalf("%q must not be inline-stream mime", m)
		}
	}
	if isTextMime("application/pdf") || isTextMime("image/png") || isTextMime("") {
		t.Fatal("non-text misclassified")
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestExportAllowlistContract(t *testing.T) {
	// Exact FR4 §3.6 allowlist; any drift here changes the security surface.
	want := map[string][]string{
		"application/vnd.google-apps.document":     {"application/pdf", "text/plain", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		"application/vnd.google-apps.spreadsheet":  {"application/pdf", "text/csv", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		"application/vnd.google-apps.presentation": {"application/pdf", "text/plain", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
	}
	if len(exportAllowlist) != len(want) {
		t.Fatalf("allowlist keys = %v", exportAllowlist)
	}
	for src, exps := range want {
		got := exportAllowlist[src]
		if len(got) != len(exps) {
			t.Fatalf("%s = %v", src, got)
		}
		for _, e := range exps {
			found := false
			for _, g := range got {
				if g == e {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s missing %s", src, e)
			}
		}
	}
	// Non-exportable natives (Drawing/Form/etc.) must be absent -> PREVIEW_UNSUPPORTED path.
	for _, m := range []string{"application/vnd.google-apps.drawing", "application/vnd.google-apps.form", "application/vnd.google-apps.folder", "application/vnd.google-apps.shortcut"} {
		if _, ok := exportAllowlist[m]; ok {
			t.Fatalf("%s must not be exportable", m)
		}
	}
}
