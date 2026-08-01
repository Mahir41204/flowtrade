package alerts

import "testing"

func TestRenderEmailEscapesUserInput(t *testing.T) {
	htmlBody, textBody := RenderEmail("Hi <script>alert(1)</script>", []string{"body & <b>stuff</b>"}, "", "")
	if !contains(htmlBody, "&lt;script&gt;") {
		t.Errorf("heading was not HTML-escaped: %s", htmlBody)
	}
	if !contains(htmlBody, "&amp;") || !contains(htmlBody, "&lt;b&gt;") {
		t.Errorf("body paragraph was not HTML-escaped: %s", htmlBody)
	}
	// The plain-text fallback must never HTML-escape -- it's read as-is, not
	// rendered by a browser.
	if !contains(textBody, "body & <b>stuff</b>") {
		t.Errorf("text body should carry the raw paragraph, got: %s", textBody)
	}
}

func TestRenderEmailOmitsCTAWhenEmpty(t *testing.T) {
	htmlBody, textBody := RenderEmail("Heading", []string{"Paragraph."}, "", "")
	if contains(htmlBody, "<a href") {
		t.Errorf("expected no CTA link when ctaText/ctaURL are empty, got: %s", htmlBody)
	}
	if contains(textBody, "http") {
		t.Errorf("expected no CTA line in text body, got: %s", textBody)
	}
}

func TestRenderEmailCTA(t *testing.T) {
	htmlBody, textBody := RenderEmail("Heading", []string{"Paragraph."}, "Verify email", "https://example.com/verify?token=abc")
	if !contains(htmlBody, `href="https://example.com/verify?token=abc"`) {
		t.Errorf("expected CTA href in html body, got: %s", htmlBody)
	}
	if !contains(htmlBody, "Verify email") {
		t.Errorf("expected CTA text in html body, got: %s", htmlBody)
	}
	if !contains(textBody, "https://example.com/verify?token=abc") {
		t.Errorf("expected CTA URL in text body, got: %s", textBody)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && indexOf(s, substr) >= 0
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

func TestEmailableKindsIsSmall(t *testing.T) {
	// This allowlist exists specifically to keep the email surface small --
	// a regression here (someone adding kinds back one at a time until it's
	// 20 again) should fail loudly rather than silently reintroduce the
	// exact problem it was built to fix.
	if len(emailableKinds) > 5 {
		t.Errorf("emailableKinds has grown to %d entries -- re-read this map's own doc "+
			"comment before adding more; it's meant to stay short", len(emailableKinds))
	}
	for _, want := range []string{"kyc_decision", "trade_report"} {
		if !emailableKinds[want] {
			t.Errorf("expected %q to remain in emailableKinds", want)
		}
	}
}
