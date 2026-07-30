// Package alerts fans a models.Notification out to channels beyond the
// in-app bell: email (SMTP) and an outbound webhook. Both are best-effort
// and silently no-op when unconfigured (no SMTP host set) or disabled (the
// user hasn't opted in) -- see internal/notify.Create, the single call site
// that invokes Dispatch.
package alerts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/smtp"
	"net/textproto"
	"time"

	"go.uber.org/zap"
)

// webhookTimeout is deliberately short: a slow or dead endpoint must never
// back up notification delivery for everyone else.
const webhookTimeout = 5 * time.Second

// Dispatch fans a just-created notification out to any channel the user has
// enabled. Runs synchronously in the caller's goroutine by design -- notify.Create
// invokes it in a `go` statement, so blocking here never blocks the tick
// loop or an HTTP handler; see that call site.
func Dispatch(n models.Notification) {
	var pref models.UserAlertPreference
	if err := database.DB.Where("user_id = ?", n.UserID).First(&pref).Error; err != nil {
		return // no preference row -- nothing opted in, nothing to do
	}

	if pref.EmailEnabled {
		to := pref.EmailAddress
		if to == "" {
			var user models.User
			if err := database.DB.Select("email").First(&user, "id = ?", n.UserID).Error; err == nil {
				to = user.Email
			}
		}
		if to != "" {
			if err := SendEmail(to, n.Title, n.Body); err != nil {
				zap.L().Warn("alerts: failed to send email", zap.String("user_id", n.UserID.String()), zap.Error(err))
			}
		}
	}

	if pref.WebhookEnabled && pref.WebhookURL != "" {
		if err := SendWebhook(pref.WebhookURL, n); err != nil {
			zap.L().Warn("alerts: failed to send webhook", zap.String("user_id", n.UserID.String()), zap.Error(err))
		}
	}
}

// SendEmail is a no-op (nil error) when neither Brevo nor SMTP is
// configured -- callers that want to know delivery was skipped vs. failed
// should check config.AppConfig themselves; Dispatch treats both the same.
func SendEmail(to, subject, body string) error {
	cfg := config.AppConfig
	if cfg.BrevoAPIKey != "" {
		return sendViaBrevoAPI(to, subject, body, nil)
	}
	if cfg.SMTPHost == "" {
		return nil
	}

	addr := fmt.Sprintf("%s:%d", cfg.SMTPHost, cfg.SMTPPort)
	var auth smtp.Auth
	if cfg.SMTPUsername != "" {
		auth = smtp.PlainAuth("", cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPHost)
	}

	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		cfg.SMTPFrom, to, subject, body)

	return smtp.SendMail(addr, auth, cfg.SMTPFrom, []string{to}, []byte(msg))
}

// brevoAttachment mirrors the shape Brevo's transactional email API expects
// for an inline attachment: base64 content plus a filename, nothing else.
type brevoAttachment struct {
	Content string `json:"content"`
	Name    string `json:"name"`
}

type brevoEmailRequest struct {
	Sender      brevoContact      `json:"sender"`
	To          []brevoContact    `json:"to"`
	Subject     string            `json:"subject"`
	TextContent string            `json:"textContent"`
	Attachment  []brevoAttachment `json:"attachment,omitempty"`
}

type brevoContact struct {
	Email string `json:"email"`
}

const brevoAPITimeout = 10 * time.Second

// brevoAPIURL is a var, not a const, purely so tests can point it at an
// httptest.Server instead of the real Brevo endpoint.
var brevoAPIURL = "https://api.brevo.com/v3/smtp/email"

