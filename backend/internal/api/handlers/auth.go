package handlers

import (
	"errors"
	"net/http"
	"ruleforge/internal/api/middleware"
	"ruleforge/internal/audit"
	"ruleforge/internal/auth"
	"ruleforge/internal/config"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type AuthHandler struct{}

// refreshCookieName/refreshCookiePath scope the refresh token cookie tightly:
// only the two endpoints that ever need to read it receive it on every
// request, rather than it riding along on every single API call the way a
// site-wide cookie would.
const (
	refreshCookieName = "rf_refresh"
	refreshCookiePath = "/api/auth"
)

// setRefreshCookie is the other half of moving the refresh token out of
// localStorage (see frontend/src/lib/api/http.ts). It never touches
// JavaScript: httpOnly means an XSS payload can read neither this cookie nor
// -- since the access token now lives only in an in-memory JS variable, never
// persisted -- anything long-lived at all. Secure is gated on Environment
// rather than always-on so local http development still works.
//
// SameSite=None (only reachable in production, where Secure is also true --
// browsers reject None without Secure) rather than Lax/Strict: the frontend
// and this API are not guaranteed to share a registrable domain, and a
// same-site-only cookie would silently stop being sent the moment they don't.
// This is safe without a separate CSRF token because the cookie only
// authenticates POST /api/auth/refresh and /api/auth/logout -- a
// cross-site request forged against either can mint or revoke tokens for the
// legitimate user, but CORS (a strict origin allow-list, see middleware.CORS)
// stops the forging site from ever reading the response, so nothing of value
// crosses the trust boundary.
func setRefreshCookie(c *gin.Context, token string) {
	isProd := strings.EqualFold(config.AppConfig.Environment, "production")
	sameSite := http.SameSiteLaxMode
	if isProd {
		sameSite = http.SameSiteNoneMode
	}
	c.SetSameSite(sameSite)
	c.SetCookie(refreshCookieName, token, int(auth.RefreshTokenTTL.Seconds()), refreshCookiePath, "", isProd, true)
}

func clearRefreshCookie(c *gin.Context) {
	isProd := strings.EqualFold(config.AppConfig.Environment, "production")
	sameSite := http.SameSiteLaxMode
	if isProd {
		sameSite = http.SameSiteNoneMode
	}
	c.SetSameSite(sameSite)
	c.SetCookie(refreshCookieName, "", -1, refreshCookiePath, "", isProd, true)
}

type RegisterRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required,min=8"`
	FullName string `json:"full_name"`
}

func (h *AuthHandler) Register(c *gin.Context) {
	var req RegisterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		zap.L().Error("Failed to hash password", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	// Normalized before both the insert and every later lookup, so casing
	// can't produce duplicate accounts on one address -- see auth.NormalizeEmail.
	email := auth.NormalizeEmail(req.Email)

	user := models.User{
		ID:           uuid.New(),
		Email:        email,
		PasswordHash: hash,
	}

	tx := database.DB.Begin()
	if err := tx.Create(&user).Error; err != nil {
		tx.Rollback()
		// Only a unique-constraint violation means "already registered". Any
		// other failure is ours, and reporting it as a conflict told the user
		// (wrongly) that the address was taken.
		if isUniqueViolation(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "an account with this email already exists"})
			return
		}
		zap.L().Error("Failed to create user", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create the account"})
		return
	}

	profile := models.Profile{
		ID:          user.ID,
		Email:       user.Email,
		FullName:    req.FullName,
		KYCStatus:   "pending",
		RiskProfile: "moderate",
	}
	if err := tx.Create(&profile).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create profile"})
		return
	}

	role := models.UserRole{
		ID:     uuid.New(),
		UserID: user.ID,
		Role:   "user", // default role
	}
	if err := tx.Create(&role).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to assign role"})
		return
	}

	// Seed starting portfolios so a brand-new user can place a manual
	// trade or see a meaningful dashboard total immediately, without first
	// having to deploy an automation (which would otherwise be the only
	// thing that lazily creates a portfolio -- see
	// internal/engine/engine.go's loadOrCreatePortfolio).
	starterPortfolios := []models.Portfolio{
		{ID: uuid.New(), UserID: user.ID, Mode: "paper", Cash: 1000000, EquityValue: 0},
		{ID: uuid.New(), UserID: user.ID, Mode: "live_sim", Cash: 500000, EquityValue: 0},
	}
	if err := tx.Create(&starterPortfolios).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create starting portfolios"})
		return
	}

	tx.Commit()

	access, refresh, err := auth.GenerateTokens(user.ID, role.Role, user.TokenVersion)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	setRefreshCookie(c, refresh)
	c.JSON(http.StatusCreated, gin.H{
		"access_token": access,
		"user": gin.H{
			"id":    user.ID,
			"email": user.Email,
			"role":  role.Role,
		},
	})
}

type LoginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var user models.User
	if err := database.DB.Where("email = ?", auth.NormalizeEmail(req.Email)).First(&user).Error; err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}

	if !auth.CheckPassword(req.Password, user.PasswordHash) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}

	var role models.UserRole
	if err := database.DB.Where("user_id = ?", user.ID).First(&role).Error; err != nil {
		role.Role = "user"
	}

	access, refresh, err := auth.GenerateTokens(user.ID, role.Role, user.TokenVersion)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	setRefreshCookie(c, refresh)
	c.JSON(http.StatusOK, gin.H{
		"access_token": access,
		"user": gin.H{
			"id":    user.ID,
			"email": user.Email,
			"role":  role.Role,
		},
	})
}

// Refresh exchanges a valid, unexpired refresh token -- read from the
// httpOnly rf_refresh cookie, never from the request body (see
// setRefreshCookie) -- for a new access/refresh pair. It re-reads the user's
// role from the database rather than trusting the role embedded in the
// refresh token, so a role change (e.g. an admin demoting a user) takes
// effect on the next refresh instead of only once the old refresh token's
// full 7-day lifetime has elapsed.
func (h *AuthHandler) Refresh(c *gin.Context) {
	refreshToken, err := c.Cookie(refreshCookieName)
	if err != nil || refreshToken == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "no refresh session -- please log in again"})
		return
	}

	claims, err := auth.ValidateRefreshToken(refreshToken)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired refresh token"})
		return
	}

	var user models.User
	if err := database.DB.First(&user, "id = ?", claims.UserID).Error; err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired refresh token"})
		return
	}

	var role models.UserRole
	if err := database.DB.Where("user_id = ?", user.ID).First(&role).Error; err != nil {
		role.Role = "user"
	}

	// The refresh token's own version must still match the stored counter --
	// a token issued before a "sign out everywhere" is dead, and refreshing
	// with it must not mint a live pair.
	if claims.TokenVersion != user.TokenVersion {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "this session has been signed out -- please log in again"})
		return
	}

	access, refresh, err := auth.GenerateTokens(user.ID, role.Role, user.TokenVersion)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	// Rotated, not reused -- a fresh refresh token on every exchange, same as
	// the old body-based flow did.
	setRefreshCookie(c, refresh)
	c.JSON(http.StatusOK, gin.H{
		"access_token": access,
	})
}

// isUniqueViolation reports whether err is Postgres' unique-constraint error
// (SQLSTATE 23505), as opposed to any other write failure.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "23505") ||
		strings.Contains(msg, "duplicate key value") ||
		strings.Contains(msg, "UNIQUE constraint")
}

// Logout revokes every token already issued to the caller by bumping their
// token version (see auth.Claims.TokenVersion). Both the access token in the
// request and any refresh token held anywhere stop working immediately.
//
// There was previously no server-side logout at all -- the frontend simply
// deleted its copy from localStorage, which does nothing to a token an
// attacker has already copied.
func (h *AuthHandler) Logout(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID, ok := userIDVal.(uuid.UUID)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "not authenticated"})
		return
	}

	if err := database.DB.Model(&models.User{}).Where("id = ?", userID).
		Update("token_version", gorm.Expr("token_version + 1")).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign out"})
		return
	}

	// Drop the cached version so the revocation bites now on this instance
	// rather than after the cache TTL.
	middleware.InvalidateTokenVersionCache(userID)
	clearRefreshCookie(c)

	audit.Record(c, audit.Entry{
		Action: audit.ActionAuthLogoutAll, TargetType: "user", TargetID: userID.String(),
		Summary: "all sessions revoked",
	})

	c.JSON(http.StatusOK, gin.H{"success": true})
}
