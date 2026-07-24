package auth

import (
	"fmt"
	"ruleforge/internal/config"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type TokenType string

const (
	AccessToken  TokenType = "access"
	RefreshToken TokenType = "refresh"
)

type Claims struct {
	UserID uuid.UUID `json:"user_id"`
	Role   string    `json:"role"`
	// Type distinguishes an access token from a refresh token. Without
	// this, the two were structurally identical, so a refresh token
	// (deliberately long-lived, 7 days) could be replayed directly as a
	// bearer access token anywhere the API expects one -- e.g. if a
	// refresh token leaked from client storage, the attacker would gain a
	// full week of access rather than the 15 minutes an access token
	// should limit them to.
	Type TokenType `json:"typ"`
	jwt.RegisteredClaims
}

func GenerateTokens(userID uuid.UUID, role string) (string, string, error) {
	secret := []byte(config.AppConfig.JWTSecret)

	// Access Token (15 minutes)
	accessClaims := &Claims{
		UserID: userID,
		Role:   role,
		Type:   AccessToken,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	accessToken := jwt.NewWithClaims(jwt.SigningMethodHS256, accessClaims)
	accessString, err := accessToken.SignedString(secret)
	if err != nil {
		return "", "", err
	}

	// Refresh Token (7 days)
	refreshClaims := &Claims{
		UserID: userID,
		Role:   role,
		Type:   RefreshToken,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(7 * 24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	refreshToken := jwt.NewWithClaims(jwt.SigningMethodHS256, refreshClaims)
	refreshString, err := refreshToken.SignedString(secret)
	if err != nil {
		return "", "", err
	}

	return accessString, refreshString, nil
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
