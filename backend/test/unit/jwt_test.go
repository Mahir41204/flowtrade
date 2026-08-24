package unit

import (
	"strings"
	"testing"
	"time"

	"flowtrade/internal/auth"
	"flowtrade/internal/config"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func setTestJWTSecret(t *testing.T) {
	t.Helper()
	prev := config.AppConfig.JWTSecret
	config.AppConfig.JWTSecret = "test-secret-not-for-production-use-only-32chars"
	t.Cleanup(func() { config.AppConfig.JWTSecret = prev })
}

func TestGenerateAndValidateAccessToken(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	access, refresh, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}
	if access == "" || refresh == "" {
		t.Fatal("GenerateTokens returned an empty token string")
	}
	if access == refresh {
		t.Fatal("access and refresh tokens must not be identical")
	}

	claims, err := auth.ValidateToken(access)
	if err != nil {
		t.Fatalf("ValidateToken rejected a freshly-issued access token: %v", err)
	}
	if claims.UserID != userID {
		t.Errorf("UserID = %v, want %v", claims.UserID, userID)
	}
	if claims.Role != "user" {
		t.Errorf("Role = %q, want %q", claims.Role, "user")
	}
	if claims.Type != auth.AccessToken {
		t.Errorf("Type = %q, want %q", claims.Type, auth.AccessToken)
	}
}

// This is the core regression test for the security fix: prior to adding a
// `typ` claim, a refresh token was structurally identical to an access
// token, so a leaked refresh token (7-day lifetime) could be replayed
// directly as a bearer access token anywhere the API expected one.
func TestRefreshTokenCannotBeUsedAsAccessToken(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	_, refresh, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	if _, err := auth.ValidateToken(refresh); err == nil {
		t.Fatal("ValidateToken accepted a refresh token as an access token -- this must be rejected")
	}
}

func TestAccessTokenCannotBeUsedAsRefreshToken(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	access, _, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	if _, err := auth.ValidateRefreshToken(access); err == nil {
		t.Fatal("ValidateRefreshToken accepted an access token -- this must be rejected")
	}
}

func TestValidateRefreshTokenAcceptsARealRefreshToken(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	_, refresh, _, err := auth.GenerateTokens(userID, "admin", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	claims, err := auth.ValidateRefreshToken(refresh)
	if err != nil {
		t.Fatalf("ValidateRefreshToken rejected a genuine refresh token: %v", err)
	}
	if claims.UserID != userID || claims.Role != "admin" {
		t.Errorf("claims = %+v, want UserID=%v Role=admin", claims, userID)
	}
}

// Pre-fix tokens (issued before the `typ` claim existed) have no Type at
// all. They must keep working as access tokens so existing sessions aren't
// force-logged-out by this change, but must NOT be usable as refresh
// tokens (that would be a downgrade, not backward compatibility).
func TestTokenWithNoTypeClaimIsTreatedAsAccessOnly(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	legacyClaims := &auth.Claims{
		UserID: userID,
		Role:   "user",
		// Type deliberately left at its zero value, simulating a token
		// issued before this field existed.
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, legacyClaims)
	signed, err := token.SignedString([]byte(config.AppConfig.JWTSecret))
	if err != nil {
		t.Fatalf("failed to sign a legacy-shaped token: %v", err)
	}

	if _, err := auth.ValidateToken(signed); err != nil {
		t.Errorf("a pre-fix token with no typ claim should still validate as an access token, got: %v", err)
	}
	if _, err := auth.ValidateRefreshToken(signed); err == nil {
		t.Error("a token with no typ claim must NOT be accepted as a refresh token")
	}
}

// TestGenerateTokensProducesDistinctRefreshJTIsEachCall is the W6-01
// foundation check: reuse detection depends entirely on every issued
// refresh token carrying a fresh, unpredictable RefreshJTI -- if two calls
// ever produced the same one, an old and a new token would look identical
// to handlers.Refresh's reuse check and a real replay would go undetected.
func TestGenerateTokensProducesDistinctRefreshJTIsEachCall(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	_, refresh1, jti1, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}
	_, refresh2, jti2, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	if jti1 == "" || jti2 == "" {
		t.Fatal("GenerateTokens returned an empty RefreshJTI")
	}
	if jti1 == jti2 {
		t.Fatal("two separate GenerateTokens calls produced the same RefreshJTI -- reuse detection depends on these being unique per issuance")
	}

	claims1, err := auth.ValidateRefreshToken(refresh1)
	if err != nil {
		t.Fatalf("ValidateRefreshToken rejected a genuine refresh token: %v", err)
	}
	if claims1.RefreshJTI != jti1 {
		t.Errorf("refresh token's embedded RefreshJTI claim = %q, want the returned value %q", claims1.RefreshJTI, jti1)
	}

	claims2, err := auth.ValidateRefreshToken(refresh2)
	if err != nil {
		t.Fatalf("ValidateRefreshToken rejected a genuine refresh token: %v", err)
	}
	if claims2.RefreshJTI != jti2 {
		t.Errorf("refresh token's embedded RefreshJTI claim = %q, want the returned value %q", claims2.RefreshJTI, jti2)
	}
}

