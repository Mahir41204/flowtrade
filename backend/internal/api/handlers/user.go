package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
)

type UserHandler struct{}

// profileResponse adds fields that live on models.User (a different table,
// same ID) to the models.Profile response -- Go's JSON encoding flattens an
// embedded struct's fields to the top level, so this doesn't change the
// shape of anything decorateProfile already returns, it just adds to it.
type profileResponse struct {
	models.Profile
	MFAEnabled bool `json:"mfa_enabled"`
}

func (h *UserHandler) GetProfile(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}

	var mfaEnabled bool
	database.DB.Model(&models.User{}).Select("mfa_enabled").Where("id = ?", userID).Scan(&mfaEnabled)

	c.JSON(http.StatusOK, profileResponse{Profile: decorateProfile(profile), MFAEnabled: mfaEnabled})
}

func (h *UserHandler) UpdateProfile(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var updates struct {
		FullName    string `json:"full_name"`
		RiskProfile string `json:"risk_profile"`
	}

	if err := c.ShouldBindJSON(&updates); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}

	if updates.FullName != "" {
		profile.FullName = updates.FullName
	}
	if updates.RiskProfile != "" {
		profile.RiskProfile = updates.RiskProfile
	}

	if err := database.DB.Save(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update profile"})
		return
	}

	c.JSON(http.StatusOK, decorateProfile(profile))
}

func (h *UserHandler) GetRole(c *gin.Context) {
	role, _ := c.Get("role")
	c.JSON(http.StatusOK, gin.H{"role": role})
}
