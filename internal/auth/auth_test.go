package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

// TC-AUTH-UNIT-*: FR1 pure pre-DB guards. DB-backed session/state behaviour
// is covered in internal/integration (requires DRIVESHIFT_TEST_DATABASE_URL).

func TestHashOfKnownVector(t *testing.T) {
	// SHA-256("") and SHA-256("abc") standard vectors: stored value must be
	// exactly the hex hash (never the raw token — FR1 step 6).
	if got := hashOf(""); got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("hashOf(\"\") = %q", got)
	}
	sum := sha256.Sum256([]byte("ds_sess_example"))
	if hashOf("ds_sess_example") != hex.EncodeToString(sum[:]) {
		t.Fatal("hashOf must be sha256-hex")
	}
	if hashOf("ds_sess_example") == "ds_sess_example" {
		t.Fatal("raw token must never be stored")
	}
	if hashOf("a") == hashOf("b") {
		t.Fatal("distinct tokens must hash distinctly")
	}
}

func TestLookupSessionEmptyTokenNoDB(t *testing.T) {
	// Fail-closed before any DB access (nil pool proves no query happens).
	s := &Store{}
	if _, _, err := s.LookupSession(context.Background(), ""); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("empty token err = %v", err)
	}
}

func TestConsumeStateEmptyRawNoDB(t *testing.T) {
	s := &Store{}
	for _, purpose := range []string{"SIGNIN", "CONNECT", ""} {
		if _, err := s.ConsumeState(context.Background(), "", purpose); !errors.Is(err, ErrStateInvalid) {
			t.Fatalf("purpose %q empty raw err = %v", purpose, err)
		}
	}
}

func TestErrorValuesDistinct(t *testing.T) {
	if errors.Is(ErrStateInvalid, ErrSessionInvalid) || errors.Is(ErrSessionInvalid, ErrStateInvalid) {
		t.Fatal("state/session sentinel errors must be distinct")
	}
	if ErrStateInvalid.Error() == "" || ErrSessionInvalid.Error() == "" {
		t.Fatal("sentinel messages must be non-empty")
	}
}
