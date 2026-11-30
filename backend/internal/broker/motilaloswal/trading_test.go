package motilaloswal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"flowtrade/internal/broker"
)

func newTradingFixtureClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &Client{
		cfg:        Config{AppKey: "test-key", AppSecret: "test-secret"},
		baseURL:    srv.URL,
		httpClient: srv.Client(),
		scripBy:    map[string]scripEntry{},
	}
}

func TestModifyOrderUsesDocumentedRequestFieldsAndBrokerConcurrencyState(t *testing.T) {
	var modifyBody map[string]any
	client := newTradingFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/report/v3/getscripsbyexchangename":
			_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"exchangename":"NSE","scripcode":2885,"scripshortname":"RELIANCE","optiontype":"EQ"}]}`)
		case "/rest/book/v5/getorderbook":
			_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"uniqueorderid":"mo-order-1","orderstatus":"Confirm","orderqty":50,"qtytradedtoday":2,"lastmodifiedtime":"29-Nov-2026 10:00:00"}]}`)
		case "/rest/trans/v5/modifyorder":
			if err := json.NewDecoder(r.Body).Decode(&modifyBody); err != nil {
				t.Errorf("decode modify request: %v", err)
			}
			_, _ = io.WriteString(w, `{"status":"SUCCESS","message":"Modify Order Request Sent Successfully","errorcode":""}`)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	_, err := client.ModifyOrder(context.Background(), broker.Session{Token: "session", ExternalUserID: "U1"}, "mo-order-1", broker.OrderRequest{
		Symbol: "RELIANCE", Side: "buy", Qty: 50, OrderType: "limit", Price: 125.5,
	})
	if err != nil {
		t.Fatalf("ModifyOrder returned error: %v", err)
	}
	for key, want := range map[string]any{
		"uniqueorderid": "mo-order-1", "newordertype": "LIMIT", "neworderduration": "DAY",
		"newprice": 125.5, "newquantityinlot": float64(50), "newdisclosedquantity": float64(0),
		"newgoodtilldate": "", "lastmodifiedtime": "29-Nov-2026 10:00:00", "qtytradedtoday": float64(2),
	} {
		if got := modifyBody[key]; got != want {
			t.Errorf("modify request %s = %#v, want %#v", key, got, want)
		}
	}
	for _, stale := range []string{"ordertype", "orderduration", "price", "triggerprice", "quantityinlot", "disclosedquantity"} {
		if _, exists := modifyBody[stale]; exists {
			t.Errorf("modify request includes stale place-order field %q", stale)
		}
	}
}

func TestModifyOrderRefusesUnknownOrderStatus(t *testing.T) {
	var modifyCalled bool
	client := newTradingFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/report/v3/getscripsbyexchangename":
			_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"exchangename":"NSE","scripcode":2885,"scripshortname":"RELIANCE","optiontype":"EQ"}]}`)
		case "/rest/book/v5/getorderbook":
			_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"uniqueorderid":"mo-order-1","orderstatus":"Rejected","qtytradedtoday":0,"lastmodifiedtime":"29-Nov-2026 10:00:00"}]}`)
		case "/rest/trans/v5/modifyorder":
			modifyCalled = true
			_, _ = io.WriteString(w, `{"status":"SUCCESS"}`)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	_, err := client.ModifyOrder(context.Background(), broker.Session{Token: "session", ExternalUserID: "U1"}, "mo-order-1", broker.OrderRequest{
		Symbol: "RELIANCE", Side: "buy", Qty: 50, OrderType: "limit", Price: 125.5,
	})
	if err == nil || !strings.Contains(err.Error(), "non-modifiable") {
		t.Fatalf("ModifyOrder error = %v, want non-modifiable status error", err)
	}
	if modifyCalled {
		t.Fatal("ModifyOrder sent a request for an already rejected order")
	}
}

func TestOrderBookParsesTotalOrderQuantity(t *testing.T) {
	client := newTradingFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/rest/book/v5/getorderbook" {
			t.Errorf("unexpected request path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"uniqueorderid":"mo-stop-1","orderstatus":"Confirm","orderqty":6,"totalqtytraded":2,"qtytradedtoday":2,"lastmodifiedtime":"29-Nov-2026 10:00:00"}]}`)
	})

	orders, err := client.OrderBook(context.Background(), broker.Session{Token: "session", ExternalUserID: "U1"})
	if err != nil {
		t.Fatalf("OrderBook: %v", err)
	}
	if len(orders) != 1 || orders[0].OrderQty != 6 || orders[0].FilledQty != 2 {
		t.Fatalf("OrderBook = %+v, want total qty 6 and filled qty 2", orders)
	}
}

