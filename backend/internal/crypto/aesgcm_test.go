package crypto

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// testKey is a valid 32-byte AES-256 key, base64 encoded -- the same shape
// CREDENTIAL_ENCRYPTION_KEY takes in production (openssl rand -base64 32).
const testKey = "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE="

func TestEncryptDecryptRoundtrip(t *testing.T) {
	plaintext := "a broker password nobody should ever see in plaintext"

	ciphertext, err := Encrypt(testKey, plaintext)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if ciphertext == plaintext {
		t.Fatal("ciphertext must not equal plaintext")
	}

	decrypted, err := Decrypt(testKey, ciphertext)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if decrypted != plaintext {
		t.Errorf("decrypted = %q, want %q", decrypted, plaintext)
	}
}

func TestEncryptIsNonDeterministic(t *testing.T) {
	// A random nonce per call is what makes this safe to use for many
	// small secrets under one key -- if two encryptions of the same
	// plaintext ever matched, the nonce generation would be broken.
	plaintext := "same secret both times"

	a, err := Encrypt(testKey, plaintext)
	if err != nil {
		t.Fatalf("Encrypt (a) failed: %v", err)
	}
	b, err := Encrypt(testKey, plaintext)
	if err != nil {
		t.Fatalf("Encrypt (b) failed: %v", err)
	}
	if a == b {
		t.Error("encrypting the same plaintext twice produced identical ciphertext -- nonce reuse")
	}
}

func TestDecryptFailsOnTamperedCiphertext(t *testing.T) {
	ciphertext, err := Encrypt(testKey, "don't tamper with me")
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}

	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		t.Fatalf("failed to decode test ciphertext: %v", err)
	}
	// Flip a bit well past the nonce, inside the sealed payload.
	raw[len(raw)-1] ^= 0xFF
	tampered := base64.StdEncoding.EncodeToString(raw)

	if _, err := Decrypt(testKey, tampered); err == nil {
		t.Error("Decrypt succeeded on tampered ciphertext -- GCM authentication should have rejected it")
	}
}

func TestDecryptFailsOnWrongKey(t *testing.T) {
	otherKey := "OTA4NzY1NDMyMTA5ODc2NTQzMjEwOTg3NjU0MzIxMDk4NzY1NDM="
	ciphertext, err := Encrypt(testKey, "encrypted under key A")
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if _, err := Decrypt(otherKey, ciphertext); err == nil {
		t.Error("Decrypt succeeded with the wrong key")
	}
}

func TestEncryptRequiresKey(t *testing.T) {
	if _, err := Encrypt("", "anything"); !errors.Is(err, ErrKeyNotConfigured) {
		t.Errorf("Encrypt with empty key: err = %v, want ErrKeyNotConfigured", err)
	}
}

func TestDecryptRequiresKey(t *testing.T) {
	if _, err := Decrypt("", "anything"); !errors.Is(err, ErrKeyNotConfigured) {
		t.Errorf("Decrypt with empty key: err = %v, want ErrKeyNotConfigured", err)
	}
}

func TestEncryptRejectsWrongLengthKey(t *testing.T) {
	shortKey := base64.StdEncoding.EncodeToString([]byte("too-short"))
	if _, err := Encrypt(shortKey, "x"); err == nil {
		t.Error("Encrypt succeeded with a key that isn't 32 bytes")
	}
}

func TestEncryptRejectsNonBase64Key(t *testing.T) {
	if _, err := Encrypt("not valid base64 !!!", "x"); err == nil {
		t.Error("Encrypt succeeded with a non-base64 key")
	}
}

func TestDecryptRejectsNonBase64Ciphertext(t *testing.T) {
	if _, err := Decrypt(testKey, "not valid base64 !!!"); err == nil {
		t.Error("Decrypt succeeded on non-base64 ciphertext")
	}
}

func TestDecryptRejectsTruncatedCiphertext(t *testing.T) {
	tooShort := base64.StdEncoding.EncodeToString([]byte("short"))
	err := func() error {
		_, err := Decrypt(testKey, tooShort)
		return err
	}()
	if err == nil {
		t.Fatal("Decrypt succeeded on a ciphertext shorter than the nonce")
	}
	if !strings.Contains(err.Error(), "too short") {
		t.Errorf("error = %q, want it to mention the ciphertext is too short", err.Error())
	}
}

func TestEncryptEmptyPlaintextRoundtrips(t *testing.T) {
	// An empty string is a legitimate value to encrypt (e.g. clearing a
	// stored secret) -- must not be treated as "no plaintext" and error.
	ciphertext, err := Encrypt(testKey, "")
	if err != nil {
		t.Fatalf("Encrypt(\"\") failed: %v", err)
	}
	decrypted, err := Decrypt(testKey, ciphertext)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if decrypted != "" {
		t.Errorf("decrypted = %q, want empty string", decrypted)
	}
}
