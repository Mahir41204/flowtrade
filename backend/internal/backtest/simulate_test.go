package backtest

import (
	"math"
	"reflect"
	"testing"
	"time"

	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
)

const testEpsilon = 1e-6

func almostEqual(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < testEpsilon
}

// day constructs the i-th synthetic trading day (no monotonic component, so
// it compares equal by value -- used both as the `days` slice entries and
// as fakeStrategy's lookup key, since ctx.Now is passed through unchanged).
func day(i int) time.Time {
	return time.Date(2024, 1, 1+i, 0, 0, 0, 0, time.UTC)
}

// candle is a minimal flat-OHLC candle at a given close, timestamped to day i.
func candle(i int, close float64) marketdata.Candle {
	return marketdata.Candle{Ts: day(i).UnixMilli(), Open: close, High: close, Low: close, Close: close}
}

// fakeStrategy returns exactly the targets scripted for each day, keyed by
// day index -- gives full, deterministic control over what simulate() does
// on each tick, independent of any real strategy's logic. days must be the
// SAME slice passed to simulate(), so every tick's ctx.Now resolves to a
// known index -- an unscripted day correctly returns no targets, rather
// than silently defaulting to index 0's targets (a real bug this test
// helper had on its first pass: a plain map[time.Time]int lookup returns
// the zero value, 0, for a day with no entry, which looks identical to "day
// 0's own targets" instead of "nothing scripted for this day").
func fakeStrategy(days []time.Time, targetsByDay map[int][]engine.TargetPosition) engine.StrategyFunc {
	dayIndex := map[time.Time]int{}
	for i, d := range days {
		dayIndex[d] = i
	}
	return func(ctx engine.StrategyContext) engine.StrategyResult {
		idx, ok := dayIndex[ctx.Now]
		if !ok {
			return engine.StrategyResult{}
		}
		return engine.StrategyResult{Targets: targetsByDay[idx]}
	}
}

func TestSimulateOpensAndTracksAPosition(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {candle(0, 100), candle(1, 110), candle(2, 121)},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 1.0}},
		// Days 1-2: no targets at all -- the position carries forward
		// unchanged and equity is marked to the new close.
	})

	result := simulate(strat, nil, nil, fullCandles, days, 0, 3, 10000, tradingDaysPerYear, nil)

	// TotalTrades counts completed round trips (closing sells), not raw
	// fills -- see summarize()'s own comment. This position is never closed,
	// so it contributes 0.
	if result.TotalTrades != 0 {
		t.Fatalf("TotalTrades = %d, want 0 (a single opening buy, never closed)", result.TotalTrades)
	}
	// A 100%-of-capital target plus a 0.1% transaction cost can't be fully
	// afforded at face value -- simulate() must scale down to what cash
	// actually covers (see its own comment on this), not skip the buy
	// entirely.
	if result.EndingEquity <= result.StartingEquity {
		t.Errorf("EndingEquity (%v) did not grow above StartingEquity (%v) despite the price rising 100->121",
			result.EndingEquity, result.StartingEquity)
	}
	// The day 0 close signal fills at day 1's open (110), so the gain through
	// day 2's close (121) is about 10%, with nearly all capital deployed.
	if result.EndingEquity < result.StartingEquity*1.08 {
		t.Errorf("EndingEquity = %v, want roughly a 10%% gain on %v -- the position doesn't look fully opened",
			result.EndingEquity, result.StartingEquity)
	}
}

func TestSimulateFillsCompletedBarSignalAtNextOpen(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {
			candle(0, 100),
			{Ts: day(1).UnixMilli(), Open: 120, High: 135, Low: 115, Close: 130},
			{Ts: day(2).UnixMilli(), Open: 130, High: 145, Low: 125, Close: 140},
		},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 1}},
	})

	result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)
	if len(result.Trades) == 0 {
		t.Fatal("expected the day 0 signal to fill at the next bar open")
	}
	fill := result.Trades[0]
	if !fill.Date.Equal(day(1)) || !almostEqual(fill.Price, 120) {
		t.Fatalf("first fill = date %v price %.2f, want next bar day 1 open at 120 (not signal bar close 100)", fill.Date, fill.Price)
	}
}

func TestSimulateDoesNotFillWhenNextBarOpenIsInvalid(t *testing.T) {
	days := []time.Time{day(0), day(1)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {
			candle(0, 100),
			{Ts: day(1).UnixMilli(), Open: 0, High: 120, Low: 95, Close: 110},
		},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 1}},
	})

	result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)
	if len(result.Trades) != 0 {
		t.Fatalf("trades = %d, want no fill when the next bar's open is invalid", len(result.Trades))
	}
}

