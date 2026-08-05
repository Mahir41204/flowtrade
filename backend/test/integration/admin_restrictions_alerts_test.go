package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/internal/risk"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests cover the admin restriction and alert system: per-user
// halt/resume, the two increase-only UserRestriction kinds, and the
// OpsAlert acknowledge flow -- the "basic incident/alert flow" SPEC.md's
// Phase 1 admin scope calls for, which had no implementation at all before
// this (see models.OpsAlert/models.UserRestriction's own doc comments).

func TestDeploymentsBlockedRestrictionPreventsNewAutomation(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "restrict-deploy-admin-"+uuid.NewString()[:8]+"@example.com")
	token, userID := testutil.RegisterAndLogin(t, r, "restrict-deploy-user-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 50000)
	strategyID := seedRegisteredStrategy(t, db, "registered")

	var restriction struct {
		ID string `json:"id"`
	}
	wImpose := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userID+"/restrictions", map[string]any{
		"kind": "deployments_blocked", "reason": "account under review",
	}, tokenAdmin, &restriction)
	if wImpose.Code != http.StatusCreated {
		t.Fatalf("impose restriction: status = %d, want 201, body: %s", wImpose.Code, wImpose.Body.String())
	}

	wCreate := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 5000,
	}, token, nil)
	if wCreate.Code != http.StatusForbidden {
		t.Fatalf("create automation while deployments_blocked: status = %d, want 403, body: %s", wCreate.Code, wCreate.Body.String())
	}

	wLift := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/restrictions/"+restriction.ID+"/lift", nil, tokenAdmin, nil)
	if wLift.Code != http.StatusOK {
		t.Fatalf("lift restriction: status = %d, want 200, body: %s", wLift.Code, wLift.Body.String())
	}

	wCreateAfter := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 5000,
	}, token, nil)
	if wCreateAfter.Code != http.StatusCreated {
		t.Fatalf("create automation after lift: status = %d, want 201, body: %s", wCreateAfter.Code, wCreateAfter.Body.String())
	}
}

func TestManualTradingBlockedRestrictionBlocksBuyNotSell(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "HDFCBANK", 1600)
	tokenAdmin, _ := adminTokenFor(t, r, "restrict-manual-admin-"+uuid.NewString()[:8]+"@example.com")
	token, userID := testutil.RegisterAndLogin(t, r, "restrict-manual-user-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	// Establish a position BEFORE the restriction exists, so the sell test
	// below has something real to reduce.
	wBuy := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "buy", "qty": 10, "order_type": "market",
	}, token, nil)
	if wBuy.Code != http.StatusCreated {
		t.Fatalf("initial buy: status = %d, want 201, body: %s", wBuy.Code, wBuy.Body.String())
	}

	wImpose := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userID+"/restrictions", map[string]any{
		"kind": "manual_trading_blocked", "reason": "suspected policy violation",
	}, tokenAdmin, nil)
	if wImpose.Code != http.StatusCreated {
		t.Fatalf("impose restriction: status = %d, want 201, body: %s", wImpose.Code, wImpose.Body.String())
	}

	wBuyBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "buy", "qty": 1, "order_type": "market",
	}, token, nil)
	if wBuyBlocked.Code != http.StatusForbidden {
		t.Fatalf("buy while manual_trading_blocked: status = %d, want 403, body: %s", wBuyBlocked.Code, wBuyBlocked.Body.String())
	}

	// Reducing risk is never blocked -- see models.UserRestriction's own doc
	// comment.
	wSell := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "sell", "qty": 10, "order_type": "market",
	}, token, nil)
	if wSell.Code != http.StatusCreated {
		t.Fatalf("sell while manual_trading_blocked: status = %d, want 201 (sells must still work), body: %s", wSell.Code, wSell.Body.String())
	}
}

func TestImposeRestrictionRejectsDuplicateActiveKind(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "restrict-dup-admin-"+uuid.NewString()[:8]+"@example.com")
	_, userID := testutil.RegisterAndLogin(t, r, "restrict-dup-user-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	body := map[string]any{"kind": "manual_trading_blocked", "reason": "first"}
	w1 := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userID+"/restrictions", body, tokenAdmin, nil)
	if w1.Code != http.StatusCreated {
		t.Fatalf("first impose: status = %d, want 201, body: %s", w1.Code, w1.Body.String())
	}

	w2 := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userID+"/restrictions",
		map[string]any{"kind": "manual_trading_blocked", "reason": "second"}, tokenAdmin, nil)
	if w2.Code != http.StatusConflict {
		t.Errorf("duplicate active restriction: status = %d, want 409, body: %s", w2.Code, w2.Body.String())
	}
}

