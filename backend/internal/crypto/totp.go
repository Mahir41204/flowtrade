package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"fmt"
	"strings"
	"time"
)

// totpStep/totpDigits/totpSecretBytes are RFC 6238's own defaults (30-second
// step, 6 digits) and a reasonable secret length (160 bits, matching Google
// Authenticator / most authenticator apps' expectation) -- not tunable
// per-caller, since both callers (the Motilal Oswal broker adapter's own
// 2FA, and platform-login MFA) need to interoperate with an existing
// authenticator app.
const (
	totpStep        = 30 * time.Second
	totpDigits      = 1_000_000 // 6 digits
	totpSecretBytes = 20
)

// GenerateTOTPSecret returns a fresh random base32 secret suitable for
// showing as a QR code / manual-entry key during MFA enrollment (see
// handlers.AuthHandler.EnrollMFA).
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, totpSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("crypto: generating TOTP secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

// TOTPCode computes the RFC 6238 (TOTP over RFC 4226 HOTP) code for
// secretBase32 at time t -- SHA-1, 30-second step, 6 digits, the standard
// authenticator-app algorithm. Takes t explicitly rather than reading
// time.Now() itself so ValidateTOTPCode can check adjacent windows without
// three real clock reads, and so this is deterministically testable.
func TOTPCode(secretBase32 string, t time.Time) (string, error) {
	secretBase32 = strings.ToUpper(strings.TrimSpace(secretBase32))
	secretBase32 = strings.TrimRight(secretBase32, "=")
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secretBase32)
	if err != nil {
		return "", fmt.Errorf("crypto: invalid TOTP secret: %w", err)
	}

	counter := uint64(t.Unix() / int64(totpStep.Seconds()))
	buf := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		buf[i] = byte(counter & 0xff)
		counter >>= 8
	}

	mac := hmac.New(sha1.New, secret)
	mac.Write(buf)
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset])&0x7f)<<24 |
		uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 |
		uint32(sum[offset+3])
	code %= totpDigits
	return fmt.Sprintf("%06d", code), nil
}

// ValidateTOTPCode checks code against the current 30-second window plus one
// step on either side, so a code typed just before/after a boundary (or a
// phone clock a few seconds off) still verifies. A wider window would trade
// too much replay tolerance for that convenience -- three steps (90s total)
// is the conventional balance.
func ValidateTOTPCode(secretBase32, code string) bool {
	now := time.Now()
	for _, skew := range []time.Duration{0, -totpStep, totpStep} {
		want, err := TOTPCode(secretBase32, now.Add(skew))
		if err != nil {
			return false
		}
		if hmac.Equal([]byte(want), []byte(code)) {
			return true
		}
	}
	return false
}
