package unit

import (
	"strings"
	"testing"

	"flowtrade/internal/auth"
)

func TestHashAndCheckPasswordRoundTrip(t *testing.T) {
	hash, err := auth.HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword returned an error: %v", err)
	}
	if hash == "" {
		t.Fatal("HashPassword returned an empty hash")
	}
	if hash == "correct horse battery staple" {
		t.Fatal("HashPassword returned the plaintext password unchanged")
	}
	if !auth.CheckPassword("correct horse battery staple", hash) {
		t.Error("CheckPassword rejected the correct password")
	}
}

func TestCheckPasswordRejectsWrongPassword(t *testing.T) {
	hash, err := auth.HashPassword("the-real-password")
	if err != nil {
		t.Fatalf("HashPassword returned an error: %v", err)
	}
	if auth.CheckPassword("not-the-real-password", hash) {
		t.Error("CheckPassword accepted an incorrect password")
	}
}

func TestCheckPasswordRejectsMalformedHash(t *testing.T) {
	if auth.CheckPassword("anything", "not-a-real-bcrypt-hash") {
		t.Error("CheckPassword returned true for a malformed hash")
	}
}

func TestHashPasswordProducesDifferentHashesForSameInput(t *testing.T) {
	// bcrypt salts each hash independently -- two hashes of the same
	// password must differ, or the salt isn't being applied.
	h1, err := auth.HashPassword("same-password")
	if err != nil {
		t.Fatalf("HashPassword returned an error: %v", err)
	}
	h2, err := auth.HashPassword("same-password")
	if err != nil {
		t.Fatalf("HashPassword returned an error: %v", err)
	}
	if h1 == h2 {
		t.Error("two hashes of the same password were identical -- salting appears broken")
	}
	if !auth.CheckPassword("same-password", h1) || !auth.CheckPassword("same-password", h2) {
		t.Error("both independently-salted hashes should still verify the same password")
	}
}

func TestHashPasswordUsesBcrypt(t *testing.T) {
	hash, err := auth.HashPassword("whatever")
	if err != nil {
		t.Fatalf("HashPassword returned an error: %v", err)
	}
	// bcrypt hashes are always prefixed with their cost identifier, e.g. "$2a$12$".
	if !strings.HasPrefix(hash, "$2a$") && !strings.HasPrefix(hash, "$2b$") {
		t.Errorf("hash %q does not look like a bcrypt hash", hash)
	}
}
