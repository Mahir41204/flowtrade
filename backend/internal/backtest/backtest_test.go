package backtest

import (
	"testing"

	"flowtrade/internal/engine"
)

// These exercise Run's own window-splitting loop (backtest.go, Run) end to
// end -- distinct from TestSimulateWindowSeesFullHistoryBeforeItsOwnStart
// (simulate_test.go), which drives simulate() directly with hand-picked
// start/end indices and never touches Run's own windowSize/remainder math
// or its windowSize<5 fallback.

// TestRunSplitsIntoRequestedWindows confirms a normal-sized replay produces
// exactly Config.Windows walk-forward slices alongside the aggregate.
func TestRunSplitsIntoRequestedWindows(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 60, 2500)

	result, err := Run(Config{EngineKey: "rsi2_mean_reversion", Capital: 100000, Windows: 3})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(result.Windows) != 3 {
		t.Fatalf("len(Windows) = %d, want 3", len(result.Windows))
	}
}

// TestRunWindowSizeTooSmallFallsBackToAggregateOnly confirms too little data
// to split meaningfully (windowSize < 5, backtest.go's own threshold)
// reports the aggregate only, rather than several near-empty windows that
// would each report noise dressed up as a real result.
func TestRunWindowSizeTooSmallFallsBackToAggregateOnly(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 10, 2500) // 10/3 = 3 per window, below the threshold of 5

	result, err := Run(Config{EngineKey: "rsi2_mean_reversion", Capital: 100000, Windows: 3})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(result.Windows) != 0 {
		t.Fatalf("len(Windows) = %d, want 0 (aggregate-only fallback)", len(result.Windows))
	}
	// The aggregate itself must still be a real result, not also skipped.
	if result.Aggregate.TradingDays == 0 {
		t.Error("Aggregate.TradingDays = 0 -- the fallback dropped the aggregate too, not just the windows")
	}
}

// TestRunLastWindowAbsorbsRemainder confirms Run's integer-division window
// split puts every leftover trading day into the LAST window rather than
// dropping it -- 100 days / 3 windows = 33 per window with 1 left over;
// windows 1-2 should be exactly 33 trading days and the last should be 34,
// not 33 with one day silently missing from the replay.
func TestRunLastWindowAbsorbsRemainder(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 100, 2500)

	result, err := Run(Config{EngineKey: "rsi2_mean_reversion", Capital: 100000, Windows: 3})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(result.Windows) != 3 {
		t.Fatalf("len(Windows) = %d, want 3", len(result.Windows))
	}
	total := 0
	for i, w := range result.Windows {
		total += w.TradingDays
		if i < 2 && w.TradingDays != 33 {
			t.Errorf("window %d TradingDays = %d, want 33", i, w.TradingDays)
		}
	}
	if last := result.Windows[2].TradingDays; last != 34 {
		t.Errorf("last window TradingDays = %d, want 34 (33 + the 1-day remainder)", last)
	}
	if total != 100 {
		t.Errorf("windows cover %d trading days total, want 100 -- some days were dropped between windows", total)
	}
}

// TestRunZeroTradeStrategyProducesASaneResult drives a strategy that never
// fires a single signal through the FULL Run/simulate path (not summarize()
// directly with a hand-built nil trade list, see
// TestSummarizeHandlesEmptyEquity/TestSummarizeMaxDrawdown in
// simulate_test.go) -- confirming Run itself handles zero trades without
// error, NaN, or a panic, end to end.
func TestRunZeroTradeStrategyProducesASaneResult(t *testing.T) {
	const key = "test_zero_trade_strategy"
	engine.StrategyRegistry[key] = func(ctx engine.StrategyContext) engine.StrategyResult {
		return engine.StrategyResult{} // never suggests a single target, ever
	}
	defer delete(engine.StrategyRegistry, key)

	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 60, 2500)

	result, err := Run(Config{EngineKey: key, Capital: 100000, Windows: 3})
	if err != nil {
		t.Fatalf("Run: unexpected error for a zero-trade strategy: %v", err)
	}
	if result.Aggregate.TotalTrades != 0 {
		t.Errorf("Aggregate.TotalTrades = %d, want 0", result.Aggregate.TotalTrades)
	}
	if result.Aggregate.EndingEquity != result.Aggregate.StartingEquity {
		t.Errorf("EndingEquity = %v, want it unchanged from StartingEquity %v (nothing was ever bought)",
			result.Aggregate.EndingEquity, result.Aggregate.StartingEquity)
	}
	if result.Aggregate.Sharpe != 0 {
		t.Errorf("Sharpe = %v, want 0 for a perfectly flat equity curve, not NaN/Inf", result.Aggregate.Sharpe)
	}
	for i, w := range result.Windows {
		if w.TotalTrades != 0 {
			t.Errorf("window %d TotalTrades = %d, want 0", i, w.TotalTrades)
		}
	}
}