// TestGenerateTokensAccessTokenHasNoRefreshJTI: reuse detection is a
// refresh-token-specific concern (access tokens are already short-lived
// enough that replaying one has a hard 15-minute ceiling) -- the access
// token half of the pair should carry no RefreshJTI at all.
func TestGenerateTokensAccessTokenHasNoRefreshJTI(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	access, _, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}
	claims, err := auth.ValidateToken(access)
	if err != nil {
		t.Fatalf("ValidateToken rejected a freshly-issued access token: %v", err)
	}
	if claims.RefreshJTI != "" {
		t.Errorf("access token's RefreshJTI = %q, want empty -- reuse detection only applies to refresh tokens", claims.RefreshJTI)
	}
}

func TestValidateTokenRejectsGarbage(t *testing.T) {
	setTestJWTSecret(t)
	if _, err := auth.ValidateToken("not.a.jwt"); err == nil {
		t.Error("ValidateToken accepted a malformed string")
	}
	if _, err := auth.ValidateToken(""); err == nil {
		t.Error("ValidateToken accepted an empty string")
	}
}

func TestValidateTokenRejectsExpiredToken(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	expired := &auth.Claims{
		UserID: userID,
		Role:   "user",
		Type:   auth.AccessToken,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, expired)
	signed, err := token.SignedString([]byte(config.AppConfig.JWTSecret))
	if err != nil {
		t.Fatalf("failed to sign an expired token: %v", err)
	}

	if _, err := auth.ValidateToken(signed); err == nil {
		t.Error("ValidateToken accepted an expired token")
	}
}

// Regression guard for the signing-method confusion class of JWT attacks:
// ValidateToken must reject a token whose header claims a different
// algorithm family (here, "none") even if the payload looks legitimate.
func TestValidateTokenRejectsAlgNone(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	claims := &auth.Claims{
		UserID: userID,
		Role:   "admin",
		Type:   auth.AccessToken,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodNone, claims)
	signed, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("failed to construct an alg=none token: %v", err)
	}

	if _, err := auth.ValidateToken(signed); err == nil {
		t.Fatal("ValidateToken accepted an alg=none token -- signing method is not being enforced")
	}
}

func TestValidateTokenRejectsTamperedSignature(t *testing.T) {
	setTestJWTSecret(t)
	userID := uuid.New()

	access, _, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	parts := strings.Split(access, ".")
	if len(parts) != 3 {
		t.Fatalf("expected a 3-part JWT, got %d parts", len(parts))
	}
	// Flip the FIRST character of the signature, not the last. A 32-byte
	// HMAC-SHA256 signature base64url-encodes to 43 characters (10 full
	// 4-char/3-byte groups + a final 3-char group covering 2 leftover
	// bytes) -- that final group's LAST character carries 2 unused padding
	// bits alongside 4 real ones, so toggling it between 'A' (000000) and
	// 'B' (000001) only ever flips a padding bit and leaves the decoded
	// signature bytes -- and therefore validity -- completely unchanged
	// whenever the real last character already happened to be one of
	// A/B/C/D (they share the same 4 significant bits, differing only in
	// that padding pair). That made this test flaky: it failed on
	// genuinely correct code roughly 1 run in 16, on whatever random
	// signature GenerateTokens happened to produce. The first character of
	// any base64 group encodes the top 6 bits of a real signature byte with
	// no padding involved, so toggling it always changes the decoded bytes.
	sig := []rune(parts[2])
	first := sig[0]
	if first == 'A' {
		sig[0] = 'B'
	} else {
		sig[0] = 'A'
	}
	tampered := parts[0] + "." + parts[1] + "." + string(sig)

	if _, err := auth.ValidateToken(tampered); err == nil {
		t.Fatal("ValidateToken accepted a token with a tampered signature")
	}
}
