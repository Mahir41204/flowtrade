package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
)

type UserHandler struct{}

func (h *UserHandler) GetProfile(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}

	c.JSON(http.StatusOK, decorateProfile(profile))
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
