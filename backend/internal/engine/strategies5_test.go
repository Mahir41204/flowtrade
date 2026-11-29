package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// rangeCandles builds candles with a fixed range (High-Low) per day around a
// flat close, so averageRange/dryCandleInLastNDays can be tested without the
// SMA-driven trend fixtures the other strategy tests use.
func rangeCandles(ranges []float64) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, len(ranges))
	ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	price := 100.0
	for i, r := range ranges {
		out = append(out, marketdata.Candle{
			Ts:     ts.AddDate(0, 0, i).UnixMilli(),
			Open:   price,
			High:   price + r/2,
			Low:    price - r/2,
			Close:  price,
			Volume: 1000,
		})
	}
	return out
}

func TestAverageRangeExcludesTodayAndUsesTrailingWindow(t *testing.T) {
	// 10 days at range=10, then today at range=1 -- today must not pollute
	// its own baseline.
	ranges := make([]float64, 0, 11)
	for i := 0; i < 10; i++ {
		ranges = append(ranges, 10)
	}
	ranges = append(ranges, 1)
	c := rangeCandles(ranges)

	got := averageRange(c, 10)
	if got != 10 {
		t.Fatalf("averageRange = %.4f, want 10 (today's range=1 must be excluded)", got)
	}
}

func TestDryCandleInLastNDaysDetectsNarrowRangeDay(t *testing.T) {
	// 20 normal-range days (range=10) to build a stable baseline, then a
	// single narrow day (range=2, well under the 50% ratio) 3 days ago.
	ranges := make([]float64, 0, 24)
	for i := 0; i < 20; i++ {
		ranges = append(ranges, 10)
	}
	ranges = append(ranges, 2) // dry day
	ranges = append(ranges, 10, 10, 10)
	c := rangeCandles(ranges)

	if !dryCandleInLastNDays(c, 10, 10, 0.5) {
		t.Fatalf("expected a dry candle to be detected within the last 10 days")
	}
	if dryCandleInLastNDays(c, 10, 2, 0.5) {
		t.Fatalf("dry candle is 3 days back -- a 2-day lookback window must not see it")
	}
}

func TestDryCandleInLastNDaysNoFalsePositiveOnUniformRange(t *testing.T) {
	ranges := make([]float64, 0, 20)
	for i := 0; i < 20; i++ {
		ranges = append(ranges, 10)
	}
	c := rangeCandles(ranges)
	if dryCandleInLastNDays(c, 10, 10, 0.5) {
		t.Fatalf("uniform range series must never trigger a dry-candle signal")
	}
}

// TestVolumeSurgeCrossoverEntryRequiresBothFastOverMidAndVolumeSurge builds a
// clean bullish crossover with a volume spike on the last day and checks the
// strategy actually proposes an entry -- a smoke test for the wiring between
// maStack-style SMA comparison, volumeConfirms, and TargetPosition, not a
// test of the underlying market logic itself.
func TestVolumeSurgeCrossoverEntryRequiresBothFastOverMidAndVolumeSurge(t *testing.T) {
	closes := trendThenPullbackCloses(60, 0.5, 0, 0) // steady uptrend, no pullback
	c := closesToCandles(closes)
	// Spike today's volume to 3x the trailing 10-day average (all prior days
	// are 1000 per closesToCandles).
	c[len(c)-1].Volume = 3000

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := VolumeSurgeCrossover(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected exactly 1 entry target, got %d: %+v", len(result.Targets), result.Targets)
	}
	tgt := result.Targets[0]
	if tgt.Symbol != "TESTCO" || tgt.TargetWeight <= 0 || tgt.TriggeredRule != "volume_surge_entry" {
		t.Fatalf("unexpected target: %+v", tgt)
	}
}

// TestVolumeSurgeCrossoverNoEntryWithoutVolumeSurge checks the volume leg is
// actually load-bearing: the same bullish crossover, but ordinary volume on
// the last day, must NOT produce an entry.
func TestVolumeSurgeCrossoverNoEntryWithoutVolumeSurge(t *testing.T) {
	closes := trendThenPullbackCloses(60, 0.5, 0, 0)
	c := closesToCandles(closes) // every day, including today, at volume=1000 -- no surge

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := VolumeSurgeCrossover(ctx)
	if len(result.Targets) != 0 {
		t.Fatalf("expected no entries without a volume surge, got %+v", result.Targets)
	}
}

// volumeSurgeThenQuietCandles builds a 60-day uptrend (bullish SMA8>34
// stack, flat volume 1000), then a spike day (volume 3000), then several
// ordinary-volume days after it (price drifting slightly, no further
// spikes). Index 60 = the spike; 61+ = ordinary days after it.
func volumeSurgeThenQuietCandles(quietDaysAfter int) []marketdata.Candle {
	closes := trendThenPullbackCloses(60, 0.5, 0, 0)
	c := closesToCandles(closes)
	spikeClose := closes[len(closes)-1] * 1.01
	c = append(c, marketdata.Candle{
		Ts: c[len(c)-1].Ts + 86400000, Open: spikeClose, High: spikeClose, Low: spikeClose, Close: spikeClose, Volume: 3000,
	})
	price := spikeClose
	for i := 0; i < quietDaysAfter; i++ {
		price *= 0.999 // small drift down, but nothing dramatic -- stays well above SMA(34)
		c = append(c, marketdata.Candle{
			Ts: c[len(c)-1].Ts + 86400000, Open: price, High: price, Low: price, Close: price, Volume: 1000,
		})
	}
	return c
}

