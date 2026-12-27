package crypto

import (
	"bytes"
	"testing"
)

// TC-CRYPTO-*: FR2 AES-256-GCM + AAD binding (extends tokenbox_test.go).

func mustBox(t *testing.T, key []byte) *Box {
	t.Helper()
	b, err := NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewBoxKeySizes(t *testing.T) {
	// AES accepts 16/24/32; config enforces 32, but Box itself must reject
	// invalid sizes rather than silently weaken.
	for _, n := range []int{0, 1, 15, 31, 33, 64} {
		if _, err := NewBox(make([]byte, n)); err == nil {
			t.Fatalf("key len %d must error", n)
		}
	}
	for _, n := range []int{16, 24, 32} {
		if _, err := NewBox(make([]byte, n)); err != nil {
			t.Fatalf("key len %d: %v", n, err)
		}
	}
}

func TestEncryptDecryptEdgePlaintexts(t *testing.T) {
	box := mustBox(t, bytes.Repeat([]byte{1}, 32))
	aad := AAD("u", "a")
	for _, pt := range []string{"", "x", "a-very-long-token-value-with-unicode-✓-and-slashes//=="} {
		ct, err := box.Encrypt(pt, aad)
		if err != nil {
			t.Fatal(err)
		}
		if len(pt) >= 8 && bytes.Contains(ct, []byte(pt)) {
			t.Fatal("ciphertext must not contain plaintext")
		}
		got, err := box.Decrypt(ct, aad)
		if err != nil || got != pt {
			t.Fatalf("pt %q roundtrip = %q,%v", pt, got, err)
		}
	}
}

func TestEncryptUsesFreshNonce(t *testing.T) {
	box := mustBox(t, bytes.Repeat([]byte{2}, 32))
	aad := AAD("u", "a")
	c1, _ := box.Encrypt("same", aad)
	c2, _ := box.Encrypt("same", aad)
	if bytes.Equal(c1, c2) {
		t.Fatal("fresh nonce per encryption required (identical ciphertext leaks equality)")
	}
}

func TestDecryptRejectsShortAndTampered(t *testing.T) {
	box := mustBox(t, bytes.Repeat([]byte{3}, 32))
	aad := AAD("u", "a")
	for _, bad := range [][]byte{nil, {}, {1}, make([]byte, 11), make([]byte, 12)} {
		if _, err := box.Decrypt(bad, aad); err == nil {
			t.Fatalf("ciphertext %v must error", bad)
		}
	}
	ct, _ := box.Encrypt("secret", aad)
	// Tamper nonce, tamper tag/body, truncate.
	for i, mut := range []func([]byte) []byte{
		func(b []byte) []byte { b[0] ^= 0xff; return b },
		func(b []byte) []byte { b[len(b)/2] ^= 0xff; return b },
		func(b []byte) []byte { return b[:len(b)-1] },
		func(b []byte) []byte { return append(b, 0) },
	} {
		cp := append([]byte(nil), ct...)
		if _, err := box.Decrypt(mut(cp), aad); err == nil {
			t.Fatalf("tamper case %d must error", i)
		}
	}
}

func TestAADBindingMatrix(t *testing.T) {
	box := mustBox(t, bytes.Repeat([]byte{4}, 32))
	ct, _ := box.Encrypt("tok", AAD("user-1", "acc-1"))
	bad := [][]byte{
		AAD("user-2", "acc-1"), // other user
		AAD("user-1", "acc-2"), // other account
		AAD("user-2", "acc-2"),
		nil,
		{},
		[]byte("driveShift:v1:user-1:acc-1 "), // trailing space
		[]byte("driveshift:v1:user-1:acc-1"),  // case differs
	}
	for i, a := range bad {
		if _, err := box.Decrypt(ct, a); err == nil {
			t.Fatalf("AAD case %d must fail", i)
		}
	}
	// Different key must also fail.
	other := mustBox(t, bytes.Repeat([]byte{5}, 32))
	if _, err := other.Decrypt(ct, AAD("user-1", "acc-1")); err == nil {
		t.Fatal("wrong key must fail")
	}
	if string(AAD("u1", "a1")) != "driveShift:v1:u1:a1" {
		t.Fatalf("AAD format = %q", AAD("u1", "a1"))
	}
	if string(AAD("", "")) != "driveShift:v1::" {
		t.Fatalf("AAD empty = %q", AAD("", ""))
	}
}
