package accounts

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"driveshift/internal/adapters/googledrive"
	"driveshift/internal/crypto"
)

// TC-BROWSE-UNIT-*: FR4 §3.2-3.5 pure logic (page size/order/search/cursor/item).

func strp(s string) *string { return &s }

func TestEffectivePageSize(t *testing.T) {
	if _, err := effectivePageSize(0); !errors.Is(err, ErrBrowseValidation) {
		t.Fatalf("0 err = %v", err)
	}
	if _, err := effectivePageSize(-3); !errors.Is(err, ErrBrowseValidation) {
		t.Fatalf("negative err = %v", err)
	}
	for in, want := range map[int]int{1: 1, 50: 50, 100: 100, 101: 100, 100000: 100} {
		got, err := effectivePageSize(in)
		if err != nil || got != want {
			t.Fatalf("in %d = %d,%v want %d", in, got, err, want)
		}
	}
}

func TestEffectiveOrderByAllowlist(t *testing.T) {
	for _, ok := range []string{"", "name", "modifiedTime desc", "folder,name", "folder,modifiedTime desc"} {
		got, err := effectiveOrderBy(ok)
		if err != nil {
			t.Fatalf("%q err %v", ok, err)
		}
		if ok == "" && got != "name" {
			t.Fatalf("default = %q", got)
		}
	}
	for _, bad := range []string{"NAME", "modifiedTime", "name desc", "folder", "name,modifiedTime", " name", "name ", "createdTime", "name;drop", "name/**/"} {
		if _, err := effectiveOrderBy(bad); !errors.Is(err, ErrBrowseValidation) {
			t.Fatalf("%q must reject: %v", bad, err)
		}
	}
}

func TestEscapeDriveQueryValueOrder(t *testing.T) {
	// Spec order: backslash first, then apostrophe (FR4 §3.5). Reversing the
	// order would double-escape; assert exact output.
	cases := map[string]string{
		"plain":            "plain",
		"o'clock":          `o\'clock`,
		`back\slash`:       `back\\slash`,
		`a\'b`:             `a\\\'b`,
		`'`:                `\'`,
		``:                 ``,
		`C:\Users\o'brien`: `C:\\Users\\o\'brien`,
	}
	for in, want := range cases {
		if got := escapeDriveQueryValue(in); got != want {
			t.Fatalf("escape(%q) = %q want %q", in, got, want)
		}
	}
}

func TestNormalizeSearchQuery(t *testing.T) {
	ok := map[string]string{"  report  ": "report", "a": "a", strings.Repeat("x", 200): strings.Repeat("x", 200), "with space inside": "with space inside", "ünïcödé ✓": "ünïcödé ✓"}
	for in, want := range ok {
		got, err := normalizeSearchQuery(in)
		if err != nil || got != want {
			t.Fatalf("q=%q got %q,%v", in, got, err)
		}
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", 201), "a\nb", "a\rb", "a\tb", "a\x00b", strings.Repeat("✓", 201)} {
		// Note: 201 runes of multibyte char exceeds rune cap even though bytes differ.
		if _, err := normalizeSearchQuery(bad); !errors.Is(err, ErrBrowseValidation) {
			t.Fatalf("q=%q must reject: %v", bad, err)
		}
	}
	// 200 multibyte runes is allowed (cap is runes, not bytes).
	if _, err := normalizeSearchQuery(strings.Repeat("✓", 200)); err != nil {
		t.Fatalf("200-rune query must pass: %v", err)
	}
}

