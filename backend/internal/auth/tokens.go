package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// GenerateOpaqueToken returns a high-entropy random token (raw, mailed to the
// user) and its SHA-256 hash (stored in the database). Used for both email
// verification and password reset links -- see handlers.AuthHandler's
// VerifyEmail/ResendVerification/ForgotPassword/ResetPassword.
//
// SHA-256 rather than bcrypt: bcrypt is for low-entropy secrets a human might
// choose (passwords), where the whole point is making brute force
// expensive. This token is 256 bits of crypto/rand -- already infeasible to
// guess -- so a fast hash is the right tool, and it lets a lookup query
// match on the hash directly instead of needing to fetch-then-compare every
// outstanding token.
func GenerateOpaqueToken() (raw, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, HashOpaqueToken(raw), nil
}

// HashOpaqueToken hashes a raw token the same way GenerateOpaqueToken does,
// for looking up a token a caller presents back (e.g. from an emailed link).
func HashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