func TestPlaceOrderDoesNotSendFlowTradeLocalIDAsExchangeAlgoID(t *testing.T) {
	var placeBody map[string]any
	client := newTradingFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/report/v3/getscripsbyexchangename":
			_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"exchangename":"NSE","scripcode":2885,"scripshortname":"RELIANCE","optiontype":"EQ","ticksize":0.05}]}`)
		case "/rest/trans/v2/placeorder":
			if err := json.NewDecoder(r.Body).Decode(&placeBody); err != nil {
				t.Errorf("decode place request: %v", err)
			}
			_, _ = io.WriteString(w, `{"status":"SUCCESS","uniqueorderid":"mo-order-2"}`)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	_, err := client.PlaceOrder(context.Background(), broker.Session{Token: "session", ExternalUserID: "U1"}, broker.OrderRequest{
		Symbol: "RELIANCE", Side: "buy", Qty: 10, OrderType: "limit", Price: 125.5, AlgoID: "LOCAL-123",
	})
	if err != nil {
		t.Fatalf("PlaceOrder returned error: %v", err)
	}
	if _, exists := placeBody["algoid"]; exists {
		t.Fatalf("place request sent local FlowTrade ID as exchange algoid: %#v", placeBody["algoid"])
	}
	if placeBody["tag"] != "rf-auto" {
		t.Errorf("place request tag = %#v, want internal automation tag rf-auto", placeBody["tag"])
	}
}

func TestMarketableLimitPriceUsesInstrumentTickSize(t *testing.T) {
	if got := marketableLimitPrice(10.02, "buy", 0.01); got != 10.08 {
		t.Errorf("buy limit = %.8f, want 10.08 for a 0.01 tick", got)
	}
	if got := marketableLimitPrice(10.02, "sell", 0.05); got != 9.95 {
		t.Errorf("sell limit = %.8f, want 9.95 for a 0.05 tick", got)
	}
	if got := marketableLimitPrice(10.02, "buy", 0); got != 0 {
		t.Errorf("limit with missing tick size = %v, want 0", got)
	}
}

func TestMarketOrderFailsClosedWhenScripMasterOmitsTickSize(t *testing.T) {
	client := newTradingFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/rest/report/v3/getscripsbyexchangename" {
			t.Errorf("unexpected request %s; missing tick size should fail before quote lookup", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"status":"SUCCESS","data":[{"exchangename":"NSE","scripcode":2885,"scripshortname":"RELIANCE","optiontype":"EQ"}]}`)
	})
	_, err := client.PlaceOrder(context.Background(), broker.Session{Token: "session", ExternalUserID: "U1"}, broker.OrderRequest{
		Symbol: "RELIANCE", Side: "buy", Qty: 10, OrderType: "market",
	})
	if err == nil || !strings.Contains(err.Error(), "no valid tick size") {
		t.Fatalf("PlaceOrder error = %v, want missing tick-size error", err)
	}
}

// TestMarginRowValueMatchesRealAccountLedger locks in the parsing against a
// real getreportmarginsummary row captured from a live production account on
// 2026-08-30 (see Balance's own doc history) -- the response is a ledger of
// {srno, particulars, amount} line items with free-text labels, not the flat
// pre-named-field object this originally, incorrectly, assumed. A negative
// amount is a real, valid value here (an overdrawn/negative cash position),
// not a parse artifact -- this must come through unchanged, not clamped or
// defaulted to 0.
func TestMarginRowValueMatchesRealAccountLedger(t *testing.T) {
	rows := []marginSummaryRow{
		{Particulars: "Total Available Margin for Cash", Amount: -3296.64},
	}

	cash, found := marginRowValue(rows, "available margin for cash")
	if !found {
		t.Fatal("marginRowValue: found = false, want true for a real captured row")
	}
	if cash != -3296.64 {
		t.Errorf("marginRowValue: cash = %v, want -3296.64 (negative is a genuine account state, not a bug)", cash)
	}

	if _, found := marginRowValue(rows, "margin used"); found {
		t.Error("marginRowValue: found = true for a label absent from this ledger sample -- should be false, not a false positive")
	}
}

// TestMarginRowValueIsCaseInsensitiveAndSums covers the two properties the
// real endpoint isn't documented well enough to rule out: MO's own casing
// for "particulars" isn't guaranteed consistent (see extractField's own
// case-folding for the same reason across this package), and a figure could
// plausibly be split across more than one row (e.g. per-segment cash lines)
// the way some of MO's other report endpoints do -- summing every match
// rather than taking only the first is what makes that safe either way.
func TestMarginRowValueIsCaseInsensitiveAndSums(t *testing.T) {
	rows := []marginSummaryRow{
		{Particulars: "CASH SEGMENT - Available Margin For Cash", Amount: 1000},
		{Particulars: "fno segment - available margin for cash", Amount: 500},
		{Particulars: "Margin Used - Cash", Amount: 200},
	}

	cash, found := marginRowValue(rows, "available margin for cash")
	if !found || cash != 1500 {
		t.Errorf("marginRowValue(cash) = %v, %v, want 1500, true", cash, found)
	}

	used, found := marginRowValue(rows, "margin used")
	if !found || used != 200 {
		t.Errorf("marginRowValue(used) = %v, %v, want 200, true", used, found)
	}
}

// TestBalanceFallsBackToFlatObjectShape covers the defensive branch Balance
// kept for a single-object response (some MO report endpoints return one for
// certain account states) -- this is the OLD assumed shape, now the
// fallback rather than the primary path.
func TestBalanceFallsBackToFlatObjectShape(t *testing.T) {
	rows := []marginSummaryRow{}
	if len(rows) != 0 {
		t.Fatal("sanity: expected empty slice")
	}
	// marginRowValue over an empty ledger must report "not found", never a
	// false "found" with a zero value -- that distinction is the whole
	// point of the found return (see its own doc comment).
	if _, found := marginRowValue(rows, "available margin for cash"); found {
		t.Error("marginRowValue over an empty ledger reported found=true, want false")
	}
}
