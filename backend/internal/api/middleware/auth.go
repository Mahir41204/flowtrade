package middleware

import (
	"flowtrade/internal/auth"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func JWTAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "authorization header is required"})
			return
		}

		parts := strings.Split(authHeader, " ")
		if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authorization header format"})
			return
		}

		tokenString := parts[1]
		claims, err := auth.ValidateToken(tokenString)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			return
		}

		// Revocation check. A signed, unexpired token is not sufficient on its
		// own: the user may have signed out everywhere since it was issued,
		// which bumps models.User.TokenVersion and must invalidate tokens
		// already in circulation. See auth.Claims.TokenVersion, and
		// currentTokenVersion for why this isn't a query per request.
		version, ok := currentTokenVersion(claims.UserID)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			return
		}
		if claims.TokenVersion != version {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "this session has been signed out -- please log in again"})
			return
		}

		c.Set("user_id", claims.UserID)
		c.Set("role", claims.Role)
		c.Set("scopes", claims.Scopes)
		c.Next()
	}
}

func RequireRole(role string) gin.HandlerFunc {
	return func(c *gin.Context) {
		userRole, exists := c.Get("role")
		if !exists || userRole != role {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "insufficient permissions"})
			return
		}
		c.Next()
	}
}

// RequireScope narrows an admin endpoint to callers holding at least one of
// the given granular scopes (models.AdminScopes), on top of the coarse
// RequireRole("admin") check every route in adminGroup already carries.
// Mount both -- this alone doesn't verify role="admin" at all, it only reads
// whatever scopes the token happens to carry.
//
// A caller with zero scopes (an admin token minted before this system
// existed, or an admin account deliberately left with no granular grants)
// fails every check here -- see database.backfillAdminScopes for why that
// shouldn't happen to any pre-existing admin in practice.
func RequireScope(scopes ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		val, exists := c.Get("scopes")
		callerScopes, _ := val.([]string)
		if !exists || !hasAnyScope(callerScopes, scopes) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "insufficient admin scope for this action"})
			return
		}
		c.Next()
	}
}

func hasAnyScope(have []string, need []string) bool {
	for _, h := range have {
		for _, n := range need {
			if h == n {
				return true
			}
		}
	}
	return false
}

// RequireMFAEnrolled blocks a request unless the caller has MFA enabled.
// Mounted only on the /api/admin group (see routes.go): an admin account
// can halt every automation on the platform, approve KYC, and change what's
// allowed to trade real money, so it's the one role this app requires MFA
// for outright rather than leaving opt-in (see models.User.MFAEnabled's doc
// comment). A regular user never hits this check.
func RequireMFAEnrolled() gin.HandlerFunc {
	return func(c *gin.Context) {
		userIDVal, ok := c.Get("user_id")
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "not authenticated"})
			return
		}
		userID, ok := userIDVal.(uuid.UUID)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "not authenticated"})
			return
		}

		var enabled bool
		if err := database.DB.Model(&models.User{}).Select("mfa_enabled").
			Where("id = ?", userID).Scan(&enabled).Error; err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "failed to check MFA status"})
			return
		}
		if !enabled {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "MFA is required for admin accounts -- enroll from Settings before using admin features",
				"code":  "mfa_required",
			})
			return
		}
		c.Next()
	}
}