func TestSimulateMarksPositionAtLastValidCloseWhenCurrentCloseIsInvalid(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {
			candle(0, 100),
			{Ts: day(1).UnixMilli(), Open: 100, High: 105, Low: 95, Close: 100},
			{Ts: day(2).UnixMilli(), Open: 0, High: 0, Low: 0, Close: 0},
		},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 1}},
	})
	result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)
	if math.IsNaN(result.EndingEquity) || math.IsInf(result.EndingEquity, 0) || result.EndingEquity < 9000 {
		t.Fatalf("ending equity = %v, want finite value near capital using last valid close instead of invalid zero", result.EndingEquity)
	}
}

func TestSimulateStopsFillAtTriggerOnIntradayTouchAndAtOpenOnGap(t *testing.T) {
	stop := 95.0
	for _, tt := range []struct {
		name     string
		day2     marketdata.Candle
		wantFill float64
	}{
		{name: "intraday touch", day2: marketdata.Candle{Ts: day(2).UnixMilli(), Open: 100, High: 105, Low: 90, Close: 98}, wantFill: 95},
		{name: "overnight gap", day2: marketdata.Candle{Ts: day(2).UnixMilli(), Open: 90, High: 96, Low: 85, Close: 92}, wantFill: 90},
	} {
		t.Run(tt.name, func(t *testing.T) {
			days := []time.Time{day(0), day(1), day(2)}
			fullCandles := map[string][]marketdata.Candle{
				"TESTCO": {
					candle(0, 100),
					{Ts: day(1).UnixMilli(), Open: 100, High: 105, Low: 96, Close: 101},
					tt.day2,
				},
			}
			strat := fakeStrategy(days, map[int][]engine.TargetPosition{
				0: {{Symbol: "TESTCO", TargetWeight: 1, StopLossPrice: &stop}},
			})
			result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)
			if len(result.Trades) != 2 || result.Trades[1].Side != "sell" {
				t.Fatalf("trades = %#v, want buy followed by stop-loss sell", result.Trades)
			}
			if !almostEqual(result.Trades[1].Price, tt.wantFill) {
				t.Errorf("stop fill = %.2f, want %.2f", result.Trades[1].Price, tt.wantFill)
			}
		})
	}
}

func TestStopFillPriceRejectsInvalidOHLC(t *testing.T) {
	bar := marketdata.Candle{Open: 100, High: 95, Low: 90, Close: 92}
	if price, triggered := stopFillPrice(bar, 95); triggered {
		t.Fatalf("stopFillPrice = (%v, true), want invalid OHLC to produce no fill", price)
	}
}

func TestSimulateSellsBeforeBuysInTheSameTick(t *testing.T) {
	// Day 0: buy 100% into A. Day 1: switch entirely from A to B in the
	// SAME tick (both a sell A and a buy B target). If buys were processed
	// before the sell freed up cash, B's buy would be capped to near-zero
	// leftover cash -- see simulate()'s own comment on why sells go first.
	days := []time.Time{day(0), day(1), day(2)}
	fullCandles := map[string][]marketdata.Candle{
		"A": {candle(0, 100), candle(1, 100), candle(2, 100)},
		"B": {candle(0, 50), candle(1, 50), candle(2, 50)},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "A", TargetWeight: 1.0}},
		1: {{Symbol: "A", TargetWeight: 0}, {Symbol: "B", TargetWeight: 1.0}},
	})

	result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)

	// Three fills happen (open A, close A, open B), but TotalTrades counts
	// completed round trips only -- just the one closing sell (close A).
	if result.TotalTrades != 1 {
		t.Fatalf("TotalTrades = %d, want 1 (one closing sell: close A)", result.TotalTrades)
	}
	// B's buy must have used the cash A's sale freed up THAT SAME TICK --
	// ending equity should be close to what was there before the switch
	// (prices didn't move), not collapsed to near-zero from a starved buy.
	if result.EndingEquity < result.StartingEquity*0.95 {
		t.Errorf("EndingEquity = %v after switching A->B at unchanged prices, want close to StartingEquity (%v) -- "+
			"looks like B's buy was starved of cash A's sale should have freed up in the same tick",
			result.EndingEquity, result.StartingEquity)
	}
}

