package backtest

import (
	"math"
	"testing"
	"time"

	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
)

// A futures simulate() run floors every fill to a whole exchange lot; an
// equity run (lotSizeOf == nil) is untouched.
func TestSimulateFuturesFloorsFillsToWholeLots(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2), day(3)}
	fullCandles := map[string][]marketdata.Candle{
		"RELIANCE-FUT": {candle(0, 2900), candle(1, 2900), candle(2, 3100), candle(3, 3100)},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "RELIANCE-FUT", TargetWeight: 1.0}},
		2: {{Symbol: "RELIANCE-FUT", TargetWeight: 0.4}}, // trim
	})

	const lot = 250.0
	lotSizeOf := func(symbol string, _ time.Time) float64 { return lot }

	// Rs.30 lakh / 2900 = ~1034 units -> floored to 4 lots (1000).
	res := simulate(strat, nil, nil, fullCandles, days, 0, 4, 3_000_000, tradingDaysPerYear, lotSizeOf)

	if len(res.Trades) == 0 {
		t.Fatal("no trades")
	}
	for _, tr := range res.Trades {
		if tr.Qty <= 0 || math.Mod(tr.Qty, lot) != 0 {
			t.Errorf("%s %s qty %v is not a whole multiple of the %v lot", tr.Side, tr.Symbol, tr.Qty, lot)
		}
	}
	// First buy: floor(3_000_000 / 2900 / 250) * 250 = 4 lots.
	if res.Trades[0].Side != "buy" || res.Trades[0].Qty != 1000 {
		t.Errorf("first trade = %s %v, want buy 1000", res.Trades[0].Side, res.Trades[0].Qty)
	}
}

// The equity path stays byte-identical: same scenario with lotSizeOf == nil
// produces an un-rounded fractional quantity, exactly as before this feature.
func TestSimulateEquityUnchangedWhenNoLotSizer(t *testing.T) {
	days := []time.Time{day(0), day(1)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {candle(0, 733), candle(1, 733)},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 1.0}},
	})
	res := simulate(strat, nil, nil, fullCandles, days, 0, 2, 10000, tradingDaysPerYear, nil)
	if len(res.Trades) != 1 {
		t.Fatalf("want 1 trade, got %d", len(res.Trades))
	}
	// 10000 / 733 = 13.64..., un-rounded (this is the documented equity behaviour).
	if res.Trades[0].Qty == math.Floor(res.Trades[0].Qty) {
		t.Errorf("equity qty %v was rounded -- it must stay fractional without a lot sizer", res.Trades[0].Qty)
	}
}
