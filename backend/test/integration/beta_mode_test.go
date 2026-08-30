package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestBetaModeBlocksRealBrokerConnect confirms handlers.betaModeBlocked
// refuses every broker connect attempt during beta -- both real
// integrations (Motilal Oswal, Upstox) before ever reaching their actual
// APIs, and the four simulated ones, which used to stay reachable as a
// testing affordance but now get the same friendly beta-mode response
// uniformly, since a tester connecting even a simulated broker had no way
// to tell it wasn't real.
func TestBetaModeBlocksRealBrokerConnect(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	testutil.EnableBetaMode(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "beta-connect-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var resp struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/brokers", map[string]any{
		"broker":           "motilal_oswal",
		"external_user_id": "irrelevant",
		"password":         "irrelevant",
		"dob":              "01/01/1990",
		"totp_secret":      "irrelevant",
	}, token, &resp)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("connect motilal_oswal in beta mode: status = %d, want 503, body: %s", w.Code, w.Body.String())
	}
	if resp.Code != "beta_mode" {
		t.Errorf("connect motilal_oswal in beta mode: code = %q, want \"beta_mode\"", resp.Code)
	}

	wUp := testutil.DoJSON(t, r, http.MethodGet, "/api/brokers/hosted-login/upstox/url", nil, token, &resp)
	if wUp.Code != http.StatusServiceUnavailable {
		t.Fatalf("upstox hosted-login-url in beta mode: status = %d, want 503, body: %s", wUp.Code, wUp.Body.String())
	}
	if resp.Code != "beta_mode" {
		t.Errorf("upstox hosted-login-url in beta mode: code = %q, want \"beta_mode\"", resp.Code)
	}

	wMO := testutil.DoJSON(t, r, http.MethodGet, "/api/brokers/hosted-login/motilal_oswal/url", nil, token, &resp)
	if wMO.Code != http.StatusServiceUnavailable {
		t.Fatalf("motilal_oswal hosted-login-url in beta mode: status = %d, want 503, body: %s", wMO.Code, wMO.Body.String())
	}
	if resp.Code != "beta_mode" {
		t.Errorf("motilal_oswal hosted-login-url in beta mode: code = %q, want \"beta_mode\"", resp.Code)
	}

	// Simulated brokers are blocked too now, not just the two real
	// integrations.
	wSim := testutil.DoJSON(t, r, http.MethodPost, "/api/brokers", map[string]any{
		"broker": "zerodha",
	}, token, &resp)
	if wSim.Code != http.StatusServiceUnavailable {
		t.Fatalf("connect zerodha (simulated) in beta mode: status = %d, want 503, body: %s", wSim.Code, wSim.Body.String())
	}
	if resp.Code != "beta_mode" {
		t.Errorf("connect zerodha (simulated) in beta mode: code = %q, want \"beta_mode\"", resp.Code)
	}
}

// TestBetaModeAdminBypassesBrokerConnect confirms the admin carve-out added
// to handlers.betaModeBlocked: the platform operator needs to connect a real
// broker account to verify the live-trading path end-to-end, so an admin
// caller is not held behind the beta gate, while a non-admin in the exact
// same beta mode still is.
func TestBetaModeAdminBypassesBrokerConnect(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	testutil.EnableBetaMode(t)
	r := testutil.NewRouter()

	tokenAdmin, _ := adminTokenFor(t, r, "beta-admin-"+uuid.NewString()[:8]+"@example.com")
	tokenUser, _ := testutil.RegisterAndLogin(t, r, "beta-user-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	body := map[string]any{
		"broker":           "motilal_oswal",
		"external_user_id": "irrelevant",
		"password":         "irrelevant",
		"dob":              "01/01/1990",
		"totp_secret":      "irrelevant",
	}

	var resp struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}

	// Admin: NOT beta-blocked. The connect still fails further down (no real
	// MO session in a test), but never with the beta-mode 503/code.
	wAdmin := testutil.DoJSON(t, r, http.MethodPost, "/api/brokers", body, tokenAdmin, &resp)
	if wAdmin.Code == http.StatusServiceUnavailable && resp.Code == "beta_mode" {
		t.Fatalf("admin connect in beta mode was beta-blocked: status = %d, body: %s", wAdmin.Code, wAdmin.Body.String())
	}

	// Non-admin: still blocked, same as before.
	resp.Code = ""
	wUser := testutil.DoJSON(t, r, http.MethodPost, "/api/brokers", body, tokenUser, &resp)
	if wUser.Code != http.StatusServiceUnavailable || resp.Code != "beta_mode" {
		t.Fatalf("non-admin connect in beta mode: status = %d, code = %q, want 503 / beta_mode, body: %s",
			wUser.Code, resp.Code, wUser.Body.String())
	}
}
