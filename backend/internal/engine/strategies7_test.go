package engine

// Tests for the four strategies added in strategies7.go (2026-09-14 hunt).

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

func appendCandle(base []marketdata.Candle, price float64) []marketdata.Candle {
	out := append([]marketdata.Candle{}, base...)
	out = append(out, marketdata.Candle{
		Ts:     out[len(out)-1].Ts + 86400000,
		Open:   price, High: price, Low: price, Close: price, Volume: 1000,
	})
	return out
}

// --- VolatilityContractionBreakout -------------------------------------

func TestVolatilityContractionBreakoutEntersOnContractionAndBreakout(t *testing.T) {
	closes := make([]float64, 0, 70)
	price := 500.0
	for i := 0; i < 60; i++ {
		if i%2 == 0 {
			price *= 1.03
		} else {
			price *= 0.971
		}
		closes = append(closes, price)
	}
	for i := 0; i < 10; i++ {
		if i%2 == 0 {
			price *= 1.002
		} else {
			price *= 0.9982
		}
		closes = append(closes, price)
	}
	candles := closesToCandles(closes)

	// Breakout day: close comfortably above the 15-day high.
	donchHigh := marketdata.DonchianHigh(candles, 15)
	candles = appendCandle(candles, donchHigh*1.05)

	shortATR := marketdata.ATR(candles, 10)
	longATR := marketdata.ATR(candles, 30)
	if !(shortATR < longATR*0.85) {
		t.Fatalf("fixture doesn't isolate a contraction: shortATR=%.4f longATR=%.4f (want short < 0.85*long)", shortATR, longATR)
	}
	price = candles[len(candles)-1].Close
	if !(price > marketdata.DonchianHigh(candles, 15)) {
		t.Fatalf("fixture's final close %.2f doesn't clear its own 15-day high", price)
	}

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := VolatilityContractionBreakout(ctx)
	entered := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected an entry on contraction+breakout, got targets %+v", result.Targets)
	}
}

func TestVolatilityContractionBreakoutSkipsWithoutContraction(t *testing.T) {
	// Uniform-sized swings throughout -- short and long ATR stay close, no
	// contraction -- even though the final day still breaks out.
	closes := make([]float64, 0, 70)
	price := 500.0
	for i := 0; i < 70; i++ {
		if i%2 == 0 {
			price *= 1.02
		} else {
			price *= 0.981
		}
		closes = append(closes, price)
	}
	candles := closesToCandles(closes)
	donchHigh := marketdata.DonchianHigh(candles, 15)
	candles = appendCandle(candles, donchHigh*1.05)

	shortATR := marketdata.ATR(candles, 10)
	longATR := marketdata.ATR(candles, 30)
	if shortATR < longATR*0.85 {
		t.Fatalf("fixture unexpectedly isolates a contraction: shortATR=%.4f longATR=%.4f", shortATR, longATR)
	}

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := VolatilityContractionBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry without a genuine volatility contraction, got %+v", tgt)
		}
	}
}

// --- MomentumLeaderBreakout ----------------------------------------------

func TestMomentumLeaderBreakoutRequiresBothMomentumAndBreakout(t *testing.T) {
	// A strong trailing-63-day uptrend (well past the 15% threshold), then a
	// fresh 20-day-high breakout on the final day.
	closes := trendThenPullbackCloses(90, 0.6, 0, 0)
	candles := closesToCandles(closes)
	momRet := marketdata.TrailingReturn(closes, 63, 0)
	if momRet < 15.0 {
		t.Fatalf("fixture doesn't clear the momentum threshold: got %.1f%%", momRet)
	}
	donchHigh := marketdata.DonchianHigh(candles, 20)
	candles = appendCandle(candles, donchHigh*1.02)

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := MomentumLeaderBreakout(ctx)
	entered := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected an entry for a momentum leader making a fresh high, got targets %+v", result.Targets)
	}
}

func TestMomentumLeaderBreakoutSkipsWeakMomentum(t *testing.T) {
	// A flat/mildly-rising series with a fresh high, but nowhere near 15%
	// trailing 63-day momentum.
	closes := trendThenPullbackCloses(90, 0.05, 0, 0)
	candles := closesToCandles(closes)
	momRet := marketdata.TrailingReturn(closes, 63, 0)
	if momRet >= 15.0 {
		t.Fatalf("fixture unexpectedly clears the momentum threshold: got %.1f%%", momRet)
	}
	donchHigh := marketdata.DonchianHigh(candles, 20)
	candles = appendCandle(candles, donchHigh*1.02)

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := MomentumLeaderBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry without genuine leadership momentum, got %+v", tgt)
		}
	}
}

