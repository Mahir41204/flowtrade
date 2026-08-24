package auth

import (
	"flowtrade/internal/config"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type TokenType string

const (
	AccessToken  TokenType = "access"
	RefreshToken TokenType = "refresh"
	// MFAPendingToken marks the intermediate token issued after a correct
	// password when the account has MFA enabled (see
	// handlers.AuthHandler.Login/VerifyMFALogin). It proves "this caller
	// just authenticated with the right password" and nothing more -- it is
	// never accepted anywhere a real access or refresh token is, only by the
	// one endpoint that exchanges it plus a TOTP code for real tokens.
	MFAPendingToken TokenType = "mfa_pending"
)

type Claims struct {
	UserID uuid.UUID `json:"user_id"`
	Role   string    `json:"role"`
	// Scopes carries the caller's granular admin scopes (models.AdminScopes)
	// at issue time -- empty for a non-admin. Baked into the token rather
	// than looked up per-request for the same reason Role is: one row read
	// at login/refresh instead of a query on every admin request. That means
	// a scope grant/revoke takes effect on the caller's next token refresh,
	// not instantly -- acceptable since AccessTokenTTL is 15 minutes, so the
	// frontend's fetch wrapper (lib/api/http.ts) is already refreshing on
	// every 401 it sees within that window, and matches the existing
	// precedent that a role change needs a fresh token (see roleFor's
	// callers).
	Scopes []string `json:"scopes,omitempty"`
	// Type distinguishes an access token from a refresh token. Without
	// this, the two were structurally identical, so a refresh token
	// (deliberately long-lived, 7 days) could be replayed directly as a
	// bearer access token anywhere the API expects one -- e.g. if a
	// refresh token leaked from client storage, the attacker would gain a
	// full week of access rather than the 15 minutes an access token
	// should limit them to.
	Type TokenType `json:"typ"`
	// TokenVersion is the bearer's copy of models.User.TokenVersion at issue
	// time. middleware.JWTAuth compares it against the stored value on every
	// request and rejects a mismatch.
	//
	// Without it these tokens were completely irrevocable. There was no
	// logout that did anything server-side, no denylist, no rotation
	// tracking, and no invalidation on password change -- so a leaked refresh
	// token stayed valid for its full 7 days no matter what the user or an
	// administrator did, and could be replayed indefinitely within that
	// window even after the legitimate user refreshed. Bumping the stored
	// counter now invalidates every token already in circulation for that
	// user, which is what makes "sign out everywhere" mean anything.
	TokenVersion int `json:"tv"`
	// RefreshJTI is a fresh random ID generated for every REFRESH token
	// issued (empty on access tokens -- they're too short-lived for reuse
	// detection to matter). Compared against models.User.CurrentRefreshJTI
	// on every /auth/refresh call: a match means this is the most recently
	// issued refresh token being used normally; a mismatch means an OLDER
	// refresh token is being replayed after a newer one has already
	// rotated it, which can only happen if the token was copied and used
	// by someone other than whoever holds the current, legitimate one --
	// see handlers.Refresh's own doc comment for what happens on a
	// mismatch (the whole account is force-logged-out, not just this one
	// token, since the server can't tell which holder is the attacker).
	//
	// Deliberately a single "current" pointer per user, not a per-device
	// family the way some refresh-rotation schemes track it: this
	// mirrors TokenVersion's own existing "one shared revocation counter
	// per user" model rather than introducing a second, differently-shaped
	// session concept. A token issued before this field existed carries ""
	// here, which compares equal to an unset CurrentRefreshJTI on an
	// unmigrated user row -- see database's AutoMigrate/backfill
	// conventions -- so an in-flight session isn't broken by this
	// deploying; it starts getting real reuse detection from its very
	// next refresh.
	RefreshJTI string `json:"rjti,omitempty"`
	jwt.RegisteredClaims
}

// AccessTokenTTL / RefreshTokenTTL are the issued lifetimes. The access
// token is deliberately short because it is the one replayed on every
// request; the refresh token is long-lived but now revocable (see
// Claims.TokenVersion).
const (
	AccessTokenTTL  = 15 * time.Minute
	RefreshTokenTTL = 7 * 24 * time.Hour
	// MFAPendingTokenTTL is short: this token exists only to bridge "entered
	// the right password" to "also entered a valid TOTP code," a few seconds
	// of user interaction, not a session.
	MFAPendingTokenTTL = 5 * time.Minute
)

// GenerateTokens mints a fresh access/refresh pair and returns the
// refresh token's new RefreshJTI alongside them -- callers that issue a
// real session (handlers.issueSession, handlers.Refresh) must persist this
// as the user's new CurrentRefreshJTI so the NEXT refresh attempt can tell
// "this is the token I just issued" apart from "this is an older one being
// replayed" -- see Claims.RefreshJTI's own doc comment.
func GenerateTokens(userID uuid.UUID, role string, scopes []string, tokenVersion int) (accessToken, refreshToken, refreshJTI string, err error) {
	secret := []byte(config.AppConfig.JWTSecret)
	now := time.Now()
	refreshJTI = uuid.NewString()

	sign := func(typ TokenType, ttl time.Duration, jti string) (string, error) {
		claims := &Claims{
			UserID:       userID,
			Role:         role,
			Scopes:       scopes,
			Type:         typ,
			TokenVersion: tokenVersion,
			RefreshJTI:   jti,
			RegisteredClaims: jwt.RegisteredClaims{
				ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
				IssuedAt:  jwt.NewNumericDate(now),
				NotBefore: jwt.NewNumericDate(now),
				Subject:   userID.String(),
			},
		}
		return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
	}

	accessToken, err = sign(AccessToken, AccessTokenTTL, "")
	if err != nil {
		return "", "", "", err
	}
	refreshToken, err = sign(RefreshToken, RefreshTokenTTL, refreshJTI)
	if err != nil {
		return "", "", "", err
	}
	return accessToken, refreshToken, refreshJTI, nil
}

// GenerateMFAPendingToken issues the short-lived intermediate token used
// between a correct password and a valid TOTP code (see MFAPendingToken).
// Deliberately takes no role/TokenVersion -- it authorizes nothing on its
// own, so there is nothing in it worth putting a revocable session's worth
// of claims into.
func GenerateMFAPendingToken(userID uuid.UUID) (string, error) {
	secret := []byte(config.AppConfig.JWTSecret)
	now := time.Now()
	claims := &Claims{
		UserID: userID,
		Type:   MFAPendingToken,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(MFAPendingTokenTTL)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Subject:   userID.String(),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
}

// ValidateMFAPendingToken accepts only mfa_pending tokens.
func ValidateMFAPendingToken(tokenString string) (*Claims, error) {
	claims, err := parseToken(tokenString)
	if err != nil {
		return nil, err
	}
	if claims.Type != MFAPendingToken {
		return nil, fmt.Errorf("not an MFA-pending token")
	}
	return claims, nil
}

func parseToken(tokenString string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return []byte(config.AppConfig.JWTSecret), nil
	})
	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}

	return nil, fmt.Errorf("invalid token")
}

// ValidateToken accepts only access tokens. Use this for every request that
// requires the caller to be an authenticated user (this is what
// middleware.JWTAuth calls).
func ValidateToken(tokenString string) (*Claims, error) {
	claims, err := parseToken(tokenString)
	if err != nil {
		return nil, err
	}
	// Tokens issued before this fix have no `typ` claim at all (empty
	// string). Treat those as access tokens too so existing sessions
	// aren't force-logged-out by this change, but never accept a token
	// explicitly marked as a refresh token here.
	if claims.Type == RefreshToken {
		return nil, fmt.Errorf("a refresh token cannot be used as an access token")
	}
	return claims, nil
}

// ValidateRefreshToken accepts only refresh tokens. Use this exclusively in
// the /auth/refresh handler.
func ValidateRefreshToken(tokenString string) (*Claims, error) {
	claims, err := parseToken(tokenString)
	if err != nil {
		return nil, err
	}
	if claims.Type != RefreshToken {
		return nil, fmt.Errorf("not a refresh token")
	}
	return claims, nil
}
