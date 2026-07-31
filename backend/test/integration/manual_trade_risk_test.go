package integration

import (
	"net/http"
	"strings"
	"testing"

	"flowtrade/test/testutil"
)

// These tests exist because manual orders bypassing the Risk Engine
// entirely was a real, previously-shipped defect (CLAUDE.md's non-
// negotiable rule -- "every candidate order passes through the Risk
// Engine" -- and the Risk Controls page's own copy both said this was
// already true when it wasn't). risk.ValidateManual now sits in front of
// every manual order; these tests confirm it actually blocks, not just that
// it's wired in.

func TestManualTradeBlockedByKillSwitch(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "RELIANCE", 2500)
	token, _ := testutil.RegisterAndLogin(t, r, "risk-killswitch@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	settings := validRiskSettingsPayload()
	settings["kill_switch"] = true
	wSettings := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", settings, token, nil)
	if wSettings.Code != http.StatusOK {
		t.Fatalf("arming the kill switch: status = %d, want 200, body: %s", wSettings.Code, wSettings.Body.String())
	}

	var resp struct {
		Error string `json:"error"`
		Order struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"order"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "RELIANCE", "side": "buy", "qty": 1, "order_type": "market",
	}, token, &resp)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("manual buy with the kill switch armed: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
	if resp.Order.Status != "rejected" {
		t.Errorf("order.status = %q, want rejected", resp.Order.Status)
	}
	if resp.Error == "" {
		t.Error("no reason given for the rejection -- explainability requires a reason on every rejected order")
	}

	// The rejected order must still be recorded (append-only audit trail --
	// a rejection is not a no-op, it's a fact worth keeping).
	var orders []struct {
		Status string `json:"status"`
		Symbol string `json:"symbol"`
	}
	wList := testutil.DoJSON(t, r, http.MethodGet, "/api/orders", nil, token, &orders)
	if wList.Code != http.StatusOK {
		t.Fatalf("list orders: status = %d, want 200", wList.Code)
	}
	found := false
	for _, o := range orders {
		if o.Symbol == "RELIANCE" && o.Status == "rejected" {
			found = true
		}
	}
	if !found {
		t.Error("the kill-switch-rejected order was not found in the order history")
	}
}

func TestManualTradeBlockedByPositionSizeCap(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "TCS", 3800)
	token, _ := testutil.RegisterAndLogin(t, r, "risk-poscap@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	// A 1% single-position cap on a 1,000,000 paper portfolio permits at
	// most ~Rs.10,000 in one name -- buying 100 shares at Rs.3,800
	// (Rs.380,000) is a massive breach of that, regardless of available cash.
	settings := validRiskSettingsPayload()
	settings["max_position_pct"] = 1.0
	wSettings := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", settings, token, nil)
	if wSettings.Code != http.StatusOK {
		t.Fatalf("setting a 1%% position cap: status = %d, want 200, body: %s", wSettings.Code, wSettings.Body.String())
	}

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "TCS", "side": "buy", "qty": 100, "order_type": "market",
	}, token, &resp)

	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("manual buy exceeding the position-size cap: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
	// Funded well above the notional traded, so a 422 here can only be the
	// position-size cap -- not (as it was before this account was funded)
	// the unrelated "Portfolio has no capital allocated" case, which would
	// have made this test pass without ever exercising max_position_pct at all.
	if !strings.Contains(strings.ToLower(resp.Error), "position") {
		t.Errorf("rejection reason = %q, want it to mention the position-size limit", resp.Error)
	}
}

func TestManualTradeSellSideOnlyBlockedByKillSwitch(t *testing.T) {
	// CLAUDE.md's documented asymmetry: exit/reduce signals pass only the
	// kill switch, everything else (position caps, exposure limits) is
	// increase-only. A sell must not be blocked by, say, a position cap --
	// only the kill switch stops an exit.
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "INFY", 1500)
	token, _ := testutil.RegisterAndLogin(t, r, "risk-sellthrough@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	// Buy first, under permissive settings.
	wBuy := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "INFY", "side": "buy", "qty": 5, "order_type": "market",
	}, token, nil)
	if wBuy.Code != http.StatusCreated {
		t.Fatalf("initial buy: status = %d, want 201, body: %s", wBuy.Code, wBuy.Body.String())
	}

	// Now tighten the position cap far below what's already held -- an
	// increase would be blocked, but selling out must still work.
	settings := validRiskSettingsPayload()
	settings["max_position_pct"] = 0.01
	testutil.DoJSON(t, r, http.MethodPost, "/api/risk", settings, token, nil)

	wSell := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "INFY", "side": "sell", "qty": 5, "order_type": "market",
	}, token, nil)
	if wSell.Code != http.StatusCreated {
		t.Errorf("sell (exit) with a tight position cap in place: status = %d, want 201 -- exposure caps must not block an exit, body: %s",
			wSell.Code, wSell.Body.String())
	}
}
