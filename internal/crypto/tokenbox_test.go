package crypto

import (
	"bytes"
	"testing"
)

func TestRoundTripAndAAD(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	box, err := NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	aad := AAD("user-1", "acc-1")
	ct, err := box.Encrypt("secret-token", aad)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := box.Decrypt(ct, aad)
	if err != nil || pt != "secret-token" {
		t.Fatalf("roundtrip = %q, %v", pt, err)
	}
	// Ciphertext moved to another account row must fail (FR2 AAD binding).
	if _, err := box.Decrypt(ct, AAD("user-1", "acc-2")); err == nil {
		t.Fatal("expected decrypt failure with wrong AAD")
	}
	// Tampered ciphertext must fail GCM authentication.
	ct[len(ct)-1] ^= 0xff
	if _, err := box.Decrypt(ct, aad); err == nil {
		t.Fatal("expected decrypt failure on tampered ciphertext")
	}
}