func TestLiftRestrictionRejectsAlreadyLifted(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "restrict-relift-admin-"+uuid.NewString()[:8]+"@example.com")
	_, userID := testutil.RegisterAndLogin(t, r, "restrict-relift-user-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var restriction struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userID+"/restrictions",
		map[string]any{"kind": "deployments_blocked", "reason": "test"}, tokenAdmin, &restriction)

	w1 := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/restrictions/"+restriction.ID+"/lift", nil, tokenAdmin, nil)
	if w1.Code != http.StatusOK {
		t.Fatalf("first lift: status = %d, want 200, body: %s", w1.Code, w1.Body.String())
	}

	w2 := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/restrictions/"+restriction.ID+"/lift", nil, tokenAdmin, nil)
	if w2.Code != http.StatusNotFound {
		t.Errorf("second lift: status = %d, want 404 (already lifted)", w2.Code)
	}
}

func TestPerUserHaltOnlyAffectsThatUser(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "halt-user-admin-"+uuid.NewString()[:8]+"@example.com")
	tokenA, userIDA := testutil.RegisterAndLogin(t, r, "halt-user-a-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	tokenB, userIDB := testutil.RegisterAndLogin(t, r, "halt-user-b-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	strategyID := seedRegisteredStrategy(t, db, "registered")

	for _, tok := range []string{tokenA, tokenB} {
		testutil.DepositPaper(t, r, tok, 50000)
	}
	for _, tok := range []string{tokenA, tokenB} {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
			"strategy_id": strategyID.String(), "mode": "paper", "capital": 5000,
		}, tok, nil)
		if w.Code != http.StatusCreated {
			t.Fatalf("seed automation: status = %d, want 201, body: %s", w.Code, w.Body.String())
		}
	}

	wHalt := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userIDA+"/halt", nil, tokenAdmin, nil)
	if wHalt.Code != http.StatusOK {
		t.Fatalf("halt user A: status = %d, want 200, body: %s", wHalt.Code, wHalt.Body.String())
	}

	statusFor := func(token string) string {
		var autos []struct {
			Status string `json:"status"`
		}
		testutil.DoJSON(t, r, http.MethodGet, "/api/automations", nil, token, &autos)
		if len(autos) != 1 {
			t.Fatalf("expected exactly one automation, got %d", len(autos))
		}
		return autos[0].Status
	}

	if got := statusFor(tokenA); got != "paused" {
		t.Errorf("user A's automation status = %q after per-user halt, want paused", got)
	}
	if got := statusFor(tokenB); got != "running" {
		t.Errorf("user B's automation status = %q after halting only user A, want running (unaffected)", got)
	}

	wResume := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+userIDA+"/resume", nil, tokenAdmin, nil)
	if wResume.Code != http.StatusOK {
		t.Fatalf("resume user A: status = %d, want 200, body: %s", wResume.Code, wResume.Body.String())
	}
	if got := statusFor(tokenA); got != "running" {
		t.Errorf("user A's automation status = %q after resume, want running", got)
	}

	_ = userIDB // only used via tokenB's own session above
}

