package handlers

import (
	"flowtrade/internal/alerts"
	"flowtrade/internal/config"
	"flowtrade/internal/database"

	"go.uber.org/zap"
)

// notifyAdmin sends a plain informational email to every current admin
// (database.AdminEmails), not just one fixed address -- new-signup and
// KYC-submission notices (the two callers of this) never emailed anyone
// before -- both only ever raised an in-app notification/OpsAlert, which
// surfaces on the admin panel's Alerts tab, not an inbox, so nothing
// prompted an admin to go look. Silent no-op if there's no email transport
// configured, or no admin has an email on file (shouldn't happen, but a
// send loop over zero recipients is a no-op regardless): unlike
// sendAuthLink's verification/reset links, there's nothing here a user is
// blocked on, so a missing config just means an admin checks the panel
// directly instead.
func notifyAdmin(subject, heading string, paragraphs []string) {
	if config.AppConfig.SMTPHost == "" && config.AppConfig.BrevoAPIKey == "" {
		return
	}
	recipients, err := database.AdminEmails()
	if err != nil {
		zap.L().Warn("admin notify: failed to load admin emails", zap.String("subject", subject), zap.Error(err))
		return
	}
	htmlBody, textBody := alerts.RenderEmail(heading, paragraphs, "", "")
	for _, to := range recipients {
		if err := alerts.SendEmail(to, "FlowTrade admin: "+subject, htmlBody, textBody); err != nil {
			zap.L().Warn("admin notify: failed to send email", zap.String("subject", subject), zap.String("to", to), zap.Error(err))
		}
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