func TestSimulateTargetOrderDoesNotChangeConstrainedCashFills(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2)}
	fullCandles := map[string][]marketdata.Candle{
		"A": {candle(0, 100), candle(1, 100), candle(2, 100)},
		"B": {candle(0, 100), candle(1, 100), candle(2, 100)},
	}
	first := engine.TargetPosition{Symbol: "A", TargetWeight: 0.8}
	second := engine.TargetPosition{Symbol: "B", TargetWeight: 0.8}

	forward := fakeStrategy(days, map[int][]engine.TargetPosition{0: {first, second}})
	reverse := fakeStrategy(days, map[int][]engine.TargetPosition{0: {second, first}})
	forwardResult := simulate(forward, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)
	reverseResult := simulate(reverse, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)

	if !reflect.DeepEqual(forwardResult.Trades, reverseResult.Trades) {
		t.Fatalf("target input order changed simulated trades:\nforward: %#v\nreverse: %#v", forwardResult.Trades, reverseResult.Trades)
	}
	if forwardResult.EndingEquity != reverseResult.EndingEquity {
		t.Fatalf("target input order changed ending equity: forward %.8f, reverse %.8f", forwardResult.EndingEquity, reverseResult.EndingEquity)
	}
	if len(forwardResult.Trades) == 0 || forwardResult.Trades[0].Symbol != "A" {
		t.Fatalf("first fill = %#v, want canonical symbol order starting with A", forwardResult.Trades)
	}
}

func TestSimulateClosesAPositionAndRecordsPnL(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {
			candle(0, 100),
			{Ts: day(1).UnixMilli(), Open: 120, High: 150, Low: 115, Close: 150},
			{Ts: day(2).UnixMilli(), Open: 160, High: 165, Low: 155, Close: 160},
		},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 1.0}},
		1: {{Symbol: "TESTCO", TargetWeight: 0}}, // sell everything
	})

	result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)

	// Two fills happen (open, close), but TotalTrades counts completed round
	// trips only -- just the one closing sell.
	if result.TotalTrades != 1 {
		t.Fatalf("TotalTrades = %d, want 1 (one closing sell)", result.TotalTrades)
	}
	if result.WinRatePct != 100 {
		t.Errorf("WinRatePct = %v, want 100 -- the position was closed at a higher price than it was opened", result.WinRatePct)
	}
	// Selling at 150 what was bought at ~100 should leave more cash than we
	// started with, net of the ~0.2% round-trip transaction cost.
	if result.EndingEquity <= result.StartingEquity {
		t.Errorf("EndingEquity (%v) <= StartingEquity (%v) after a 50%% favorable move", result.EndingEquity, result.StartingEquity)
	}
}

func TestSimulateSkipsARebalanceBelowMinNotional(t *testing.T) {
	// A target weight producing a delta worth (much) less than $1 must be
	// skipped entirely -- no trade, no cash movement -- rather than
	// recording a trade for float-rounding noise.
	days := []time.Time{day(0)}
	fullCandles := map[string][]marketdata.Candle{
		"TESTCO": {candle(0, 100)},
	}
	strat := fakeStrategy(days, map[int][]engine.TargetPosition{
		0: {{Symbol: "TESTCO", TargetWeight: 0.00001}}, // a few cents of notional on 10000 capital
	})

	result := simulate(strat, nil, nil, fullCandles, days, 0, 1, 10000, tradingDaysPerYear, nil)

	if result.TotalTrades != 0 {
		t.Errorf("TotalTrades = %d, want 0 -- a sub-minNotional target should be skipped, not traded", result.TotalTrades)
	}
	if !almostEqual(result.EndingEquity, result.StartingEquity) {
		t.Errorf("EndingEquity = %v, want unchanged from StartingEquity %v (no trade should have moved cash)",
			result.EndingEquity, result.StartingEquity)
	}
}

