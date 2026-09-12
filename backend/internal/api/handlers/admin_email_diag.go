package handlers

import (
	"flowtrade/internal/alerts"
	"flowtrade/internal/audit"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

type SendTestEmailRequest struct {
	// To is optional -- defaults to the calling admin's own account email.
	To string `json:"to"`
}

// SendTestEmail sends one real email through the exact transport that
// verification, password-reset, and report emails use (alerts.SendEmail),
// and reports the concrete outcome -- including the raw provider error on
// failure.
//
// This is the tool for "password-reset emails aren't arriving". Those paths
// (handlers.sendAuthLink) are fire-and-forget and always answer the caller
// with a generic "check your email" so they can't be used to enumerate
// accounts -- which also means a broken provider (invalid key, unverified
// SMTP_FROM sender, exhausted quota) is invisible from the outside. Hitting
// this endpoint makes it visible: a `sent:true` here means the problem is
// downstream deliverability (spam filtering, a From==To self-send that Gmail
// hides, a provider suppression list), not this app.
func (h *AdminHandler) SendTestEmail(c *gin.Context) {
	var req SendTestEmailRequest
	if !bindJSON(c, &req) {
		return
	}

	cfg := config.AppConfig
	transport := "none"
	switch {
	case cfg.BrevoAPIKey != "":
		transport = "brevo"
	case cfg.SMTPHost != "":
		transport = "smtp"
	}

	to := strings.TrimSpace(req.To)
	if to == "" {
		if v, ok := c.Get("user_id"); ok {
			if userID, ok := v.(uuid.UUID); ok {
				var user models.User
				if err := database.DB.Select("email").First(&user, "id = ?", userID).Error; err == nil {
					to = user.Email
				}
			}
		}
	}

	resp := gin.H{
		"transport":      transport,
		"sender":         cfg.SMTPFrom,
		"public_app_url": cfg.PublicAppURL,
		"recipient":      to,
	}

	switch {
	case transport == "none":
		resp["sent"] = false
		resp["error"] = "no email transport configured -- set BREVO_API_KEY (preferred) or SMTP_HOST"
		c.JSON(http.StatusServiceUnavailable, resp)
		return
	case to == "":
		resp["sent"] = false
		resp["error"] = `no recipient -- pass {"to":"you@example.com"} (your account has no email on file)`
		c.JSON(http.StatusBadRequest, resp)
		return
	case cfg.SMTPFrom == "":
		resp["sent"] = false
		resp["error"] = "SMTP_FROM is empty -- Brevo and most SMTP relays reject a send with no sender address"
		c.JSON(http.StatusServiceUnavailable, resp)
		return
	}

	stamp := time.Now().Format("15:04:05 MST on 2 Jan 2006")
	htmlBody, textBody := alerts.RenderEmail(
		"Email delivery test",
		[]string{
			"This is a FlowTrade email-delivery test, sent from the admin panel at " + stamp + ".",
			"If this arrived, the " + transport + " transport is working end to end. A missing " +
				"verification or password-reset email is then a downstream deliverability problem " +
				"(spam filtering, a From==To self-send the recipient's provider hides, or a provider " +
				"suppression list) rather than a FlowTrade bug.",
		}, "", "")

	err := alerts.SendEmail(to, "FlowTrade: email delivery test", htmlBody, textBody)

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminEmailTest, TargetType: "email", TargetID: to,
		Summary: "admin sent a delivery-test email via " + transport,
	})

	if err != nil {
		resp["sent"] = false
		resp["error"] = err.Error()
		zap.L().Warn("admin: email delivery test failed",
			zap.String("transport", transport), zap.String("to", to), zap.Error(err))
		c.JSON(http.StatusBadGateway, resp)
		return
	}

	resp["sent"] = true
	c.JSON(http.StatusOK, resp)
}
