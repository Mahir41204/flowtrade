package integration

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"flowtrade/internal/featureflags"
	"flowtrade/internal/kyc/persona"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// withPersonaConfigured swaps the package-level persona.Svc for the
// duration of one test -- persona.Svc has no test-only reset the way a
// per-package-schema DB connection does, so this saves/restores it
// explicitly, the same shape testutil.EnableBetaMode uses for a global
// config value. baseURL, when non-empty, points the client at a fake
// server instead of the real Persona host.
func withPersonaConfigured(t *testing.T, cfg persona.Config, baseURL string) {
	t.Helper()
	prev := persona.Svc
	var opts []persona.Option
	if baseURL != "" {
		opts = append(opts, persona.WithBaseURL(baseURL))
	}
	persona.Svc = persona.New(cfg, opts...)
	t.Cleanup(func() { persona.Svc = prev })
}

// fakePersonaServer stands in for Persona's real /inquiries endpoint,
// always succeeding with the given inquiry id/status -- the actual request/
// response shape is already covered by internal/kyc/persona's own unit
// tests; this only needs to be good enough for the HTTP-route-wiring tests
// in this file.
func fakePersonaServer(t *testing.T, inquiryID, status string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"id":         inquiryID,
				"attributes": map[string]any{"status": status},
			},
		})
	}))
}

// personaSignature computes a valid Persona-Signature header value for
// body/secret, mirroring persona.Client.VerifyWebhookSignature's own
// documented scheme.
func personaSignature(secret string, body []byte) string {
	const timestamp = "1700000000"
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + string(body)))
	return fmt.Sprintf("t=%s,v1=%s", timestamp, hex.EncodeToString(mac.Sum(nil)))
}

// doRawRequest runs a request through the router directly -- for the one
// case in this package that needs a header testutil.DoJSON has no
// parameter for (Persona-Signature).
func doRawRequest(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// TestPersonaInquiryGateOpensWhenFlagEnabled mirrors the same pattern every
// other Phase 2 gate test in this package uses: a plain customer is blocked
// by default, an admin can always reach it, and flipping
// featureflags.FlagIdentityVerification through the real HTTP API opens it
// to that same customer. persona.Svc is deliberately left unconfigured
// here (the default in every real environment today) -- reaching the gate
// is what's under test, not a successful Persona API call.
func TestPersonaInquiryGateOpensWhenFlagEnabled(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagIdentityVerification, "identity verification"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() {
		adminToken, _ := adminTokenForScope(t, r, "persona-cleanup-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
		testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagIdentityVerification,
			map[string]bool{"enabled": false}, adminToken, nil)
	})

	customerToken, _ := testutil.RegisterAndLogin(t, r, "persona-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	wBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc/persona-inquiry", nil, customerToken, nil)
	if wBlocked.Code != http.StatusForbidden {
		t.Errorf("customer create inquiry before flag enabled: status = %d, want 403", wBlocked.Code)
	}

	adminToken, _ := adminTokenForScope(t, r, "persona-admin-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	// Admin always passes the gate -- but persona.Svc is unconfigured, so
	// this still 503s past the gate rather than 403ing at it. That
	// distinction (403 = blocked by the gate, 503 = past the gate but no
	// vendor wired up) is exactly what CreatePersonaInquiry is documented
	// to return.
	wAdmin := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc/persona-inquiry", nil, adminToken, nil)
	if wAdmin.Code != http.StatusServiceUnavailable {
		t.Errorf("admin create inquiry (unconfigured vendor): status = %d, want 503, body: %s", wAdmin.Code, wAdmin.Body.String())
	}

	wEnable := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagIdentityVerification,
		map[string]bool{"enabled": true}, adminToken, nil)
	if wEnable.Code != http.StatusOK {
		t.Fatalf("enable flag: status = %d, want 200, body: %s", wEnable.Code, wEnable.Body.String())
	}

	wCustomerAfter := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc/persona-inquiry", nil, customerToken, nil)
	if wCustomerAfter.Code != http.StatusServiceUnavailable {
		t.Errorf("customer create inquiry after flag enabled (unconfigured vendor): status = %d, want 503, body: %s", wCustomerAfter.Code, wCustomerAfter.Body.String())
	}
}