// sendViaBrevoAPI posts to Brevo's HTTPS transactional email API
// (api.brevo.com/v3/smtp/email) instead of dialing an SMTP relay directly --
// see config.Config.BrevoAPIKey's doc comment for why this exists at all.
func sendViaBrevoAPI(to, subject, body string, attachments []brevoAttachment) error {
	cfg := config.AppConfig
	reqBody, err := json.Marshal(brevoEmailRequest{
		Sender:      brevoContact{Email: cfg.SMTPFrom},
		To:          []brevoContact{{Email: to}},
		Subject:     subject,
		TextContent: body,
		Attachment:  attachments,
	})
	if err != nil {
		return fmt.Errorf("alerts: building Brevo request body: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), brevoAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, brevoAPIURL, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("alerts: building Brevo request: %w", err)
	}
	req.Header.Set("api-key", cfg.BrevoAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("alerts: calling Brevo API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("alerts: Brevo API returned %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// SendEmailWithAttachment is SendEmail plus one binary/text attachment --
// used by internal/report for delivering a generated report file. Separate
// function rather than an optional param on SendEmail: every other call
// site (Dispatch) never has an attachment, and a multipart body has real
// per-message construction cost (base64 encoding, boundary handling) not
// worth paying by default. Same "no SMTP/Brevo configured" no-op as SendEmail.
func SendEmailWithAttachment(to, subject, body, filename, contentType string, attachment []byte) error {
	cfg := config.AppConfig
	if cfg.BrevoAPIKey != "" {
		return sendViaBrevoAPI(to, subject, body, []brevoAttachment{{
			Content: base64.StdEncoding.EncodeToString(attachment),
			Name:    filename,
		}})
	}
	if cfg.SMTPHost == "" {
		return nil
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	textHeader := textproto.MIMEHeader{}
	textHeader.Set("Content-Type", "text/plain; charset=UTF-8")
	textPart, err := mw.CreatePart(textHeader)
	if err != nil {
		return fmt.Errorf("alerts: building email text part: %w", err)
	}
	if _, err := textPart.Write([]byte(body)); err != nil {
		return err
	}

	attHeader := textproto.MIMEHeader{}
	attHeader.Set("Content-Type", contentType)
	attHeader.Set("Content-Transfer-Encoding", "base64")
	attHeader.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	attPart, err := mw.CreatePart(attHeader)
	if err != nil {
		return fmt.Errorf("alerts: building email attachment part: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(attachment)
	const lineLen = 76 // standard MIME base64 line wrap
	for i := 0; i < len(encoded); i += lineLen {
		end := i + lineLen
		if end > len(encoded) {
			end = len(encoded)
		}
		if _, err := attPart.Write([]byte(encoded[i:end] + "\r\n")); err != nil {
			return err
		}
	}

	if err := mw.Close(); err != nil {
		return fmt.Errorf("alerts: closing multipart writer: %w", err)
	}

	addr := fmt.Sprintf("%s:%d", cfg.SMTPHost, cfg.SMTPPort)
	var auth smtp.Auth
	if cfg.SMTPUsername != "" {
		auth = smtp.PlainAuth("", cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPHost)
	}

	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n%s",
		cfg.SMTPFrom, to, subject, mw.Boundary(), buf.String())

	return smtp.SendMail(addr, auth, cfg.SMTPFrom, []string{to}, []byte(msg))
}

// webhookPayload is the JSON body posted to a user's webhook URL --
// deliberately a small, stable subset of models.Notification rather than
// the raw struct, so adding a field to Notification later doesn't silently
// change what third parties receive.
type webhookPayload struct {
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// SendWebhook POSTs a JSON payload to the given URL.
//
// The URL is re-validated here, not just at preference-save time: it is
// user-supplied, preferences can be edited between validation and delivery,
// and (more to the point) the DNS record behind an already-saved hostname can
// change at any moment. See ValidateWebhookURL for what is being defended
// against.
func SendWebhook(rawURL string, n models.Notification) error {
	if _, err := ValidateWebhookURL(rawURL); err != nil {
		return fmt.Errorf("alerts: refusing to call webhook: %w", err)
	}

	payload := webhookPayload{Kind: n.Kind, Title: n.Title, Body: n.Body, CreatedAt: n.CreatedAt}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "FlowTrade-Webhook/1.0")

	resp, err := webhookClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("alerts: webhook endpoint returned %d", resp.StatusCode)
	}
	return nil
}
