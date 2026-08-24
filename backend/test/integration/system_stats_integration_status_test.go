package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/kyc/persona"
	"flowtrade/test/testutil"
)

// TestSystemStatsReportsIntegrationConfiguredStatus covers W2-03/FT-01: the
// admin System tab previously had no way to see whether Persona/Cashfree/
// Razorpay/Motilal/Upstox/email were actually configured in the RUNNING
// process -- a silently-unbound env var (see internal/config's
// bindAllConfigEnvVars) or a forgotten setup step was only discoverable by
// an integration failing at the exact moment a customer needed it.
func TestSystemStatsReportsIntegrationConfiguredStatus(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "admin-integration-status@example.com")

	// persona.Svc reflects whatever the test process's own config produced
	// at boot (see cmd/api/main.go / test/testutil's own setup) -- normally
	// unconfigured in a test environment. Force it into a known
	// "configured" state for this one assertion, then restore it, so this
	// test doesn't depend on (or leak) whatever the host environment
	// happens to have set for real Persona credentials.
	prevSvc := persona.Svc
	persona.Svc = persona.New(persona.Config{APIKey: "test-key", InquiryTemplateID: "test-template"})
	t.Cleanup(func() { persona.Svc = prevSvc })

	var resp struct {
		Integrations map[string]bool `json:"integrations"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/system-stats", nil, tokenAdmin, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/system-stats: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}

	for _, key := range []string{"motilal_oswal", "upstox", "persona", "cashfree", "razorpay", "email"} {
		if _, ok := resp.Integrations[key]; !ok {
			t.Errorf("integrations map is missing key %q", key)
		}
	}

	if !resp.Integrations["persona"] {
		t.Error(`integrations["persona"] = false, want true -- persona.Svc was set to a configured client for this test`)
	}
}