// TestSimulateGatesOnRebalanceInterval covers the fix for a real bug: a
// weekly/monthly/quarterly/annual-rebalance strategy (RebalanceIntervalMinutes
// > 0) was being re-evaluated AND re-applied every single simulated day,
// exactly like an event-driven strategy (RebalanceIntervalMinutes == 0) --
// simulate() never checked the field at all. The live engine
// (engine.go/live.go) always gated real trading on auto.LastRebalanceAt; this
// mismatch meant the backtest tested a materially higher-turnover strategy
// than the one that actually runs live, silently. For Contrarian Rotation
// (short_term_reversal, weekly) this alone was enough to turn a strategy
// whose closed trades individually had a 65% win rate and +6.3% average P&L
// into a -35% CAGR / 98% max-drawdown backtest result, purely from paying
// the transaction cost roughly 7x as often as the strategy actually would
// live.
func TestSimulateGatesOnRebalanceInterval(t *testing.T) {
	days := make([]time.Time, 10)
	fullCandles := map[string][]marketdata.Candle{"A": make([]marketdata.Candle, 10), "B": make([]marketdata.Candle, 10)}
	for i := 0; i < 10; i++ {
		days[i] = day(i)
		fullCandles["A"][i] = candle(i, 100)
		fullCandles["B"][i] = candle(i, 50)
	}
	dayIndex := map[time.Time]int{}
	for i, d := range days {
		dayIndex[d] = i
	}

	const weeklyMinutes = 7 * 24 * 60
	strat := func(ctx engine.StrategyContext) engine.StrategyResult {
		if dayIndex[ctx.Now] == 0 {
			return engine.StrategyResult{
				Targets:                  []engine.TargetPosition{{Symbol: "A", TargetWeight: 1.0}},
				RebalanceIntervalMinutes: weeklyMinutes,
			}
		}
		// From day 1 onward the strategy WANTS to be fully in B instead --
		// whether that actually happens on day 1 or is held off until day 7
		// is exactly what's under test.
		return engine.StrategyResult{
			Targets:                  []engine.TargetPosition{{Symbol: "A", TargetWeight: 0}, {Symbol: "B", TargetWeight: 1.0}},
			RebalanceIntervalMinutes: weeklyMinutes,
		}
	}

	result := simulate(strat, nil, nil, fullCandles, days, 0, len(days), 10000, tradingDaysPerYear, nil)

	var switchDay time.Time
	for _, tr := range result.Trades {
		if tr.Symbol == "B" && tr.Side == "buy" {
			switchDay = tr.Date
		}
	}
	if switchDay.IsZero() {
		t.Fatal("never switched into B at all")
	}
	if switchDay.Before(day(9)) {
		t.Errorf("switched into B on %v, before day 9 -- the day 0 decision fills day 1, then the weekly interval elapses before the next decision and its following-open fill", switchDay)
	}
}

func TestSummarizeComputesWinRateAndTotalTrades(t *testing.T) {
	start := day(0)
	end := day(10)
	equity := []float64{10000, 10500, 11000, 10800, 11500}
	trades := []Trade{
		{Symbol: "A", Side: "buy", Qty: 10, Price: 100},
		{Symbol: "A", Side: "sell", Qty: 10, Price: 110, PnL: 100, HoldDays: 3},
		{Symbol: "B", Side: "buy", Qty: 5, Price: 200},
		{Symbol: "B", Side: "sell", Qty: 5, Price: 190, PnL: -50, HoldDays: 2},
	}

	r := summarize(start, end, 10000, equity, trades, tradingDaysPerYear)

	// TotalTrades counts completed round trips (the 2 closing sells), the
	// same set WinRatePct and AvgHoldDays are computed over -- not all 4
	// fills (2 opening buys + 2 closing sells).
	if r.TotalTrades != 2 {
		t.Errorf("TotalTrades = %d, want 2 (the 2 closing sells, not all 4 fills)", r.TotalTrades)
	}
	// 2 sells (the only trades WinRate/AvgHoldDays count), 1 win.
	if !almostEqual(r.WinRatePct, 50) {
		t.Errorf("WinRatePct = %v, want 50 (1 win out of 2 closed trades)", r.WinRatePct)
	}
	if !almostEqual(r.AvgHoldDays, 2.5) {
		t.Errorf("AvgHoldDays = %v, want 2.5 (average of 3 and 2)", r.AvgHoldDays)
	}
	if r.EndingEquity != 11500 {
		t.Errorf("EndingEquity = %v, want 11500 (last equity curve point)", r.EndingEquity)
	}
}

func TestSummarizeMaxDrawdown(t *testing.T) {
	start, end := day(0), day(10)
	// Peaks at 12000, troughs at 9000 -- a 25% drawdown -- then partially
	// recovers. MaxDrawdown must report the worst peak-to-trough seen, not
	// just the final state.
	equity := []float64{10000, 12000, 9000, 10000, 11000}

	r := summarize(start, end, 10000, equity, nil, tradingDaysPerYear)

	wantDD := (12000.0 - 9000.0) / 12000.0 * 100
	if !almostEqual(r.MaxDrawdownPct, wantDD) {
		t.Errorf("MaxDrawdownPct = %v, want %v", r.MaxDrawdownPct, wantDD)
	}
}

