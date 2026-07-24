package handlers

import (
	"net/http"
	"ruleforge/internal/auth"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

type AuthHandler struct{}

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

	user := models.User{
		ID:           uuid.New(),
		Email:        req.Email,
		PasswordHash: hash,
	}

	tx := database.DB.Begin()
	if err := tx.Create(&user).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusConflict, gin.H{"error": "user already exists"})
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

	access, refresh, err := auth.GenerateTokens(user.ID, role.Role)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"access_token":  access,
		"refresh_token": refresh,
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
	if err := database.DB.Where("email = ?", req.Email).First(&user).Error; err != nil {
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

	access, refresh, err := auth.GenerateTokens(user.ID, role.Role)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"access_token":  access,
		"refresh_token": refresh,
		"user": gin.H{
			"id":    user.ID,
			"email": user.Email,
			"role":  role.Role,
		},
	})
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
}

// Refresh exchanges a valid, unexpired refresh token for a new access/refresh
// pair. It re-reads the user's role from the database rather than trusting
// the role embedded in the refresh token, so a role change (e.g. an admin
// demoting a user) takes effect on the next refresh instead of only once the
// old refresh token's full 7-day lifetime has elapsed.
func (h *AuthHandler) Refresh(c *gin.Context) {
	var req RefreshRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	claims, err := auth.ValidateRefreshToken(req.RefreshToken)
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

	access, refresh, err := auth.GenerateTokens(user.ID, role.Role)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"access_token":  access,
		"refresh_token": refresh,
	})
}
