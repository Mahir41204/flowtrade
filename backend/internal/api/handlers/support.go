package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type SupportHandler struct{}

type SubmitSupportMessageRequest struct {
	Message string `json:"message" binding:"required"`
}

// SubmitSupportMessage is what the Settings page's "Support" form actually
// calls. It previously called nothing at all -- the button just showed a
// toast claiming success and threw the message away, which is worse than no
// form: a user who submits it reasonably believes someone will see it.
//
// Stores the message as a models.OpsAlert (Source: AlertSourceSupportMessage)
// rather than a dedicated table: that's the exact "something needs a human
// to look at it" queue this app already has, already visible on the admin
// Alerts tab, already RBAC-scoped to every admin tier (see
// middleware.RequireScope's anyAdminScope on that route) since triaging a
// customer message is squarely customer-support work.
func (h *SupportHandler) SubmitSupportMessage(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req SubmitSupportMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "message cannot be empty"})
		return
	}
	if len(message) > 4000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "message is too long (max 4000 characters)"})
		return
	}

	var user models.User
	email := ""
	if database.DB.Select("email").First(&user, "id = ?", userID).Error == nil {
		email = user.Email
	}

	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityInfo, Source: models.AlertSourceSupportMessage,
		Title:  "Support message from " + email,
		Body:   message,
		UserID: &userID,
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to submit message"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"success": true})
}
