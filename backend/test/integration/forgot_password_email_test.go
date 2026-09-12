package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"
)

// capturedBrevoSend is the subset of Brevo's transactional-email request body
// the forgot-password test needs to assert on.
type capturedBrevoSend struct {
	Sender struct {
		Email string `json:"email"`
	} `json:"sender"`
	To []struct {
		Email string `json:"email"`
	} `json:"to"`
	Subject     string `json:"subject"`
	TextContent string `json:"textContent"`
	HTMLContent string `json:"htmlContent"`
}

// TestForgotPasswordSendsResetEmailViaBrevo is the end-to-end proof that the
// password-reset path actually hands a well-formed email to the configured
// transport: register + verify a real account, POST /api/auth/forgot-password,
// and assert the (mocked) Brevo endpoint received a send addressed to that
// user, from the configured sender, carrying a reset link built from
// PUBLIC_APP_URL. sendAuthLink runs synchronously inside the handler, so by
// the time the HTTP call returns the mock has already been hit.
func TestForgotPasswordSendsResetEmailViaBrevo(t *testing.T) {
	testutil.RequireDB(t)

	var (
		mu       sync.Mutex
		gotSend  *capturedBrevoSend
		gotKey   string
		hitCount int
	)
	brevo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hitCount++
		gotKey = r.Header.Get("api-key")
		var body capturedBrevoSend
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("mock Brevo: decoding request body: %v", err)
		}
		gotSend = &body
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"messageId":"test-message-id"}`))
	}))
	defer brevo.Close()

	prev := config.AppConfig
	t.Cleanup(func() { config.AppConfig = prev })
	// No transport during register/verify, so those emails don't also hit the
	// mock -- the count assertion below expects exactly the reset email.
	config.AppConfig.BrevoAPIKey = ""
	config.AppConfig.SMTPHost = ""

	r := testutil.NewRouter()
	const email = "reset-email@example.com"
	// register + verify run first, in the default (dev) environment, so they
	// can use the dev_verification_link the response echoes back.
	registerAndVerify(t, r, email, "correct-horse-battery-staple")

	// Now configure the transport and exercise the real (non-dev) send path:
	// no dev_link in the response, email delivered only via Brevo.
	config.AppConfig.BrevoAPIKey = "test-brevo-key"
	config.AppConfig.BrevoAPIURL = brevo.URL
	config.AppConfig.SMTPFrom = "sender@flowtrade.test"
	config.AppConfig.PublicAppURL = "https://app.flowtrade.test"
	config.AppConfig.Environment = "production"

	var forgotResp struct {
		Message string `json:"message"`
		DevLink string `json:"dev_link"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/forgot-password",
		map[string]string{"email": email}, "", &forgotResp)
	if w.Code != http.StatusOK {
		t.Fatalf("forgot-password: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	// Production must not echo the reset link back in the response body.
	if forgotResp.DevLink != "" {
		t.Errorf("forgot-password leaked a dev_link in production: %q", forgotResp.DevLink)
	}

	mu.Lock()
	defer mu.Unlock()

	if hitCount != 1 {
		t.Fatalf("mock Brevo endpoint was hit %d times, want exactly 1 -- the reset email was not sent", hitCount)
	}
	if gotKey != "test-brevo-key" {
		t.Errorf("Brevo api-key header = %q, want test-brevo-key", gotKey)
	}
	if gotSend.Sender.Email != "sender@flowtrade.test" {
		t.Errorf("sender = %q, want sender@flowtrade.test (SMTP_FROM)", gotSend.Sender.Email)
	}
	if len(gotSend.To) != 1 || gotSend.To[0].Email != email {
		t.Errorf("recipients = %v, want [%s]", gotSend.To, email)
	}
	if !strings.Contains(strings.ToLower(gotSend.Subject), "reset your password") {
		t.Errorf("subject = %q, want it to mention resetting the password", gotSend.Subject)
	}

	wantLinkPrefix := "https://app.flowtrade.test/auth/reset-password?token="
	if !strings.Contains(gotSend.TextContent, wantLinkPrefix) && !strings.Contains(gotSend.HTMLContent, wantLinkPrefix) {
		t.Errorf("neither text nor HTML body contains a reset link starting %q\ntext: %s\nhtml: %s",
			wantLinkPrefix, gotSend.TextContent, gotSend.HTMLContent)
	}
}

// TestForgotPasswordSurfacesBrevoFailureAsOpsAlert covers the silent-failure
// gap: when the transport rejects the send (bad key, unverified sender,
// quota), the user still gets the generic "check your email" 200 -- but the
// operator must get a signal. sendAuthLink raises a platform-wide OpsAlert
// on a hard send failure; assert that happens.
func TestForgotPasswordSurfacesBrevoFailureAsOpsAlert(t *testing.T) {
	testutil.RequireDB(t)

	brevo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"Key not found"}`))
	}))
	defer brevo.Close()

	prev := config.AppConfig
	t.Cleanup(func() { config.AppConfig = prev })
	config.AppConfig.BrevoAPIKey = ""
	config.AppConfig.SMTPHost = ""

	r := testutil.NewRouter()
	const email = "reset-fail@example.com"
	registerAndVerify(t, r, email, "correct-horse-battery-staple")

	// Configure a transport that rejects every send, and clear any prior
	// alert / dedupe window so the one we assert on is from THIS reset email.
	config.AppConfig.BrevoAPIKey = "wrong-key"
	config.AppConfig.BrevoAPIURL = brevo.URL
	config.AppConfig.SMTPFrom = "sender@flowtrade.test"
	config.AppConfig.PublicAppURL = "https://app.flowtrade.test"
	config.AppConfig.Environment = "production"
	database.DB.Exec("DELETE FROM rate_limit_buckets WHERE key = ?", "opsalert-email-delivery-failure")
	database.DB.Where("source = ?", models.AlertSourceEmailDelivery).Delete(&models.OpsAlert{})

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/forgot-password",
		map[string]string{"email": email}, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("forgot-password with a failing transport: status = %d, want 200 (must stay generic), body: %s", w.Code, w.Body.String())
	}

	var alert models.OpsAlert
	if err := database.DB.Where("source = ?", models.AlertSourceEmailDelivery).
		Order("created_at desc").First(&alert).Error; err != nil {
		t.Fatalf("no OpsAlert with source=%q was raised after the reset email failed to send: %v",
			models.AlertSourceEmailDelivery, err)
	}
	if alert.Severity != models.AlertSeverityCritical {
		t.Errorf("alert.Severity = %q, want %q", alert.Severity, models.AlertSeverityCritical)
	}
}
