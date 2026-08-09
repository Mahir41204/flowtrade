package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestBetaModeBlocksRealBrokerConnect confirms handlers.betaModeBlocked
// refuses Motilal Oswal/Upstox connect attempts before ever reaching their
// real APIs, while leaving the simulated brokers (a disclosed testing
// affordance with no real API behind them) reachable so paper-mode users
// can still exercise the broker-connection UI during beta.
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

	// The simulated brokers are unaffected -- beta mode only concerns the
	// two real integrations.
	var conn struct {
		Broker string `json:"broker"`
		Status string `json:"status"`
	}
	wSim := testutil.DoJSON(t, r, http.MethodPost, "/api/brokers", map[string]any{
		"broker": "zerodha",
	}, token, &conn)
	if wSim.Code != http.StatusCreated {
		t.Fatalf("connect zerodha (simulated) in beta mode: status = %d, want 201, body: %s", wSim.Code, wSim.Body.String())
	}
	if conn.Status != "connected" {
		t.Errorf("connect zerodha (simulated) in beta mode: status field = %q, want \"connected\"", conn.Status)
	}
}