func TestAlertAcknowledgeFlow(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "alert-ack-admin-"+uuid.NewString()[:8]+"@example.com")

	var raised struct {
		ID string `json:"id"`
	}
	wRaise := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/alerts/test", nil, tokenAdmin, &raised)
	if wRaise.Code != http.StatusCreated {
		t.Fatalf("raise test alert: status = %d, want 201, body: %s", wRaise.Code, wRaise.Body.String())
	}

	var unacked []struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/admin/alerts?unacknowledged=true", nil, tokenAdmin, &unacked)
	found := false
	for _, a := range unacked {
		if a.ID == raised.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("newly raised test alert not present in the unacknowledged list")
	}

	wAck := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/alerts/"+raised.ID+"/acknowledge",
		map[string]any{"note": "verified the flow works"}, tokenAdmin, nil)
	if wAck.Code != http.StatusOK {
		t.Fatalf("acknowledge: status = %d, want 200, body: %s", wAck.Code, wAck.Body.String())
	}

	var unackedAfter []struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/admin/alerts?unacknowledged=true", nil, tokenAdmin, &unackedAfter)
	for _, a := range unackedAfter {
		if a.ID == raised.ID {
			t.Fatal("acknowledged alert still appears in the unacknowledged list")
		}
	}

	var all []struct {
		ID               string  `json:"id"`
		AcknowledgedAt   *string `json:"acknowledged_at"`
		AcknowledgedNote string  `json:"acknowledged_note"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/admin/alerts", nil, tokenAdmin, &all)
	var acked *struct {
		ID               string  `json:"id"`
		AcknowledgedAt   *string `json:"acknowledged_at"`
		AcknowledgedNote string  `json:"acknowledged_note"`
	}
	for i := range all {
		if all[i].ID == raised.ID {
			acked = &all[i]
		}
	}
	if acked == nil {
		t.Fatal("acknowledged alert missing from the full alert list")
	}
	if acked.AcknowledgedAt == nil {
		t.Error("acknowledged_at is nil after acknowledging")
	}
	if acked.AcknowledgedNote != "verified the flow works" {
		t.Errorf("acknowledged_note = %q, want the note passed to Acknowledge", acked.AcknowledgedNote)
	}

	// A second acknowledge of the same alert must not silently overwrite who
	// handled it first.
	wAckAgain := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/alerts/"+raised.ID+"/acknowledge", nil, tokenAdmin, nil)
	if wAckAgain.Code != http.StatusNotFound {
		t.Errorf("re-acknowledge: status = %d, want 404 (already acknowledged)", wAckAgain.Code)
	}
}

// TestDrawdownAutoSuspendRaisesAnOpsAlert covers the one automatic OpsAlert
// source wired up alongside the manual test-alert path: a real drawdown
// breach should surface on the admin Alerts tab, not just in the
// high-volume risk_events log every routine decision also writes to. See
// gates.go's CheckAndUpdateSuspension and models.OpsAlert's own doc comment.
func TestDrawdownAutoSuspendRaisesAnOpsAlert(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "drawdown-alert-admin-"+uuid.NewString()[:8]+"@example.com")
	_, userIDStr := testutil.RegisterAndLogin(t, r, "drawdown-alert-user-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		t.Fatalf("failed to parse user id: %v", err)
	}
	strategyID := seedRegisteredStrategy(t, db, "registered")

	const capital = 100000.0
	auto := models.Automation{
		ID: uuid.New(), UserID: userID, StrategyID: strategyID, Mode: "paper",
		Capital: capital, Status: models.AutomationRunning,
	}
	if err := db.Create(&auto).Error; err != nil {
		t.Fatalf("failed to seed automation: %v", err)
	}
	// A single realized loss of 20% of capital -- comfortably past the
	// default 15% auto-suspend threshold used when RiskSetting is zero-value.
	loss := models.Trade{
		ID: uuid.New(), UserID: userID, AutomationID: &auto.ID, Mode: "paper",
		Symbol: "RELIANCE", Side: "sell", Qty: 10, Price: 2000, PnL: -0.20 * capital,
	}
	if err := db.Create(&loss).Error; err != nil {
		t.Fatalf("failed to seed loss trade: %v", err)
	}

	suspended, _ := risk.CheckAndUpdateSuspension(auto, models.RiskSetting{}, nil)
	if !suspended {
		t.Fatal("CheckAndUpdateSuspension did not suspend on a 20% drawdown against a 15% default threshold")
	}

	var alerts []struct {
		Severity string  `json:"severity"`
		Source   string  `json:"source"`
		UserID   *string `json:"user_id"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/admin/alerts?user_id="+userIDStr, nil, tokenAdmin, &alerts)
	if len(alerts) != 1 {
		t.Fatalf("expected exactly one OpsAlert for this user, got %d: %+v", len(alerts), alerts)
	}
	if alerts[0].Severity != "critical" {
		t.Errorf("alert severity = %q, want critical", alerts[0].Severity)
	}
	if alerts[0].Source != "risk_engine" {
		t.Errorf("alert source = %q, want risk_engine", alerts[0].Source)
	}
}

func TestRestrictionAndAlertRoutesRequireAdmin(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, userID := testutil.RegisterAndLogin(t, r, "restrict-noadmin-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	cases := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/admin/users/" + userID + "/restrictions", nil},
		{http.MethodPost, "/api/admin/users/" + userID + "/restrictions", map[string]any{"kind": "deployments_blocked", "reason": "x"}},
		{http.MethodPost, "/api/admin/users/" + userID + "/halt", nil},
		{http.MethodPost, "/api/admin/users/" + userID + "/resume", nil},
		{http.MethodGet, "/api/admin/alerts", nil},
		{http.MethodPost, "/api/admin/alerts/test", nil},
		{http.MethodPost, "/api/admin/backtests/recompute", nil},
	}
	for _, tc := range cases {
		w := testutil.DoJSON(t, r, tc.method, tc.path, tc.body, token, nil)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin: status = %d, want 403", tc.method, tc.path, w.Code)
		}
	}
}

// TestRecomputeBacktestsAcceptsAndReturnsImmediately confirms the admin
// endpoint responds without waiting for an actual sweep to run --
// backtest.TriggerNow() no-ops safely when no Scheduler is running (true in
// this test process, since main.go's scheduler is never started here), so
// this stays fast regardless of how long a real sweep would take.
func TestRecomputeBacktestsAcceptsAndReturnsImmediately(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "backtest-recompute-admin-"+uuid.NewString()[:8]+"@example.com")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/backtests/recompute", nil, tokenAdmin, nil)
	if w.Code != http.StatusAccepted {
		t.Errorf("recompute backtests: status = %d, want 202, body: %s", w.Code, w.Body.String())
	}
}
