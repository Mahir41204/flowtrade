package alerts

import (
	"encoding/json"
	"flowtrade/internal/config"
	"net/http"
	"net/http/httptest"
	"testing"
)

// withBrevoTestServer points config.AppConfig.BrevoAPIURL at a local httptest.Server for the
// duration of one test, and sets/restores config.AppConfig's BrevoAPIKey and
// SMTPFrom (the sender address sendViaBrevoAPI reuses from SMTP config).
func withBrevoTestServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	prevURL, prevKey, prevFrom := config.AppConfig.BrevoAPIURL, config.AppConfig.BrevoAPIKey, config.AppConfig.SMTPFrom
	config.AppConfig.BrevoAPIURL = srv.URL
	config.AppConfig.BrevoAPIKey = "test-brevo-key"
	config.AppConfig.SMTPFrom = "sender@example.com"
	t.Cleanup(func() {
		config.AppConfig.BrevoAPIURL = prevURL
		config.AppConfig.BrevoAPIKey = prevKey
		config.AppConfig.SMTPFrom = prevFrom
	})
}

func TestSendEmailPrefersBrevoAPIWhenConfigured(t *testing.T) {
	var gotAPIKey, gotContentType string
	var gotBody brevoEmailRequest
	withBrevoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("api-key")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decoding request body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"messageId":"test-id"}`))
	})

	if err := SendEmail("someone@example.com", "test subject", "<p>test body</p>", "test body"); err != nil {
		t.Fatalf("SendEmail: %v", err)
	}

	if gotAPIKey != "test-brevo-key" {
		t.Errorf("api-key header = %q, want test-brevo-key", gotAPIKey)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotBody.Sender.Email != "sender@example.com" {
		t.Errorf("sender = %q, want sender@example.com (SMTP_FROM)", gotBody.Sender.Email)
	}
	if len(gotBody.To) != 1 || gotBody.To[0].Email != "someone@example.com" {
		t.Errorf("to = %v, want [someone@example.com]", gotBody.To)
	}
	if gotBody.Subject != "test subject" || gotBody.TextContent != "test body" || gotBody.HTMLContent != "<p>test body</p>" {
		t.Errorf("subject/text/html = %q/%q/%q, want test subject/test body/<p>test body</p>",
			gotBody.Subject, gotBody.TextContent, gotBody.HTMLContent)
	}
}

func TestSendEmailSurfacesBrevoAPIErrors(t *testing.T) {
	withBrevoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"code":"unauthorized","message":"Key not found"}`))
	})

	err := SendEmail("someone@example.com", "subject", "<p>body</p>", "body")
	if err == nil {
		t.Fatal("SendEmail returned nil error for a 401 Brevo response, want a surfaced error")
	}
}

func TestSendEmailWithAttachmentUsesBrevoAPIWhenConfigured(t *testing.T) {
	var gotBody brevoEmailRequest
	withBrevoTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decoding request body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
	})

	err := SendEmailWithAttachment("someone@example.com", "subject", "<p>body</p>", "body",
		"report.csv", "text/csv", []byte("col1,col2\n1,2\n"))
	if err != nil {
		t.Fatalf("SendEmailWithAttachment: %v", err)
	}

	if len(gotBody.Attachment) != 1 {
		t.Fatalf("attachment count = %d, want 1", len(gotBody.Attachment))
	}
	if gotBody.Attachment[0].Name != "report.csv" {
		t.Errorf("attachment name = %q, want report.csv", gotBody.Attachment[0].Name)
	}
	if gotBody.Attachment[0].Content == "" {
		t.Error("attachment content is empty, want base64-encoded file bytes")
	}
}
