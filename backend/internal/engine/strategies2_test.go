package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// TestTripleMAAlignmentToleratesShallowMisalignment locks in the
// 2026-09-13 whipsaw fix: a held position whose short/mid/long averages
// have only marginally slipped out of strict order (less than
// exitBufferPct) must NOT exit -- the pre-fix zero-tolerance rule would
// have exited here, which live trading showed churning badly (TITAN
// bought and sold twice 11 minutes apart on one real day).
func TestTripleMAAlignmentToleratesShallowMisalignment(t *testing.T) {
	// A long, gentle uptrend (needs 100+ days for the long average) followed
	// by a very shallow, brief pullback -- shallow enough that the short
	// average dips only slightly below the mid average, not enough to
	// clear the default 2% buffer.
	closes := trendThenPullbackCloses(150, 0.15, 10, 0.28)
	shortSMA := marketdata.SMA(closes, 10)
	midSMA := marketdata.SMA(closes, 30)
	longSMA := marketdata.SMA(closes, 100)

	if !(midSMA > longSMA) {
		t.Fatalf("fixture's mid/long relationship isn't set up as intended: mid=%.4f long=%.4f", midSMA, longSMA)
	}
	misalignedButShallow := shortSMA <= midSMA && shortSMA > midSMA*0.98
	if !misalignedButShallow {
		t.Fatalf("fixture doesn't isolate a shallow misalignment: short=%.4f mid=%.4f (want short<=mid but short>mid*0.98)", shortSMA, midSMA)
	}

	ctx := StrategyContext{
		Universe: []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:  map[string][]marketdata.Candle{"TESTCO": closesToCandles(closes)},
		CurrentPositions: map[string]models.Position{
			"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: closes[len(closes)-20]},
		},
		Exitable: map[string]bool{"TESTCO": true},
		Config:   StrategyConfig{},
		Capital:  100000,
		Now:      time.Now(),
	}

	result := TripleMovingAverageAlignment(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			t.Fatalf("expected no exit for a shallow (<2%%) misalignment, got exit: %+v", tgt)
		}
	}
}

// TestTripleMAAlignmentExitsOnRealBreakdown confirms the buffer isn't a
// license to ignore a genuine trend break -- a misalignment clearly past
// exitBufferPct must still exit.
func TestTripleMAAlignmentExitsOnRealBreakdown(t *testing.T) {
	closes := trendThenPullbackCloses(150, 0.15, 25, 1.0)
	shortSMA := marketdata.SMA(closes, 10)
	midSMA := marketdata.SMA(closes, 30)

	if !(shortSMA < midSMA*0.95) {
		t.Fatalf("fixture doesn't isolate a real breakdown: short=%.4f mid=%.4f (want short well under 95%% of mid)", shortSMA, midSMA)
	}

	ctx := StrategyContext{
		Universe: []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:  map[string][]marketdata.Candle{"TESTCO": closesToCandles(closes)},
		CurrentPositions: map[string]models.Position{
			"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: closes[len(closes)-20]},
		},
		Exitable: map[string]bool{"TESTCO": true},
		Config:   StrategyConfig{},
		Capital:  100000,
		Now:      time.Now(),
	}

	result := TripleMovingAverageAlignment(ctx)
	exited := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			exited = true
		}
	}
	if !exited {
		t.Fatalf("expected an exit for a real (>2%%) breakdown, got targets %+v", result.Targets)
	}
}

// TestTripleMAAlignmentBufferDisabledMatchesOriginalBehavior confirms
// exitBufferPct=0 reproduces the pre-fix, zero-tolerance rule exactly --
// anyone who explicitly wants the original behavior back can still get it.
func TestTripleMAAlignmentBufferDisabledMatchesOriginalBehavior(t *testing.T) {
	closes := trendThenPullbackCloses(150, 0.15, 10, 0.28)

	ctx := StrategyContext{
		Universe: []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:  map[string][]marketdata.Candle{"TESTCO": closesToCandles(closes)},
		CurrentPositions: map[string]models.Position{
			"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: closes[len(closes)-20]},
		},
		Exitable: map[string]bool{"TESTCO": true},
		Config:   StrategyConfig{"exitBufferPct": float64(0)},
		Capital:  100000,
		Now:      time.Now(),
	}

	result := TripleMovingAverageAlignment(ctx)
	exited := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			exited = true
		}
	}
	if !exited {
		t.Fatalf("expected exitBufferPct=0 to exit on the same shallow misalignment the original rule would have, got targets %+v", result.Targets)
	}
}