// --- BreakoutPersistence ---------------------------------------------------

// flatCloses returns a constant-price series -- used here (rather than a
// trending fixture) so the breakout LEVEL computed from early history stays
// exactly stable, and only the deliberately-appended days can ever sit
// above it. A mildly trending base risks the ambient trend itself already
// exceeding a level computed from an earlier window, which would satisfy
// the persistence check for the wrong reason.
func flatCloses(days int, price float64) []float64 {
	out := make([]float64, days)
	for i := range out {
		out[i] = price
	}
	return out
}

func TestBreakoutPersistenceRequiresConsecutiveCloses(t *testing.T) {
	candles := closesToCandles(flatCloses(50, 100))

	// 3 consecutive closes above the flat base -- persistence satisfied
	// today.
	candles = appendCandle(candles, 110)
	candles = appendCandle(candles, 111)
	candles = appendCandle(candles, 112)

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := BreakoutPersistence(ctx)
	entered := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected an entry after 3 consecutive closes above the breakout level, got targets %+v", result.Targets)
	}
}

func TestBreakoutPersistenceSkipsOnFirstDayAboveLevel(t *testing.T) {
	candles := closesToCandles(flatCloses(50, 100))

	// Only ONE day above the flat base so far -- persistence (3 days) not
	// yet satisfied.
	candles = appendCandle(candles, 110)

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := BreakoutPersistence(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry on the first day above the level (persistence not yet satisfied), got %+v", tgt)
		}
	}
}

// --- NarrowRangeBreakout ---------------------------------------------------

func TestNarrowRangeBreakoutEntersOnTightDayThenBreakout(t *testing.T) {
	// 25 days of a normal-ish range, ending with one unusually narrow day,
	// then a breakout above that narrow day's high.
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var candles []marketdata.Candle
	price := 200.0
	for i := 0; i < 25; i++ {
		high := price + 4
		low := price - 4
		candles = append(candles, marketdata.Candle{Ts: base.AddDate(0, 0, i).UnixMilli(), Open: price, High: high, Low: low, Close: price, Volume: 1000})
		price += 0.2
	}
	// Narrow day: range far tighter than the ~8-point average above.
	narrowHigh := price + 0.5
	narrowLow := price - 0.5
	candles = append(candles, marketdata.Candle{Ts: base.AddDate(0, 0, 25).UnixMilli(), Open: price, High: narrowHigh, Low: narrowLow, Close: price, Volume: 1000})

	avg := trailingRangeInclusive(candles, 20)
	if narrowHigh-narrowLow > avg*0.5 {
		t.Fatalf("fixture's narrow day (range %.2f) isn't tight enough against the average range %.2f", narrowHigh-narrowLow, avg)
	}

	breakoutClose := narrowHigh * 1.03
	candles = append(candles, marketdata.Candle{Ts: base.AddDate(0, 0, 26).UnixMilli(), Open: breakoutClose, High: breakoutClose, Low: breakoutClose, Close: breakoutClose, Volume: 1000})

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := NarrowRangeBreakout(ctx)
	entered := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected an entry on a narrow-day breakout, got targets %+v", result.Targets)
	}
}

func TestNarrowRangeBreakoutSkipsWideDayEvenOnBreakout(t *testing.T) {
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var candles []marketdata.Candle
	price := 200.0
	for i := 0; i < 25; i++ {
		high := price + 4
		low := price - 4
		candles = append(candles, marketdata.Candle{Ts: base.AddDate(0, 0, i).UnixMilli(), Open: price, High: high, Low: low, Close: price, Volume: 1000})
		price += 0.2
	}
	// A normal (not narrow) day -- range in line with the recent average.
	wideHigh := price + 4
	wideLow := price - 4
	candles = append(candles, marketdata.Candle{Ts: base.AddDate(0, 0, 25).UnixMilli(), Open: price, High: wideHigh, Low: wideLow, Close: price, Volume: 1000})

	avg := trailingRangeInclusive(candles, 20)
	if wideHigh-wideLow <= avg*0.5 {
		t.Fatalf("fixture's control day (range %.2f) is unexpectedly narrow against average %.2f", wideHigh-wideLow, avg)
	}

	breakoutClose := wideHigh * 1.03
	candles = append(candles, marketdata.Candle{Ts: base.AddDate(0, 0, 26).UnixMilli(), Open: breakoutClose, High: breakoutClose, Low: breakoutClose, Close: breakoutClose, Volume: 1000})

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}
	result := NarrowRangeBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry on a breakout from a normal (non-narrow) day, got %+v", tgt)
		}
	}
}
