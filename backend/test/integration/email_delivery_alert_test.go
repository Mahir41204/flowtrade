package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// withProductionEnvironment sets config.AppConfig.Environment to
// "production" for the duration of a test and restores the previous value
// on cleanup -- same pattern as metrics_test.go's withMetricsToken.
func withProductionEnvironment(t *testing.T) {
	t.Helper()
	prev := config.AppConfig.Environment
	config.AppConfig.Environment = "production"
	t.Cleanup(func() { config.AppConfig.Environment = prev })
}

// TestRegisterInProductionWithNoEmailPathRaisesOpsAlert covers W4-08/FT-08:
// before this, an unconfigured SMTP_HOST/BREVO_API_KEY in production meant
// a customer could register and never be able to verify their email, with
// the only symptom being a zap.Error log line nobody was necessarily
// watching. handlers.sendAuthLink now also raises a platform-wide
// OpsAlert the first time this happens.
func TestRegisterInProductionWithNoEmailPathRaisesOpsAlert(t *testing.T) {
	testutil.RequireDB(t)
	withProductionEnvironment(t)
	// Ensure no email path is configured for this test, regardless of what
	// the host environment running the test suite happens to have set.
	prevSMTP, prevBrevo := config.AppConfig.SMTPHost, config.AppConfig.BrevoAPIKey
	config.AppConfig.SMTPHost = ""
	config.AppConfig.BrevoAPIKey = ""
	t.Cleanup(func() {
		config.AppConfig.SMTPHost = prevSMTP
		config.AppConfig.BrevoAPIKey = prevBrevo
	})

	// Clear any prior alert-dedupe window from an earlier test run against
	// the same shared schema, so this test doesn't spuriously see "already
	// alerted" and find nothing.
	database.DB.Exec("DELETE FROM rate_limit_buckets WHERE key = ?", "opsalert-email-delivery-failure")
	database.DB.Where("source = ?", models.AlertSourceEmailDelivery).Delete(&models.OpsAlert{})

	r := testutil.NewRouter()
	email := "email-alert-" + uuid.NewString() + "@example.com"

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email": email, "password": "correct-horse-battery-staple", "phone": "9876543210",
	}, "", nil)
	// Registration itself must still succeed -- sendAuthLink is
	// fire-and-forget, called before the response is written, so a broken
	// email path must never block account creation.
	if w.Code != http.StatusCreated {
		t.Fatalf("register with no email path configured in production: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}

	// sendAuthLink/alertOnEmailDeliveryFailure run synchronously within the
	// register request handler, before it responds -- no async work to
	// wait for here.
	var alert models.OpsAlert
	if err := database.DB.Where("source = ?", models.AlertSourceEmailDelivery).
		Order("created_at desc").First(&alert).Error; err != nil {
		t.Fatalf("no OpsAlert with source=%q was raised after registering with no email path configured in production: %v",
			models.AlertSourceEmailDelivery, err)
	}

	if alert.Severity != models.AlertSeverityCritical {
		t.Errorf("alert.Severity = %q, want %q", alert.Severity, models.AlertSeverityCritical)
	}
}
