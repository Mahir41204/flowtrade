package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests cover the SEBI registration upgrade: a real per-strategy
// filing history (models.SEBIRegistration) replacing the bare
// Strategy.SEBIRegistrationStatus string an admin could flip with no trace
// of why.

func TestFileSEBIRegistrationUpdatesStrategyStatus(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "sebi-file-admin-"+uuid.NewString()[:8]+"@example.com")
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var registration struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategies/"+strategyID.String()+"/sebi-registration",
		map[string]any{"status": "registered", "registration_number": "SEBI/ALGO/2026/00123"}, tokenAdmin, &registration)
	if w.Code != http.StatusCreated {
		t.Fatalf("file registration: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
	if registration.Status != "registered" {
		t.Errorf("registration status = %q, want registered", registration.Status)
	}

	var strategy struct {
		SEBIRegistrationStatus string `json:"sebi_registration_status"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/"+strategyID.String(), nil, tokenAdmin, &strategy)
	if strategy.SEBIRegistrationStatus != "registered" {
		t.Errorf("strategy.sebi_registration_status = %q, want registered", strategy.SEBIRegistrationStatus)
	}
}

func TestFileSEBIRegistrationRejectsDuplicateActive(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "sebi-dup-admin-"+uuid.NewString()[:8]+"@example.com")
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	w1 := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategies/"+strategyID.String()+"/sebi-registration",
		map[string]any{"status": "pending"}, tokenAdmin, nil)
	if w1.Code != http.StatusCreated {
		t.Fatalf("first file: status = %d, want 201, body: %s", w1.Code, w1.Body.String())
	}

	w2 := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategies/"+strategyID.String()+"/sebi-registration",
		map[string]any{"status": "registered"}, tokenAdmin, nil)
	if w2.Code != http.StatusConflict {
		t.Errorf("second file while active: status = %d, want 409, body: %s", w2.Code, w2.Body.String())
	}
}

func TestRevokeSEBIRegistrationSetsStrategyRevoked(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "sebi-revoke-admin-"+uuid.NewString()[:8]+"@example.com")
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var registration struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategies/"+strategyID.String()+"/sebi-registration",
		map[string]any{"status": "registered", "registration_number": "SEBI/ALGO/2026/00456"}, tokenAdmin, &registration)

	wRevoke := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/sebi-registrations/"+registration.ID+"/revoke",
		map[string]any{"reason": "certificate expired"}, tokenAdmin, nil)
	if wRevoke.Code != http.StatusOK {
		t.Fatalf("revoke: status = %d, want 200, body: %s", wRevoke.Code, wRevoke.Body.String())
	}

	var strategy struct {
		SEBIRegistrationStatus string `json:"sebi_registration_status"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/"+strategyID.String(), nil, tokenAdmin, &strategy)
	if strategy.SEBIRegistrationStatus != "revoked" {
		t.Errorf("strategy.sebi_registration_status after revoke = %q, want revoked", strategy.SEBIRegistrationStatus)
	}

	// A revoked registration can't be revoked again -- the row would lose
	// track of who revoked it first.
	wRevokeAgain := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/sebi-registrations/"+registration.ID+"/revoke",
		map[string]any{"reason": "duplicate"}, tokenAdmin, nil)
	if wRevokeAgain.Code != http.StatusNotFound {
		t.Errorf("re-revoke: status = %d, want 404 (already revoked)", wRevokeAgain.Code)
	}

	// And filing a fresh one afterward must work -- revoked is not a
	// permanent lock on the strategy, just on that one filing.
	wRefile := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategies/"+strategyID.String()+"/sebi-registration",
		map[string]any{"status": "registered", "registration_number": "SEBI/ALGO/2026/00789"}, tokenAdmin, nil)
	if wRefile.Code != http.StatusCreated {
		t.Errorf("re-file after revoke: status = %d, want 201, body: %s", wRefile.Code, wRefile.Body.String())
	}
}

func TestSEBIRegistrationBlocksLiveDeployUntilRegistered(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, userID := adminTokenFor(t, r, "sebi-live-gate-"+uuid.NewString()[:8]+"@example.com")
	uid, _ := uuid.Parse(userID)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")
	seedPaperTrackRecord(t, db, uid, strategyID, 30)
	verifyKYC(t, db, userID)

	// Unregistered: refused.
	wBefore := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 5000,
	}, tokenAdmin, nil)
	if wBefore.Code != http.StatusUnprocessableEntity {
		t.Fatalf("live deploy before registering: status = %d, want 422, body: %s", wBefore.Code, wBefore.Body.String())
	}

	testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategies/"+strategyID.String()+"/sebi-registration",
		map[string]any{"status": "registered", "registration_number": "SEBI/ALGO/2026/GATE"}, tokenAdmin, nil)

	// Registered, but still no broker connection -- the gate should now be
	// past the SEBI check specifically (400 for missing broker, not 422 for
	// SEBI), confirming the new filing flow feeds the exact same gate the
	// old bare status string did.
	wAfter := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 5000,
	}, tokenAdmin, nil)
	if wAfter.Code != http.StatusBadRequest {
		t.Errorf("live deploy after registering (no broker): status = %d, want 400, body: %s", wAfter.Code, wAfter.Body.String())
	}
}

func TestSEBIRegistrationRoutesRequireAdmin(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "sebi-noadmin-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	cases := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/admin/strategies/" + strategyID.String() + "/sebi-registrations", nil},
		{http.MethodPost, "/api/admin/strategies/" + strategyID.String() + "/sebi-registration", map[string]any{"status": "registered"}},
		{http.MethodPost, "/api/admin/sebi-registrations/" + uuid.NewString() + "/revoke", map[string]any{"reason": "x"}},
	}
	for _, tc := range cases {
		w := testutil.DoJSON(t, r, tc.method, tc.path, tc.body, token, nil)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin: status = %d, want 403", tc.method, tc.path, w.Code)
		}
	}
}
