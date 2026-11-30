package upstox

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"flowtrade/internal/broker"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestPlaceOrderUsesV3AndTracksSingleOrderID(t *testing.T) {
	var gotPath string
	var gotBody string
	client := New(Config{ClientID: "client", ClientSecret: "secret"})
	client.instrumentsBy["RELIANCE"] = "NSE_EQ|INE002A01018"
	client.instrumentsAt = time.Now()
	client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotPath = req.URL.Path
		body, _ := io.ReadAll(req.Body)
		gotBody = string(body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"status":"success","data":{"order_ids":["UP-1"]}}`)),
			Header:     make(http.Header),
		}, nil
	})

	result, err := client.PlaceOrder(context.Background(), broker.Session{Token: "token"}, broker.OrderRequest{
		Symbol: "RELIANCE", Side: "buy", Qty: 5, OrderType: "market", Product: "DELIVERY",
	})
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}
	if gotPath != "/v3/order/place" || result.BrokerOrderID != "UP-1" || result.Status != "submitted" {
		t.Fatalf("path=%q result=%+v", gotPath, result)
	}
	for _, field := range []string{`"slice":false`, `"market_protection":-1`, `"product":"D"`} {
		if !strings.Contains(gotBody, field) {
			t.Errorf("request body %s missing required/safe field %s", gotBody, field)
		}
	}
}

func TestPlaceOrderRefusesStopLimitWithoutLimitPrice(t *testing.T) {
	client := New(Config{ClientID: "client", ClientSecret: "secret"})
	client.instrumentsBy["RELIANCE"] = "NSE_EQ|INE002A01018"
	client.instrumentsAt = time.Now()
	client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected HTTP request for incomplete stop: %s", req.URL)
		return nil, nil
	})
	_, err := client.PlaceOrder(context.Background(), broker.Session{Token: "token"}, broker.OrderRequest{
		Symbol: "RELIANCE", Side: "sell", Qty: 5, OrderType: "stop", TriggerPrice: 95,
	})
	if err == nil || !strings.Contains(err.Error(), "both a positive limit price and trigger price") {
		t.Fatalf("PlaceOrder error = %v, want incomplete stop-limit rejection", err)
	}
}

func TestCancelOrderUsesV3(t *testing.T) {
	var gotPath string
	client := New(Config{ClientID: "client", ClientSecret: "secret"})
	client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotPath = req.URL.Path
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"status":"success","data":{"order_id":"UP-1"}}`)),
			Header:     make(http.Header),
		}, nil
	})
	if err := client.CancelOrder(context.Background(), broker.Session{Token: "token"}, "UP-1"); err != nil {
		t.Fatalf("CancelOrder: %v", err)
	}
	if gotPath != "/v3/order/cancel" {
		t.Fatalf("CancelOrder path = %q, want /v3/order/cancel", gotPath)
	}
}

func TestOrderBookParsesTotalAndFilledQuantities(t *testing.T) {
	client := New(Config{ClientID: "client", ClientSecret: "secret"})
	client.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v2/order/retrieve-all" {
			t.Fatalf("OrderBook path = %q, want /v2/order/retrieve-all", req.URL.Path)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`[{"order_id":"UP-STOP-1","status":"open","quantity":6,"filled_quantity":2}]`)),
			Header:     make(http.Header),
		}, nil
	})

	orders, err := client.OrderBook(context.Background(), broker.Session{Token: "token"})
	if err != nil {
		t.Fatalf("OrderBook: %v", err)
	}
	if len(orders) != 1 || orders[0].OrderQty != 6 || orders[0].FilledQty != 2 {
		t.Fatalf("OrderBook = %+v, want total qty 6 and filled qty 2", orders)
	}
}
