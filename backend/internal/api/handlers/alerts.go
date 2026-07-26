package handlers

import (
	"net/http"
	"net/url"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AlertPreferencesHandler struct{}

// GetAlertPreferences returns the caller's preferences, creating a default
// (everything off) row on first access -- see models.UserAlertPreference's
// doc comment for why this is lazy rather than seeded at signup.
func (h *AlertPreferencesHandler) GetAlertPreferences(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var pref models.UserAlertPreference
	if err := database.DB.Where("user_id = ?", userID).First(&pref).Error; err != nil {
		pref = models.UserAlertPreference{ID: uuid.New(), UserID: userID.(uuid.UUID)}
		if err := database.DB.Create(&pref).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load alert preferences"})
			return
		}
	}
	c.JSON(http.StatusOK, pref)
}

type UpdateAlertPreferencesRequest struct {
	EmailEnabled   bool   `json:"email_enabled"`
	EmailAddress   string `json:"email_address"`
	WebhookEnabled bool   `json:"webhook_enabled"`
	WebhookURL     string `json:"webhook_url"`
}

func (h *AlertPreferencesHandler) UpdateAlertPreferences(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req UpdateAlertPreferencesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.WebhookEnabled {
		u, err := url.Parse(req.WebhookURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "webhook_url must be a valid http:// or https:// URL"})
			return
		}
	}

	var pref models.UserAlertPreference
	if err := database.DB.Where("user_id = ?", userID).First(&pref).Error; err != nil {
		pref = models.UserAlertPreference{ID: uuid.New(), UserID: userID.(uuid.UUID)}
	}

	pref.EmailEnabled = req.EmailEnabled
	pref.EmailAddress = req.EmailAddress
	pref.WebhookEnabled = req.WebhookEnabled
	pref.WebhookURL = req.WebhookURL

	if err := database.DB.Save(&pref).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save alert preferences"})
		return
	}
	c.JSON(http.StatusOK, pref)
}