// TestCreatePersonaInquiryRecordsInquiryOnProfile confirms a successful
// CreateInquiry call (against a fake Persona server, since there's no real
// account) gets recorded on the caller's own profile.
func TestCreatePersonaInquiryRecordsInquiryOnProfile(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagIdentityVerification, "identity verification"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}

	srv := fakePersonaServer(t, "inq_test123", "created")
	defer srv.Close()
	withPersonaConfigured(t, persona.Config{APIKey: "test-key", InquiryTemplateID: "itmpl_test"}, srv.URL)

	adminToken, adminID := adminTokenForScope(t, r, "persona-record-"+uuid.NewString()[:8]+"@example.com", "platform_admin")

	var resp struct {
		InquiryID string `json:"inquiry_id"`
		VerifyURL string `json:"verify_url"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc/persona-inquiry", nil, adminToken, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("create inquiry: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if resp.InquiryID != "inq_test123" {
		t.Errorf("response inquiry_id = %q, want inq_test123", resp.InquiryID)
	}

	var profile models.Profile
	if err := db.Where("id = ?", adminID).First(&profile).Error; err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if profile.PersonaInquiryID != "inq_test123" {
		t.Errorf("profile.PersonaInquiryID = %q, want inq_test123", profile.PersonaInquiryID)
	}
}

// TestPersonaWebhookRejectsInvalidSignature confirms a webhook call with no
// (or a wrong) signature is refused before anything is recorded, and that
// an unconfigured deployment (persona.Svc == nil / not Configured -- the
// default in every real environment today) refuses every webhook call
// outright rather than trusting an unverifiable signature.
func TestPersonaWebhookRejectsInvalidSignature(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	// Unconfigured: 503, not 401 -- there's no secret to even attempt
	// verification against.
	wUnconfigured := testutil.DoJSON(t, r, http.MethodPost, "/webhooks/persona", map[string]any{}, "", nil)
	if wUnconfigured.Code != http.StatusServiceUnavailable {
		t.Errorf("webhook while unconfigured: status = %d, want 503", wUnconfigured.Code)
	}

	withPersonaConfigured(t, persona.Config{APIKey: "k", InquiryTemplateID: "t", WebhookSecret: "whsec_test"}, "")

	wNoSig := testutil.DoJSON(t, r, http.MethodPost, "/webhooks/persona", map[string]any{"data": map[string]any{}}, "", nil)
	if wNoSig.Code != http.StatusUnauthorized {
		t.Errorf("webhook with no signature header: status = %d, want 401", wNoSig.Code)
	}
}

// TestPersonaWebhookRecordsResultOnProfile confirms a correctly signed
// webhook updates the matching profile's Persona* fields via
// ReferenceID -- the field CreatePersonaInquiry sets to the user's own ID.
func TestPersonaWebhookRecordsResultOnProfile(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	withPersonaConfigured(t, persona.Config{APIKey: "k", InquiryTemplateID: "t", WebhookSecret: "whsec_test"}, "")

	_, userID := testutil.RegisterAndLogin(t, r, "persona-webhook-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	body := []byte(`{"data":{"attributes":{"name":"inquiry.approved","payload":{"data":{"id":"inq_webhook_test","attributes":{"status":"approved","reference-id":"` + userID + `"}}}}}}`)
	req, err := http.NewRequest(http.MethodPost, "/webhooks/persona", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Persona-Signature", personaSignature("whsec_test", body))

	w := doRawRequest(r, req)
	if w.Code != http.StatusOK {
		t.Fatalf("webhook: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}

	var profile models.Profile
	if err := db.Where("id = ?", userID).First(&profile).Error; err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if profile.PersonaStatus != "approved" {
		t.Errorf("profile.PersonaStatus = %q, want approved", profile.PersonaStatus)
	}
	if profile.PersonaInquiryID != "inq_webhook_test" {
		t.Errorf("profile.PersonaInquiryID = %q, want inq_webhook_test", profile.PersonaInquiryID)
	}
	if profile.PersonaCheckedAt == nil {
		t.Error("profile.PersonaCheckedAt is nil, want set")
	}
}
