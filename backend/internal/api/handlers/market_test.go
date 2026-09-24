package handlers

import (
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/testdb"
)

func requireMarketTestDB(t *testing.T) {
	t.Helper()
	db := testdb.RequireDB(t, "handlers_market")
	database.DB = db
}

// TestFuturesQuoteFromStoreReturnsRealPrice is the regression for the
// 2026-09-24 bug: GetQuote/GetQuotes routed every symbol through
// livemarket.Svc, whose synthetic fallback only knows equity SymbolMap
// tickers (marketdata.PriceAtAny) and so always returned an all-zero quote
// for a "-FUT" ticker -- a held futures position's Value/P&L on the paper
// trading page stayed stuck at zero forever, no matter how much real
// continuous-series data was already on file for it. futuresQuoteFromStore
// must read that real data instead.
func TestFuturesQuoteFromStoreReturnsRealPrice(t *testing.T) {
	requireMarketTestDB(t)
	const ticker = "TESTSTOCK-FUT"
	ts := time.Date(2026, 9, 22, 3, 45, 0, 0, time.UTC)
	prevTS := ts.Add(-24 * time.Hour)
	err := marketfeed.StoreBars(ticker, "1day", "test", []livemarket.Candle{
		{Time: prevTS, Open: 100, High: 102, Low: 99, Close: 100, Volume: 1000},
		{Time: ts, Open: 100, High: 112, Low: 99, Close: 110, Volume: 2000},
	})
	if err != nil {
		t.Fatalf("failed to seed futures bars: %v", err)
	}

	quote, ok := futuresQuoteFromStore(ticker)
	if !ok {
		t.Fatalf("futuresQuoteFromStore(%q) returned ok=false, want a real quote from the seeded bars", ticker)
	}
	if quote.Price == 0 {
		t.Fatal("Price is zero -- this is exactly the bug: a real futures quote must never come back as zero")
	}
	if quote.Price != 110 {
		t.Errorf("Price = %v, want 110 (the latest stored close)", quote.Price)
	}
	if quote.PreviousClose != 100 {
		t.Errorf("PreviousClose = %v, want 100 (the prior stored close)", quote.PreviousClose)
	}
	if quote.Source != "eod" {
		t.Errorf(`Source = %q, want "eod" -- real but not intraday-fresh; must never claim "live" or fall back to "synthetic"`, quote.Source)
	}
}

func TestFuturesQuoteFromStoreReportsMissingSymbol(t *testing.T) {
	requireMarketTestDB(t)
	if _, ok := futuresQuoteFromStore("NOSUCHSYMBOL-FUT"); ok {
		t.Fatal("expected ok=false for a futures ticker with no stored bars")
	}
}
