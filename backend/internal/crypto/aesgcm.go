// Package crypto encrypts credentials at rest -- specifically, per-user
// broker login secrets (see internal/broker/motilaloswal and
// models.BrokerCredential). This is symmetric encryption keyed by
// CREDENTIAL_ENCRYPTION_KEY, not hashing: unlike a user's own password
// (Argon2id, one-way, see internal/auth/password.go), a broker's password
// must be recoverable so this app can log in on the user's behalf, so it
// has to be reversibly encrypted rather than hashed.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

// ErrKeyNotConfigured is returned when CREDENTIAL_ENCRYPTION_KEY is unset.
// Callers should surface this as "broker credential storage isn't
// configured yet" rather than a generic 500 -- it's a deployment gap, not a
// bug, and every caller (Connect, session refresh) needs to handle it.
var ErrKeyNotConfigured = errors.New("crypto: CREDENTIAL_ENCRYPTION_KEY not configured")

const keySize = 32 // AES-256

func decodeKey(keyB64 string) ([]byte, error) {
	if keyB64 == "" {
		return nil, ErrKeyNotConfigured
	}
	key, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil {
		return nil, fmt.Errorf("crypto: CREDENTIAL_ENCRYPTION_KEY is not valid base64: %w", err)
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("crypto: CREDENTIAL_ENCRYPTION_KEY must decode to %d bytes, got %d "+
			"(generate one with: openssl rand -base64 32)", keySize, len(key))
	}
	return key, nil
}

// Encrypt returns base64(nonce || ciphertext || tag), safe to store directly
// in a text column.
func Encrypt(keyB64, plaintext string) (string, error) {
	key, err := decodeKey(keyB64)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("crypto: building cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("crypto: building GCM mode: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("crypto: generating nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt reverses Encrypt. Returns an error (not a panic) on tampered or
// truncated ciphertext, wrong key, etc.
func Decrypt(keyB64, ciphertextB64 string) (string, error) {
	key, err := decodeKey(keyB64)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("crypto: building cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("crypto: building GCM mode: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return "", fmt.Errorf("crypto: ciphertext is not valid base64: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize {
		return "", errors.New("crypto: ciphertext too short")
	}
	nonce, sealed := raw[:nonceSize], raw[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", fmt.Errorf("crypto: decryption failed (wrong key or tampered data): %w", err)
	}
	return string(plaintext), nil
}
