package engine

// Regression test locking in the 2026-09-13 MACD minGapPct review: a
// razor-thin MACD/signal cross (smaller than minGapPct's price-scaled
// margin) must no longer count as an entry, where the pre-fix zero-tolerance
// rule (any gapToday>0) would have taken it. Isolates the change via a
// numeric search over "today's" close -- MACD is EMA-based, not solvable in
// closed form the way a plain SMA fixture is, so this bisects for a close
// price landing gapToday strictly between 0 and minGap, verified against
// the real marketdata.MACD function rather than trusted by construction.

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

func TestMACDCrossoverRequiresDecisiveGap(t *testing.T) {
	base := make([]float64, 0, 60)
	price := 100.0
	for i := 0; i < 60; i++ {
		if i%2 == 0 {
			price *= 1.001
		} else {
			price *= 0.9995
		}
		base = append(base, price)
	}

	minGapAt := func(p float64) float64 { return 3.0 / 100 * p / 100 }

	gapAt := func(todayClose float64) (gapToday, gapYest float64) {
		closes := append(append([]float64{}, base...), todayClose)
		macdToday, sigToday := marketdata.MACD(closes, 12, 26, 9)
		macdYest, sigYest := marketdata.MACD(closes[:len(closes)-1], 12, 26, 9)
		return macdToday - sigToday, macdYest - sigYest
	}

	// Bisect for a todayClose where gapToday sits at exactly half of
	// minGap(todayClose) -- strictly a "marginal" cross, clearing zero but
	// not clearing the new decisive-gap threshold.
	lastBase := base[len(base)-1]
	lo, hi := lastBase*0.98, lastBase*1.05
	fAt := func(x float64) float64 {
		g, _ := gapAt(x)
		return g - 0.5*minGapAt(x)
	}
	if fAt(lo) > 0 || fAt(hi) < 0 {
		t.Fatalf("bisection bracket doesn't straddle the target: f(lo)=%.6f f(hi)=%.6f", fAt(lo), fAt(hi))
	}
	var todayClose float64
	for i := 0; i < 60; i++ {
		mid := (lo + hi) / 2
		if fAt(mid) < 0 {
			lo = mid
		} else {
			hi = mid
		}
		todayClose = mid
	}

	gapToday, gapYest := gapAt(todayClose)
	minGap := minGapAt(todayClose)
	if !(gapToday > 0 && gapToday < minGap) {
		t.Fatalf("fixture didn't isolate a marginal cross: gapToday=%.6f minGap=%.6f", gapToday, minGap)
	}
	if !(gapYest < minGap) {
		t.Fatalf("fixture's prior-day gap %.6f is already past minGap %.6f -- not a fresh cross", gapYest, minGap)
	}

	closes := append(append([]float64{}, base...), todayClose)
	c := closesToCandles(closes)

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := MACDCrossover(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry on a marginal (%.6f < minGap %.6f) MACD cross under the new default, got %+v", gapToday, minGap, tgt)
		}
	}

	ctx.Config = StrategyConfig{"minGapPct": float64(0)}
	resultOld := MACDCrossover(ctx)
	entered := false
	for _, tgt := range resultOld.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected minGapPct=0 (the old zero-tolerance behavior) to still enter on this marginal cross, got no targets")
	}
}
