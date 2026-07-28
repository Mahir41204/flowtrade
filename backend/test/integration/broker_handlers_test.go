package integration

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"ruleforge/internal/broker"
	"ruleforge/internal/models"
	"ruleforge/test/testutil"

	"github.com/google/uuid"
)

// TestGetAccountSurfacesBrokerErrors is the regression test for a real
// defect: GetAccount used to return trading_configured=true with an EMPTY
// positions array whenever the broker call itself failed -- indistinguishable
// from "you genuinely hold nothing" (see accountResponse's own doc comment).
func TestGetAccountSurfacesBrokerErrors(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code, positionsErr: errors.New("upstream timeout")}
	broker.Register(fake)

	token, userIDStr := testutil.RegisterAndLogin(t, r, "getaccount-"+code+"@example.com", "correct-horse-battery-staple")
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		t.Fatalf("failed to parse user id: %v", err)
	}

	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("failed to seed broker connection: %v", err)
	}
	expiry := time.Now().Add(time.Hour)
	if err := db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	}).Error; err != nil {
		t.Fatalf("failed to seed broker credential: %v", err)
	}

	var resp struct {
		TradingConfigured bool              `json:"trading_configured"`
		Positions         []map[string]any  `json:"positions"`
		Errors            map[string]string `json:"errors"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/brokers/"+conn.ID.String()+"/account", nil, token, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("GetAccount: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if !resp.TradingConfigured {
		t.Error("trading_configured = false, want true (the connection itself is fine; only one call failed)")
	}
	if len(resp.Positions) != 0 {
		t.Errorf("positions = %v, want empty (nothing was actually returned)", resp.Positions)
	}
	if resp.Errors["positions"] == "" {
		t.Error("errors.positions is empty -- a failed Positions() call must be reported, not silently read as \"holds nothing\"")
	}
}

func TestDeleteBrokerBlockedByRunningAutomation(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	code := "test_broker_" + uuid.NewString()[:8]
	broker.Register(&fakeReconcileBroker{code: code})

	token, userIDStr := testutil.RegisterAndLogin(t, r, "deleteblock-"+code+"@example.com", "correct-horse-battery-staple")
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		t.Fatalf("failed to parse user id: %v", err)
	}

	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("failed to seed broker connection: %v", err)
	}

	var strategies []struct{ ID string }
	wStrat := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies", nil, token, &strategies)
	if wStrat.Code != http.StatusOK || len(strategies) == 0 {
		t.Fatalf("expected at least one seeded strategy, status=%d body=%s", wStrat.Code, wStrat.Body.String())
	}
	strategyID, err := uuid.Parse(strategies[0].ID)
	if err != nil {
		t.Fatalf("failed to parse strategy id: %v", err)
	}

	automation := models.Automation{
		ID: uuid.New(), UserID: userID, StrategyID: strategyID, BrokerConnectionID: &conn.ID,
		Mode: "live", Capital: 100000, Status: "running",
	}
	if err := db.Create(&automation).Error; err != nil {
		t.Fatalf("failed to seed automation: %v", err)
	}

	w := testutil.DoJSON(t, r, http.MethodDelete, "/api/brokers/"+conn.ID.String(), nil, token, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("delete a broker connection with a running automation attached: status = %d, want 409, body: %s", w.Code, w.Body.String())
	}

	// The connection must still exist -- refused, not silently ignored.
	var stillThere models.BrokerConnection
	if err := db.First(&stillThere, "id = ?", conn.ID).Error; err != nil {
		t.Errorf("broker connection was deleted despite the 409 response: %v", err)
	}

	// Stopping the automation first must allow the delete to proceed --
	// "paused" is still in the blocking set (a paused automation is still
	// expected to resume), only "stopped" (terminal) is not.
	db.Model(&automation).Update("status", "stopped")
	wRetry := testutil.DoJSON(t, r, http.MethodDelete, "/api/brokers/"+conn.ID.String(), nil, token, nil)
	if wRetry.Code != http.StatusOK {
		t.Errorf("delete after stopping the automation: status = %d, want 200, body: %s", wRetry.Code, wRetry.Body.String())
	}
}
