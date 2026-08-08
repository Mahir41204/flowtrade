package handlers

import (
	"flowtrade/internal/alerts"
	"flowtrade/internal/config"

	"go.uber.org/zap"
)

// notifyAdmin sends a plain informational email to the configured owner/admin
// address. New-signup and KYC-submission notices (the two callers of this)
// never emailed anyone before -- both only ever raised an in-app
// notification/OpsAlert, which surfaces on the admin panel's Alerts tab, not
// an inbox, so nothing prompted the admin to go look. Silent no-op if no
// owner email or no email transport is configured: unlike sendAuthLink's
// verification/reset links, there's nothing here a user is blocked on, so a
// missing config just means the admin checks the panel directly instead.
func notifyAdmin(subject, heading string, paragraphs []string) {
	to := config.AppConfig.EarlyAccessOwnerEmail
	if to == "" {
		return
	}
	if config.AppConfig.SMTPHost == "" && config.AppConfig.BrevoAPIKey == "" {
		return
	}
	htmlBody, textBody := alerts.RenderEmail(heading, paragraphs, "", "")
	if err := alerts.SendEmail(to, "FlowTrade admin: "+subject, htmlBody, textBody); err != nil {
		zap.L().Warn("admin notify: failed to send email", zap.String("subject", subject), zap.Error(err))
	}
}

// orNotProvided renders an optional user-supplied field for an admin email
// without leaving a blank, easy-to-misread line.
func orNotProvided(s string) string {
	if s == "" {
		return "(not provided)"
	}
	return s
}