func TestSummarizeHandlesEmptyEquity(t *testing.T) {
	r := summarize(day(0), day(1), 10000, nil, nil, tradingDaysPerYear)
	if r.EndingEquity != 10000 {
		t.Errorf("EndingEquity = %v, want the starting capital unchanged when there's no equity curve at all", r.EndingEquity)
	}
	if r.Sharpe != 0 || r.MaxDrawdownPct != 0 {
		t.Errorf("Sharpe/MaxDrawdownPct = %v/%v, want 0/0 on empty input, not NaN or a panic", r.Sharpe, r.MaxDrawdownPct)
	}
}

func TestSummarizeFlatEquitySharpeIsZeroNotNaN(t *testing.T) {
	// Zero volatility (a perfectly flat equity curve) must not divide by
	// zero -- Sharpe should come back 0, not NaN, so a caller comparing it
	// against a threshold doesn't get undefined behavior.
	equity := []float64{10000, 10000, 10000, 10000}
	r := summarize(day(0), day(10), 10000, equity, nil, tradingDaysPerYear)
	if math.IsNaN(r.Sharpe) {
		t.Error("Sharpe is NaN on a flat equity curve, want 0")
	}
	if r.Sharpe != 0 {
		t.Errorf("Sharpe = %v, want 0 on a flat (zero-volatility) equity curve", r.Sharpe)
	}
}

func TestSummarizeSharpeSubtractsRiskFreeRate(t *testing.T) {
	// A strategy whose return exactly equals the risk-free rate has zero
	// EXCESS return -- Sharpe should be at or below zero, not positive, and
	// this is the specific regression the doc comment on riskFreeAnnualRate
	// describes (Sharpe used to omit this term entirely).
	start := day(0)
	end := start.AddDate(1, 0, 0) // exactly one year
	riskFreeGrowth := 1 + riskFreeAnnualRate
	equity := make([]float64, 252)
	dailyRate := math.Pow(riskFreeGrowth, 1.0/252)
	e := 10000.0
	for i := range equity {
		e *= dailyRate
		equity[i] = e
	}
	r := summarize(start, end, 10000, equity, nil, tradingDaysPerYear)
	if r.Sharpe > 0.01 {
		t.Errorf("Sharpe = %v for a strategy returning exactly the risk-free rate, want ~0 (excess return should be ~0)", r.Sharpe)
	}
}

func TestTradingDaysDeduplicatesAndSorts(t *testing.T) {
	universe := map[string][]marketdata.Candle{
		"A": {candle(0, 1), candle(2, 1), candle(1, 1)}, // out of order on purpose
		"B": {candle(1, 1), candle(3, 1)},               // day 3 only appears via B
	}
	days := tradingDays(universe)
	if len(days) != 4 {
		t.Fatalf("tradingDays returned %d days, want 4 (0,1,2,3 deduplicated across both symbols)", len(days))
	}
	for i := 1; i < len(days); i++ {
		if !days[i].After(days[i-1]) {
			t.Errorf("days not strictly ascending at index %d: %v then %v", i, days[i-1], days[i])
		}
	}
}

// TestSimulateWindowSeesFullHistoryBeforeItsOwnStart exercises simulate's
// binary-search cursor seeding (see its own doc comment) for a window that
// doesn't start at day 0 -- e.g. a walk-forward window. It must see every
// earlier bar for signal generation on its very first tick, not just the
// bars from its own start onward, even though P&L is only tracked from
// startIdx.
func TestSimulateWindowSeesFullHistoryBeforeItsOwnStart(t *testing.T) {
	days := []time.Time{day(0), day(1), day(2), day(3)}
	fullCandles := map[string][]marketdata.Candle{
		"A": {candle(0, 100), candle(1, 101), candle(2, 102), candle(3, 103)},
	}

	var barsSeenOnFirstTick int
	seen := false
	strat := func(ctx engine.StrategyContext) engine.StrategyResult {
		if !seen {
			seen = true
			barsSeenOnFirstTick = len(ctx.Candles["A"])
		}
		return engine.StrategyResult{}
	}

	// Window starts at day 2 (startIdx=2), skipping days 0-1 entirely --
	// the only way it can correctly see 3 bars (days 0,1,2) on its first
	// tick is via the pre-startIdx cursor seed, since the day-by-day cursor
	// advance inside the loop only runs from startIdx onward.
	simulate(strat, nil, nil, fullCandles, days, 2, 4, 10000, tradingDaysPerYear, nil)

	if !seen {
		t.Fatal("strategy was never invoked")
	}
	if barsSeenOnFirstTick != 3 {
		t.Errorf("bars seen on window's first tick (day 2) = %d, want 3 (days 0,1,2 -- full history up to and including the window's start)",
			barsSeenOnFirstTick)
	}
}
