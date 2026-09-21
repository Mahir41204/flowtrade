package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

func TestWatchlistAddListRemove(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "watchlist-basic@example.com", "correct-horse-battery-staple")

	var added struct {
		ID     string `json:"id"`
		Symbol string `json:"symbol"`
	}
	wAdd := testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{
		"symbol": "reliance", // lowercase on purpose -- handler should normalize
		"notes":  "long-term hold",
	}, token, &added)
	if wAdd.Code != http.StatusCreated {
		t.Fatalf("add: status = %d, want 201, body: %s", wAdd.Code, wAdd.Body.String())
	}
	if added.Symbol != "RELIANCE" {
		t.Errorf("stored symbol = %q, want normalized \"RELIANCE\"", added.Symbol)
	}

	var list []struct {
		Symbol string `json:"symbol"`
		Name   string `json:"name"`
		Sector string `json:"sector"`
		Notes  string `json:"notes"`
	}
	wList := testutil.DoJSON(t, r, http.MethodGet, "/api/watchlist", nil, token, &list)
	if wList.Code != http.StatusOK {
		t.Fatalf("list: status = %d, want 200", wList.Code)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 watchlist item, got %d", len(list))
	}
	if list[0].Name == "" || list[0].Sector == "" {
		t.Errorf("expected symbol metadata (name/sector) to be enriched server-side, got: %+v", list[0])
	}
	if list[0].Notes != "long-term hold" {
		t.Errorf("notes = %q, want \"long-term hold\"", list[0].Notes)
	}

	wRemove := testutil.DoJSON(t, r, http.MethodDelete, "/api/watchlist/RELIANCE", nil, token, nil)
	if wRemove.Code != http.StatusOK {
		t.Fatalf("remove: status = %d, want 200", wRemove.Code)
	}

	var listAfter []struct{ Symbol string }
	testutil.DoJSON(t, r, http.MethodGet, "/api/watchlist", nil, token, &listAfter)
	if len(listAfter) != 0 {
		t.Errorf("expected an empty watchlist after removal, got %d items", len(listAfter))
	}
}

// TestWatchlistAcceptsFuturesSymbolForAdmin is the regression for a real bug:
// Add used to check the symbol against marketdata.SymbolMap alone, which
// never contains a "-FUT" ticker by design (see FUTUnderlyings' own doc
// comment) -- so a futures symbol was rejected outright and never reached
// the frontend's "Add a symbol" list either. An admin always passes the
// visibility gate (see futuresVisibleTo), so this doesn't depend on the
// phase2.single_stock_futures flag's current state.
func TestWatchlistAcceptsFuturesSymbolForAdmin(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := adminTokenFor(t, r, "watchlist-futures-"+uuid.NewString()[:8]+"@example.com")

	var added struct {
		Symbol string `json:"symbol"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{
		"symbol": "reliance-fut", // lowercase on purpose -- handler should normalize
	}, token, &added)
	if w.Code != http.StatusCreated {
		t.Fatalf("add RELIANCE-FUT as admin: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
	if added.Symbol != "RELIANCE-FUT" {
		t.Errorf("stored symbol = %q, want normalized \"RELIANCE-FUT\"", added.Symbol)
	}

	var list []struct {
		Symbol string `json:"symbol"`
		Name   string `json:"name"`
		Sector string `json:"sector"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/watchlist", nil, token, &list)
	if len(list) != 1 || list[0].Name == "" || list[0].Sector == "" {
		t.Errorf("expected the futures entry enriched with name/sector from FUTSymbolMap, got: %+v", list)
	}
}

func TestWatchlistRejectsUnknownSymbol(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "watchlist-badsymbol@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{
		"symbol": "NOT_A_REAL_TICKER",
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unknown symbol", w.Code)
	}
}

func TestWatchlistRejectsDuplicateSymbol(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "watchlist-dup@example.com", "correct-horse-battery-staple")

	testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{"symbol": "TCS"}, token, nil)
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{"symbol": "TCS"}, token, nil)
	if w.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409 for a duplicate watchlist entry", w.Code)
	}
}

func TestWatchlistIsIsolatedPerUser(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenA, _ := testutil.RegisterAndLogin(t, r, "watchlist-iso-a@example.com", "correct-horse-battery-staple")
	tokenB, _ := testutil.RegisterAndLogin(t, r, "watchlist-iso-b@example.com", "correct-horse-battery-staple")

	testutil.DoJSON(t, r, http.MethodPost, "/api/watchlist", map[string]string{"symbol": "INFY"}, tokenA, nil)

	var listB []struct{ Symbol string }
	testutil.DoJSON(t, r, http.MethodGet, "/api/watchlist", nil, tokenB, &listB)
	if len(listB) != 0 {
		t.Fatal("user B sees user A's watchlist item -- IDOR on GET /api/watchlist")
	}

	// B removing A's symbol (which B doesn't have) must not error and must
	// not affect A's watchlist.
	wRemove := testutil.DoJSON(t, r, http.MethodDelete, "/api/watchlist/INFY", nil, tokenB, nil)
	if wRemove.Code != http.StatusOK {
		t.Errorf("remove as B: status = %d, want 200 (no-op)", wRemove.Code)
	}
	var listA []struct{ Symbol string }
	testutil.DoJSON(t, r, http.MethodGet, "/api/watchlist", nil, tokenA, &listA)
	if len(listA) != 1 {
		t.Error("user A's watchlist item was affected by user B's delete request -- IDOR on DELETE /api/watchlist/:symbol")
	}
}

func TestMarketQuoteFallsBackToSyntheticWithoutAPIKey(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "market-quote@example.com", "correct-horse-battery-staple")

	var quote struct {
		Symbol string  `json:"symbol"`
		Price  float64 `json:"price"`
		Source string  `json:"source"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/market/quote?symbol=RELIANCE", nil, token, &quote)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if quote.Source != "synthetic" {
		t.Errorf("Source = %q, want \"synthetic\" (no TEST env has a real Twelve Data key)", quote.Source)
	}
	if quote.Price <= 0 {
		t.Errorf("Price = %v, want > 0", quote.Price)
	}
}

func TestMarketQuoteRejectsUnknownSymbol(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "market-badsymbol@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/market/quote?symbol=NOT_REAL", nil, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestMarketQuotesBatch(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "market-batch@example.com", "correct-horse-battery-staple")

	var quotes map[string]struct {
		Price  float64 `json:"price"`
		Source string  `json:"source"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/market/quotes?symbols=RELIANCE,TCS,NOT_REAL", nil, token, &quotes)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if len(quotes) != 2 {
		t.Errorf("expected 2 valid quotes (invalid symbol silently dropped), got %d: %+v", len(quotes), quotes)
	}
	if _, ok := quotes["RELIANCE"]; !ok {
		t.Error("expected a RELIANCE quote in the batch response")
	}
}

func TestMarketCandles(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "market-candles@example.com", "correct-horse-battery-staple")

	var candles []struct {
		Close float64 `json:"close"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/market/candles?symbol=RELIANCE&interval=1min&outputsize=15", nil, token, &candles)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if len(candles) == 0 {
		t.Error("expected at least one candle back")
	}
}

func TestMarketCandlesRejectsUnsupportedInterval(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "market-badinterval@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/market/candles?symbol=RELIANCE&interval=3min", nil, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unsupported interval", w.Code)
	}
}
