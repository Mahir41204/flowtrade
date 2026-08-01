package alerts

import (
	"fmt"
	"html"
	"strings"
)

// RenderEmail wraps a short message in FlowTrade's one shared transactional
// email layout, replacing what every email in this app sent before
// 2026-08-01: raw plain text, `notification.Title` as the subject and
// `notification.Body` as the entire message, no branding, no layout at all
// (see internal/notify.Create -> Dispatch -> SendEmail, and
// handlers.AuthHandler.sendAuthLink, which is what actually called SendEmail
// with those bare strings). Every real email this app sends -- verification,
// password reset, KYC decisions, reports -- now goes through this, so a
// user's inbox has one consistent visual identity instead of a different
// bare paragraph per trigger.
//
// Palette/font choices are deliberately the same ones internal/report's own
// HTML template already uses (reportTemplate in report/render.go) --
// one visual identity across the report attachment and the email that
// delivers it, not two competing ones invented independently.
//
// Returns both an HTML rendering and a plain-text fallback derived from the
// same inputs -- SendEmail always sends both (multipart/alternative over
// SMTP, htmlContent+textContent via Brevo's API) so a plain-text mail client
// still gets something readable instead of raw HTML tags.
//
// heading is a short, bold line under the wordmark ("Verify your email",
// "Your KYC submission was approved"). bodyParagraphs are one or more plain
// paragraphs, escaped and rendered in order -- pass pre-formatted marketing
// copy here, not raw user input beyond what's already safe to echo (an
// email address, a strategy name). ctaText/ctaURL are optional: pass both
// empty to render a plain message with no button.
func RenderEmail(heading string, bodyParagraphs []string, ctaText, ctaURL string) (htmlBody, textBody string) {
	var htmlParas, textParas strings.Builder
	for _, p := range bodyParagraphs {
		fmt.Fprintf(&htmlParas, "<p>%s</p>\n", html.EscapeString(p))
		textParas.WriteString(p)
		textParas.WriteString("\n\n")
	}

	ctaHTML := ""
	ctaTextPlain := ""
	if ctaText != "" && ctaURL != "" {
		ctaHTML = fmt.Sprintf(
			`<p style="margin-top:24px;"><a href="%s" style="display:inline-block;background:#3ecf8e;color:#0f1115;text-decoration:none;font-weight:600;padding:10px 20px;border-radius:8px;">%s</a></p>`,
			html.EscapeString(ctaURL), html.EscapeString(ctaText))
		ctaTextPlain = fmt.Sprintf("%s: %s\n\n", ctaText, ctaURL)
	}

	htmlBody = fmt.Sprintf(emailTemplate, html.EscapeString(heading), html.EscapeString(heading), htmlParas.String(), ctaHTML)
	textBody = fmt.Sprintf("FlowTrade\n%s\n\n%s%s---\nYou're receiving this because you have a FlowTrade account. Manage what you get emailed about from Settings -> Alert preferences.",
		heading, textParas.String(), ctaTextPlain)
	return htmlBody, textBody
}

const emailTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>%s</title>
<style>
  body { font-family: -apple-system, Segoe UI, Roboto, Arial, sans-serif; background: #0f1115; color: #e6e8eb; margin: 0; padding: 24px; }
  .wrap { max-width: 560px; margin: 0 auto; background: #171a21; border: 1px solid #262b35; border-radius: 12px; padding: 32px; }
  .wordmark { font-size: 13px; font-weight: 700; letter-spacing: .04em; color: #9aa1ac; text-transform: uppercase; margin-bottom: 20px; }
  h1 { font-size: 19px; margin: 0 0 16px; color: #e6e8eb; }
  p { font-size: 14px; line-height: 1.6; color: #c7cbd3; margin: 0 0 12px; }
  footer { color: #6b7280; font-size: 11px; margin-top: 28px; border-top: 1px solid #262b35; padding-top: 16px; }
  a { color: #3ecf8e; }
</style>
</head>
<body>
<div class="wrap">
  <div class="wordmark">FlowTrade</div>
  <h1>%s</h1>
  %s
  %s
  <footer>You're receiving this because you have a FlowTrade account. Manage what you get emailed about from Settings &rarr; Alert preferences.</footer>
</div>
</body>
</html>`