func TestNormalizeItemTypeDerivation(t *testing.T) {
	mk := func(mime string, size *string) *googledrive.File {
		return &googledrive.File{ID: "i", Name: "n", MimeType: mime, Size: size, Parents: nil}
	}
	size := "123"
	if it := normalizeItem(mk("application/vnd.google-apps.folder", nil), false); it.Type != "FOLDER" {
		t.Fatalf("folder type = %q", it.Type)
	}
	sc := normalizeItem(&googledrive.File{ID: "i", MimeType: "application/vnd.google-apps.shortcut",
		ShortcutDetails: &googledrive.ShortcutDetails{TargetID: "t", TargetMimeType: "application/pdf"}}, false)
	if sc.Type != "SHORTCUT" || sc.ShortcutTargetID == nil || *sc.ShortcutTargetID != "t" {
		t.Fatalf("shortcut = %+v", sc)
	}
	if it := normalizeItem(mk("application/pdf", &size), false); it.Type != "FILE" || it.SizeBytes == nil || *it.SizeBytes != "123" {
		t.Fatalf("pdf = %+v", it)
	}
	// Native files: size suppressed even if Google sent one (E12).
	if it := normalizeItem(mk("application/vnd.google-apps.document", &size), false); it.Type != "FILE" || it.SizeBytes != nil {
		t.Fatalf("native = %+v", it)
	}
	// Parents nil -> empty slice (JSON [] not null); trashed only when requested.
	it := normalizeItem(mk("text/plain", nil), false)
	if it.Parents == nil || len(it.Parents) != 0 || it.Trashed != nil {
		t.Fatalf("parents/trashed = %+v", it)
	}
	it2 := normalizeItem(&googledrive.File{MimeType: "text/plain", Trashed: true}, true)
	if it2.Trashed == nil || !*it2.Trashed {
		t.Fatalf("trashed flag = %+v", it2.Trashed)
	}
	// Empty link fields -> nil pointers (wire nulls); shared passes through.
	it3 := normalizeItem(&googledrive.File{MimeType: "text/plain", Shared: true}, false)
	if it3.ThumbnailURL != nil || it3.WebViewLink != nil || !it3.Shared {
		t.Fatalf("links = %+v", it3)
	}
	if !isGoogleNative("application/vnd.google-apps.folder") || isGoogleNative("application/pdf") || isGoogleNative("") {
		t.Fatal("isGoogleNative wrong")
	}
	if strOrNil("") != nil || *strOrNil("x") != "x" {
		t.Fatal("strOrNil wrong")
	}
}

func TestEqualStrPtr(t *testing.T) {
	a, b := strp("x"), strp("x")
	c := strp("y")
	if !equalStrPtr(a, b) || equalStrPtr(a, c) || !equalStrPtr(nil, nil) || equalStrPtr(a, nil) || equalStrPtr(nil, a) {
		t.Fatal("equalStrPtr wrong")
	}
}

// --- cursor (FR4 §3.3) --------------------------------------------------------

