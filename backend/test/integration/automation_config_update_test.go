package integration

import (
	"encoding/json"
	"net/http"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests cover handlers.AutomationHandler.UpdateConfig -- the
// PATCH /automations/:id/config endpoint that lets a user change every field
// chosen at deploy time (not just capital, which UpdateCapital already
// covered). It re-runs Create's own validation, so these focus on the parts
// that are new here: applying a full config update, refusing it while
// suspended (mirroring UpdateCapital's own rule), and re-checking the live
// gate on a mode transition that happens through this endpoint rather than
// through Create.

func TestUpdateConfigAppliesTimeframeUniverseAndRisk(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "configupd-happy-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var auto struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 50000,
	}, token, &auto)

	var updated struct {
		Capital             float64 `json:"capital"`
		Timeframe           string  `json:"timeframe"`
		UniverseMode        string  `json:"universe_mode"`
		CustomTimeframeDays int     `json:"custom_timeframe_days"`
		// RiskConfig is a raw JSON string on the wire (models.Automation.RiskConfig
		// is a Go string field) -- the frontend's automationsApi.updateConfig
		// wrapper stringifies an object into this same shape before sending;
		// this test talks to the handler directly, so it has to do that itself.
		RiskConfig string `json:"risk_config"`
	}
	w := testutil.DoJSON(t, r, http.MethodPatch, "/api/automations/"+auto.ID+"/config", map[string]any{
		"mode": "paper", "capital": 70000,
		"risk_config":   `{"max_daily_loss_pct":4,"max_position_pct":20}`,
		"universe_mode": "all", "timeframe": "1week",
	}, token, &updated)

	if w.Code != http.StatusOK {
		t.Fatalf("update config: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if updated.Capital != 70000 {
		t.Errorf("capital = %v, want 70000", updated.Capital)
	}
	if updated.Timeframe != "1week" {
		t.Errorf("timeframe = %q, want \"1week\"", updated.Timeframe)
	}
	var riskConfig map[string]any
	if err := json.Unmarshal([]byte(updated.RiskConfig), &riskConfig); err != nil {
		t.Fatalf("risk_config isn't valid JSON: %v (%q)", err, updated.RiskConfig)
	}
	if riskConfig["max_daily_loss_pct"] != float64(4) {
		t.Errorf("risk_config.max_daily_loss_pct = %v, want 4", riskConfig["max_daily_loss_pct"])
	}
}

func TestUpdateConfigBlockedWhileSuspended(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "configupd-suspended-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var auto struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 50000,
	}, token, &auto)

	if err := db.Model(&models.Automation{}).Where("id = ?", auto.ID).
		Update("status", models.AutomationSuspended).Error; err != nil {
		t.Fatalf("failed to force-suspend automation for the test: %v", err)
	}

	w := testutil.DoJSON(t, r, http.MethodPatch, "/api/automations/"+auto.ID+"/config", map[string]any{
		"mode": "paper", "capital": 60000, "universe_mode": "all", "timeframe": "1day",
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("update config while suspended: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

// TestUpdateConfigRechecksSEBIGateOnTransitionToLive proves the mode
// transition goes through the same live gate Create enforces, not a
// grandfathered pass-through -- an automation created in paper mode against
// an unregistered strategy must still be refused when the SAME automation is
// edited into live mode later.
func TestUpdateConfigRechecksSEBIGateOnTransitionToLive(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	// Admin identity so the request reaches the SEBI check rather than being
	// turned away earlier by the admin-only live rollout gate -- same
	// reasoning as automation_live_gate_test.go's SEBI test.
	token, userID := adminTokenFor(t, r, "configupd-sebi-"+uuid.NewString()[:8]+"@example.com")
	testutil.DepositPaper(t, r, token, 100000)
	verifyKYC(t, db, userID)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var auto struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 50000,
	}, token, &auto)

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPatch, "/api/automations/"+auto.ID+"/config", map[string]any{
		"mode": "live", "capital": 50000, "universe_mode": "all", "timeframe": "1day",
	}, token, &resp)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("moving to live against a non-SEBI-registered strategy: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}
