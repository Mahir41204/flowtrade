package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
)

func futCandleSeries(closePrice float64, n int, newest time.Time) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, n)
	for i := n - 1; i >= 0; i-- {
		ts := newest.AddDate(0, 0, -i)
		out = append(out, marketdata.Candle{
			Ts: ts.UnixMilli(), Open: closePrice, High: closePrice, Low: closePrice, Close: closePrice,
		})
	}
	return out
}

func TestCheckFuturesDataGateClosedWithoutBars(t *testing.T) {
	ok, reason := checkFuturesDataGate(map[string][]marketdata.Candle{}, time.Now())
	if ok {
		t.Fatal("gate should be closed with no futures bars")
	}
	if reason == "" {
		t.Error("a closed gate must carry a reason")
	}
}

func TestCheckFuturesDataGateOpensWhenMostAreFresh(t *testing.T) {
	if len(marketdata.FUTSymbols) == 0 {
		t.Skip("no futures catalogued")
	}
	now := time.Now()
	fut := make(map[string][]marketdata.Candle, len(marketdata.FUTSymbols))
	// Give every catalogued future a fresh, sufficiently-long series.
	for _, s := range marketdata.FUTSymbols {
		fut[s.Ticker] = futCandleSeries(1000, minCandlesForSignal+5, now.AddDate(0, 0, -1))
	}
	if ok, reason := checkFuturesDataGate(fut, now); !ok {
		t.Fatalf("gate should be open when every future has a fresh series: %s", reason)
	}

	// Now age most of them past futuresMaxBarAge -- gate closes on freshness
	// (needs strictly more than half stale; keep only the first 3 fresh).
	stale := now.Add(-futuresMaxBarAge - 48*time.Hour)
	for i, s := range marketdata.FUTSymbols {
		if i >= 3 {
			fut[s.Ticker] = futCandleSeries(1000, minCandlesForSignal+5, stale)
		}
	}
	if ok, _ := checkFuturesDataGate(fut, now); ok {
		t.Fatal("gate should close when most of the futures universe is stale")
	}
}

func TestTradeablePriceFuturesFreshnessBranch(t *testing.T) {
	if len(marketdata.FUTSymbols) == 0 {
		t.Skip("no futures catalogued")
	}
	futTicker := marketdata.FUTSymbols[0].Ticker
	now := time.Now()

	twoDaysOld := now.Add(-2 * 24 * time.Hour)
	sixDaysOld := now.Add(-6 * 24 * time.Hour)

	// A 2-day-old bar is fine for a "-FUT" symbol (bhavcopy is T+0), even
	// though the same age would fail barIsFresh for an equity symbol.
	if !tradeablePrice(100, PriceSourceStoredBar, &twoDaysOld, now, futTicker) {
		t.Errorf("a 2-day-old %s bar should be tradeable", futTicker)
	}
	if tradeablePrice(100, PriceSourceStoredBar, &twoDaysOld, now, "RELIANCE") {
		t.Errorf("a 2-day-old equity bar should NOT be tradeable (barIsFresh)")
	}
	// Past futuresMaxBarAge -> not tradeable.
	if tradeablePrice(100, PriceSourceStoredBar, &sixDaysOld, now, futTicker) {
		t.Errorf("a 6-day-old %s bar is past futuresMaxBarAge and must not be tradeable", futTicker)
	}
	// Synthetic source still refused.
	if tradeablePrice(100, PriceSourceSynthetic, &twoDaysOld, now, futTicker) {
		t.Errorf("a synthetic price must never be tradeable, futures or not")
	}
}

func TestCombinePriceOfPrefersEquityThenFutures(t *testing.T) {
	equity := func(s string) float64 {
		if s == "RELIANCE" {
			return 2900
		}
		return 0
	}
	futures := func(s string) float64 {
		if s == "RELIANCE-FUT" {
			return 2925
		}
		return 0
	}
	combined := combinePriceOf(equity, futures)
	if got := combined("RELIANCE"); got != 2900 {
		t.Errorf("equity lookup = %v, want 2900", got)
	}
	if got := combined("RELIANCE-FUT"); got != 2925 {
		t.Errorf("futures fallback = %v, want 2925", got)
	}
	if got := combined("UNKNOWN"); got != 0 {
		t.Errorf("unknown = %v, want 0", got)
	}
	// nil futures lookup -> just equity.
	if got := combinePriceOf(equity, nil)("RELIANCE"); got != 2900 {
		t.Errorf("nil-futures combine = %v, want 2900", got)
	}
}