func cursorService(t *testing.T) *Service {
	t.Helper()
	box, err := crypto.NewBox(bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &Service{CursorBox: box}
}

func TestCursorRoundTripListAndSearch(t *testing.T) {
	s := cursorService(t)
	cur, err := s.encodeCursor(cursorPayload{
		UserID: "u1", AccountID: "a1", Operation: operationList,
		ParentID: strp("folder9"), OrderBy: "name", PageSize: 50, GooglePageToken: "secret-google-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Google token must not be readable in the cursor (encrypted, FR4 §3.3).
	raw, _ := base64.RawURLEncoding.DecodeString(cur)
	if strings.Contains(cur, "secret-google-token") || bytes.Contains(raw, []byte("secret-google-token")) {
		t.Fatal("google page token leaked in cursor")
	}
	got, err := s.decodeCursor(cur, "u1", operationList, "a1", strp("folder9"), nil, "name", 50)
	if err != nil || got != "secret-google-token" {
		t.Fatalf("decode = %q,%v", got, err)
	}
	// Root LIST (parent nil) round-trips.
	cur2, _ := s.encodeCursor(cursorPayload{UserID: "u1", AccountID: "a1", Operation: operationList, OrderBy: "name", PageSize: 50, GooglePageToken: "gt2"})
	if got, err := s.decodeCursor(cur2, "u1", operationList, "a1", nil, nil, "name", 50); err != nil || got != "gt2" {
		t.Fatalf("root decode = %q,%v", got, err)
	}
	// SEARCH round-trip.
	cur3, _ := s.encodeCursor(cursorPayload{UserID: "u1", AccountID: "a1", Operation: operationSearch, Query: strp("report"), OrderBy: "name", PageSize: 20, GooglePageToken: "gt3"})
	if got, err := s.decodeCursor(cur3, "u1", operationSearch, "a1", nil, strp("report"), "name", 20); err != nil || got != "gt3" {
		t.Fatalf("search decode = %q,%v", got, err)
	}
}

func TestCursorRejectsCrossContextAndTamper(t *testing.T) {
	s := cursorService(t)
	parent := strp("folder9")
	cur, _ := s.encodeCursor(cursorPayload{
		UserID: "u1", AccountID: "a1", Operation: operationList,
		ParentID: parent, OrderBy: "name", PageSize: 50, GooglePageToken: "gt",
	})
	reject := func(name, c, user, op, acc string, par, q *string, order string, size int) {
		t.Helper()
		if _, err := s.decodeCursor(c, user, op, acc, par, q, order, size); !errors.Is(err, ErrPageTokenInvalid) {
			t.Fatalf("%s: err = %v want PAGE_TOKEN_INVALID", name, err)
		}
	}
	reject("cross-user", cur, "u2", operationList, "a1", parent, nil, "name", 50)
	reject("cross-account", cur, "u1", operationList, "a2", parent, nil, "name", 50)
	reject("cross-operation LIST->SEARCH", cur, "u1", operationSearch, "a1", parent, nil, "name", 50)
	reject("other parent", cur, "u1", operationList, "a1", strp("other"), nil, "name", 50)
	reject("root instead of folder", cur, "u1", operationList, "a1", nil, nil, "name", 50)
	reject("query injected", cur, "u1", operationList, "a1", parent, strp("x"), "name", 50)
	reject("other orderBy", cur, "u1", operationList, "a1", parent, nil, "folder,name", 50)
	reject("other pageSize", cur, "u1", operationList, "a1", parent, nil, "name", 20)
	// Tampered ciphertext (flip a byte).
	raw, _ := base64.RawURLEncoding.DecodeString(cur)
	raw[len(raw)-1] ^= 0xff
	reject("tampered", base64.RawURLEncoding.EncodeToString(raw), "u1", operationList, "a1", parent, nil, "name", 50)
	// Garbage / empty-ish / oversized inputs.
	reject("not base64", "!!!", "u1", operationList, "a1", parent, nil, "name", 50)
	reject("base64 but not ciphertext", base64.RawURLEncoding.EncodeToString([]byte("hello world hello")), "u1", operationList, "a1", parent, nil, "name", 50)
	reject("oversized >4096 chars", strings.Repeat("A", 4097), "u1", operationList, "a1", parent, nil, "name", 50)
	// Shorter than nonce.
	reject("too short ct", base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3}), "u1", operationList, "a1", parent, nil, "name", 50)
}

func TestCursorExpiryAndSearchQueryBinding(t *testing.T) {
	s := cursorService(t)
	// Craft an expired cursor manually (encodeCursor always sets +15m).
	payload := cursorPayload{
		UserID: "u1", AccountID: "a1", Operation: operationSearch, Query: strp("report"),
		OrderBy: "name", PageSize: 50, GooglePageToken: "gt", ExpiresAt: time.Now().UTC().Add(-time.Minute),
	}
	raw, _ := json.Marshal(payload)
	ct, err := s.CursorBox.Encrypt(string(raw), cursorAAD("u1", operationSearch, "a1"))
	if err != nil {
		t.Fatal(err)
	}
	expired := base64.RawURLEncoding.EncodeToString(ct)
	if _, err := s.decodeCursor(expired, "u1", operationSearch, "a1", nil, strp("report"), "name", 50); !errors.Is(err, ErrPageTokenInvalid) {
		t.Fatalf("expired cursor err = %v", err)
	}
	// Valid SEARCH cursor with different query text must reject (editing search resets).
	cur, _ := s.encodeCursor(cursorPayload{UserID: "u1", AccountID: "a1", Operation: operationSearch, Query: strp("report"), OrderBy: "name", PageSize: 50, GooglePageToken: "gt"})
	if _, err := s.decodeCursor(cur, "u1", operationSearch, "a1", nil, strp("repo"), "name", 50); !errors.Is(err, ErrPageTokenInvalid) {
		t.Fatalf("query mismatch err = %v", err)
	}
	// Nil CursorBox also rejects (misconfigured server fails closed).
	s2 := &Service{}
	if _, err := s2.decodeCursor(cur, "u1", operationSearch, "a1", nil, strp("report"), "name", 50); !errors.Is(err, ErrPageTokenInvalid) {
		t.Fatalf("nil box err = %v", err)
	}
	// Fresh cursors differ (random nonce) for identical payloads.
	c1, _ := s.encodeCursor(cursorPayload{UserID: "u1", AccountID: "a1", Operation: operationList, OrderBy: "name", PageSize: 50, GooglePageToken: "gt"})
	c2, _ := s.encodeCursor(cursorPayload{UserID: "u1", AccountID: "a1", Operation: operationList, OrderBy: "name", PageSize: 50, GooglePageToken: "gt"})
	if c1 == c2 {
		t.Fatal("cursors must use fresh nonces")
	}
	if string(cursorAAD("u", "LIST", "a")) != "driveshift:cursor:v1:u:LIST:a" {
		t.Fatalf("cursorAAD = %q", cursorAAD("u", "LIST", "a"))
	}
}