func runVolumeSurgeCrossover(c []marketdata.Candle, spikeWindowDays int) StrategyResult {
	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{"volumeSpikeWindowDays": float64(spikeWindowDays)},
		Capital:          100000,
		Now:              time.Now(),
	}
	return VolumeSurgeCrossover(ctx)
}

// TestVolumeSurgeCrossoverEntersOnSpikeAnywhereInWindow is the corrected
// (2026-09-15) reading of the note's volume rule: the platform owner
// clarified the spike can have happened on ANY bar within the last 10-20
// days, not only on the entry bar itself, and there's no requirement that
// price have held since -- unlike the earlier (2026-09-13) confirmDays
// experiment this replaces. 5 days after the spike, with a 10-day window,
// entry should still fire purely because the spike is still inside the
// window and SMA(8)>SMA(34) still holds today.
func TestVolumeSurgeCrossoverEntersOnSpikeAnywhereInWindow(t *testing.T) {
	c := volumeSurgeThenQuietCandles(5) // spike at index 60, today = index 65 (5 days later)

	if got := runVolumeSurgeCrossover(c, 10); len(got.Targets) != 1 {
		t.Fatalf("expected an entry: spike is 5 days back, well within a 10-day window, got %+v", got.Targets)
	}
}

// TestVolumeSurgeCrossoverNoEntryOnceSpikeAgesOutOfWindow checks the window
// is actually bounded: once the spike is further back than the window,
// entry must not fire even though SMA(8)>SMA(34) still holds.
func TestVolumeSurgeCrossoverNoEntryOnceSpikeAgesOutOfWindow(t *testing.T) {
	c := volumeSurgeThenQuietCandles(12) // spike at index 60, today = index 72 (12 days later)

	if got := runVolumeSurgeCrossover(c, 10); len(got.Targets) != 0 {
		t.Fatalf("spike is 12 days back, outside a 10-day window -- expected no entry, got %+v", got.Targets)
	}
	if got := runVolumeSurgeCrossover(c, 15); len(got.Targets) != 1 {
		t.Fatalf("spike is 12 days back, inside a 15-day window -- expected an entry, got %+v", got.Targets)
	}
}

// volumeSurgeThenRisingCandles is like volumeSurgeThenQuietCandles but price
// keeps drifting UP after the spike instead of down, so it never dips below
// the spike day's own close -- the "still holding" case requireSpikeHeld is
// meant to allow through.
func volumeSurgeThenRisingCandles(daysAfter int) []marketdata.Candle {
	closes := trendThenPullbackCloses(60, 0.5, 0, 0)
	c := closesToCandles(closes)
	spikeClose := closes[len(closes)-1] * 1.01
	c = append(c, marketdata.Candle{
		Ts: c[len(c)-1].Ts + 86400000, Open: spikeClose, High: spikeClose, Low: spikeClose, Close: spikeClose, Volume: 3000,
	})
	price := spikeClose
	for i := 0; i < daysAfter; i++ {
		price *= 1.001
		c = append(c, marketdata.Candle{
			Ts: c[len(c)-1].Ts + 86400000, Open: price, High: price, Low: price, Close: price, Volume: 1000,
		})
	}
	return c
}

func runVolumeSurgeCrossoverWithConfig(c []marketdata.Candle, cfg StrategyConfig) StrategyResult {
	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{},
		Config:           cfg,
		Capital:          100000,
		Now:              time.Now(),
	}
	return VolumeSurgeCrossover(ctx)
}

// TestVolumeSurgeCrossoverRequireSpikeHeldBlocksReversedSpike is the point
// of the 2026-09-15 requireSpikeHeld addition: volumeSurgeThenQuietCandles
// drifts price slightly DOWN after the spike (0.999x/day), so by day 5 it
// has already dipped below the spike day's own close -- requireSpikeHeld
// must refuse the entry there even though the spike is still within the
// window, while the default (false, unchanged shipped behavior) still
// enters regardless of the drift.
func TestVolumeSurgeCrossoverRequireSpikeHeldBlocksReversedSpike(t *testing.T) {
	c := volumeSurgeThenQuietCandles(5)

	if got := runVolumeSurgeCrossoverWithConfig(c, StrategyConfig{"volumeSpikeWindowDays": 10.0}); len(got.Targets) != 1 {
		t.Fatalf("requireSpikeHeld=false (default) should still enter despite the mild drift, got %+v", got.Targets)
	}
	if got := runVolumeSurgeCrossoverWithConfig(c, StrategyConfig{"volumeSpikeWindowDays": 10.0, "requireSpikeHeld": true}); len(got.Targets) != 0 {
		t.Fatalf("requireSpikeHeld=true should refuse once price is below the spike day's close, got %+v", got.Targets)
	}
}

// TestVolumeSurgeCrossoverRequireSpikeHeldAllowsStillHeldSpike confirms the
// filter isn't just blocking everything -- when price has stayed at/above
// the spike day's close, requireSpikeHeld=true must still allow the entry.
func TestVolumeSurgeCrossoverRequireSpikeHeldAllowsStillHeldSpike(t *testing.T) {
	c := volumeSurgeThenRisingCandles(5)

	if got := runVolumeSurgeCrossoverWithConfig(c, StrategyConfig{"volumeSpikeWindowDays": 10.0, "requireSpikeHeld": true}); len(got.Targets) != 1 {
		t.Fatalf("requireSpikeHeld=true should still enter when price has held at/above the spike close, got %+v", got.Targets)
	}
}
