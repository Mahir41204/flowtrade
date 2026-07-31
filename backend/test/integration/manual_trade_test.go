package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"
)

func TestRegisterSeedsStarterPortfolios(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "portfolios-seed@example.com", "correct-horse-battery-staple")

	var portfolios []struct {
		Mode        string  `json:"mode"`
		Cash        float64 `json:"cash"`
		EquityValue float64 `json:"equity_value"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/portfolios", nil, token, &portfolios)
	if w.Code != http.StatusOK {
		t.Fatalf("list portfolios: status = %d, want 200", w.Code)
	}
	if len(portfolios) != 2 {
		t.Fatalf("expected 2 starter portfolios (paper + live_sim), got %d: %+v", len(portfolios), portfolios)
	}

	byMode := map[string]float64{}
	for _, p := range portfolios {
		byMode[p.Mode] = p.Cash
	}
	// Both start at zero -- no fabricated demo balance, a deliberate product
	// choice (see handlers.AuthHandler.Register's starterPortfolios). Funding
	// a fresh account happens through POST /api/portfolios/:mode/deposit
	// instead, which the rest of this test exercises.
	if byMode["paper"] != 0 {
		t.Errorf("paper portfolio cash = %v, want 0 (no pre-loaded demo balance)", byMode["paper"])
	}
	if byMode["live_sim"] != 0 {
		t.Errorf("live_sim portfolio cash = %v, want 0 (no pre-loaded demo balance)", byMode["live_sim"])
	}

	var deposited struct {
		Cash float64 `json:"cash"`
	}
	wDep := testutil.DoJSON(t, r, http.MethodPost, "/api/portfolios/paper/deposit", map[string]any{
		"amount": 250000,
	}, token, &deposited)
	if wDep.Code != http.StatusOK {
		t.Fatalf("deposit: status = %d, want 200, body: %s", wDep.Code, wDep.Body.String())
	}
	if deposited.Cash != 250000 {
		t.Errorf("paper cash after deposit = %v, want 250000", deposited.Cash)
	}

	// "live" is refused outright -- that book's cash comes from the
	// connected broker, never from this endpoint. See ledger.Deposit.
	wLive := testutil.DoJSON(t, r, http.MethodPost, "/api/portfolios/live/deposit", map[string]any{
		"amount": 1000,
	}, token, nil)
	if wLive.Code != http.StatusBadRequest {
		t.Errorf("deposit into live: status = %d, want 400", wLive.Code)
	}
}

func TestManualTradeBuyThenSell(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "RELIANCE", 2500)
	token, _ := testutil.RegisterAndLogin(t, r, "manual-trade@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	var buyResp struct {
		Order struct {
			Status string `json:"status"`
		} `json:"order"`
		Trade struct {
			Side string  `json:"side"`
			Qty  float64 `json:"qty"`
		} `json:"trade"`
		Portfolio struct {
			Cash float64 `json:"cash"`
		} `json:"portfolio"`
	}
	wBuy := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "RELIANCE", "side": "buy", "qty": 10, "order_type": "market",
	}, token, &buyResp)
	if wBuy.Code != http.StatusCreated {
		t.Fatalf("buy: status = %d, want 201, body: %s", wBuy.Code, wBuy.Body.String())
	}
	if buyResp.Order.Status != "filled" {
		t.Fatalf("buy order status = %q, want filled", buyResp.Order.Status)
	}
	if buyResp.Portfolio.Cash >= 1000000 {
		t.Errorf("portfolio cash after buy = %v, want less than the starting 1,000,000", buyResp.Portfolio.Cash)
	}

	var positions []struct {
		Symbol string  `json:"symbol"`
		Qty    float64 `json:"qty"`
	}
	wPos := testutil.DoJSON(t, r, http.MethodGet, "/api/positions", nil, token, &positions)
	if wPos.Code != http.StatusOK {
		t.Fatalf("list positions: status = %d, want 200", wPos.Code)
	}
	if len(positions) != 1 || positions[0].Symbol != "RELIANCE" || positions[0].Qty != 10 {
		t.Fatalf("expected exactly one 10-qty RELIANCE position, got: %+v", positions)
	}

	// Sell it all back.
	var sellResp struct {
		Order struct {
			Status string `json:"status"`
		} `json:"order"`
	}
	wSell := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "RELIANCE", "side": "sell", "qty": 10, "order_type": "market",
	}, token, &sellResp)
	if wSell.Code != http.StatusCreated {
		t.Fatalf("sell: status = %d, want 201, body: %s", wSell.Code, wSell.Body.String())
	}
	if sellResp.Order.Status != "filled" {
		t.Fatalf("sell order status = %q, want filled", sellResp.Order.Status)
	}

	var positionsAfter []struct{ Symbol string }
	wPosAfter := testutil.DoJSON(t, r, http.MethodGet, "/api/positions", nil, token, &positionsAfter)
	if wPosAfter.Code != http.StatusOK {
		t.Fatalf("list positions after sell: status = %d, want 200", wPosAfter.Code)
	}
	if len(positionsAfter) != 0 {
		t.Errorf("expected the position to be fully closed out, got: %+v", positionsAfter)
	}
}

func TestManualTradeRejectsSellingUnheldPosition(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "TCS", 3800)
	token, _ := testutil.RegisterAndLogin(t, r, "manual-trade-oversell@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "TCS", "side": "sell", "qty": 5, "order_type": "market",
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422 when selling a position that isn't held", w.Code)
	}
}

func TestManualTradeRejectsInsufficientCash(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "MARUTI", 11000)
	token, _ := testutil.RegisterAndLogin(t, r, "manual-trade-poor@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	// 100,000 shares at Rs.11,000 vastly exceeds the 1,000,000 just deposited.
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "MARUTI", "side": "buy", "qty": 100000, "order_type": "market",
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422 for a buy that exceeds available cash", w.Code)
	}
}

func TestManualTradeRejectsUnknownSymbol(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "manual-trade-badsymbol@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "NOT_A_REAL_SYMBOL", "side": "buy", "qty": 1, "order_type": "market",
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unknown symbol", w.Code)
	}
}

func TestManualTradeRejectsInvalidSide(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "manual-trade-badside@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "TCS", "side": "short", "qty": 1, "order_type": "market",
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an invalid side value", w.Code)
	}
}

func TestManualTradeIsIsolatedPerUser(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "INFY", 1500)
	tokenA, _ := testutil.RegisterAndLogin(t, r, "manual-trade-iso-a@example.com", "correct-horse-battery-staple")
	tokenB, _ := testutil.RegisterAndLogin(t, r, "manual-trade-iso-b@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, tokenA, 1000000)

	wBuy := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "INFY", "side": "buy", "qty": 5, "order_type": "market",
	}, tokenA, nil)
	if wBuy.Code != http.StatusCreated {
		t.Fatalf("user A buy: status = %d, want 201, body: %s", wBuy.Code, wBuy.Body.String())
	}

	var positionsB []struct{ Symbol string }
	wPosB := testutil.DoJSON(t, r, http.MethodGet, "/api/positions", nil, tokenB, &positionsB)
	if wPosB.Code != http.StatusOK {
		t.Fatalf("list positions as B: status = %d, want 200", wPosB.Code)
	}
	if len(positionsB) != 0 {
		t.Fatal("user B sees user A's manual-trade position -- IDOR on POST /api/trades/manual")
	}
}
