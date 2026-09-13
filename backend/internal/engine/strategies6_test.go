package engine

// Tests for ConvictionBreakout (strategies6.go), the new strategy built
// 2026-09-14 out of the marketplace loss review. Locks in the three-signal
// entry gate (fresh high + volume + ATR extension all required, not any one
// alone) and the simple SMA exit.

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// oscillatingCloses builds a base-level series that moves by a small,
// alternating amount each day -- enough for SMA and ATR to be real, nonzero,
// computable numbers, without a directional drift of its own.
func oscillatingCloses(days int, start, upPct, downPct float64) []float64 {
	closes := make([]float64, 0, days)
	price := start
	for i := 0; i < days; i++ {
		if i%2 == 0 {
			price *= 1 + upPct/100
		} else {
			price *= 1 - downPct/100
		}
		closes = append(closes, price)
	}
	return closes
}

func TestConvictionBreakoutRequiresAllThreeSignals(t *testing.T) {
	closes := oscillatingCloses(60, 500, 1.0, 0.4)
	sma := marketdata.SMA(closes, 20)
	base := closesToCandles(closes)
	atr := marketdata.ATR(base, 20)
	if atr <= 0 {
		t.Fatalf("fixture produced a zero ATR")
	}

	// A close comfortably clearing the 4x ATR extension AND the 20-day high
	// -- but candles built from a flat Volume:1000 (closesToCandles' default)
	// never clears any volume multiple above 1.0, so volume confirmation is
	// the only missing leg here.
	extendedClose := sma + 5*atr
	candidateBase := append([]marketdata.Candle{}, base...)
	todayCandle := marketdata.Candle{
		Ts: candidateBase[len(candidateBase)-1].Ts + 86400000,
		Open: extendedClose, High: extendedClose, Low: extendedClose, Close: extendedClose, Volume: 1000,
	}
	candles := append(candidateBase, todayCandle)

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := ConvictionBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry without volume confirmation (extension+breakout alone shouldn't be enough), got %+v", tgt)
		}
	}

	// Same price action, but today's volume is a real 3x spike -- now all
	// three signals agree, and an entry should fire.
	todayCandle.Volume = 3000
	candles = append(candidateBase, todayCandle)
	ctx.Candles["TESTCO"] = candles

	result = ConvictionBreakout(ctx)
	entered := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected an entry once volume also confirms (all three signals present), got targets %+v", result.Targets)
	}
}

func TestConvictionBreakoutSkipsShallowExtension(t *testing.T) {
	closes := oscillatingCloses(60, 500, 1.0, 0.4)
	sma := marketdata.SMA(closes, 20)
	base := closesToCandles(closes)
	atr := marketdata.ATR(base, 20)
	if atr <= 0 {
		t.Fatalf("fixture produced a zero ATR")
	}

	// Only 1.5x ATR above the average -- clears a fresh high, but well short
	// of the 4x extension this strategy requires.
	shallowClose := sma + 1.5*atr
	candles := append([]marketdata.Candle{}, base...)
	candles = append(candles, marketdata.Candle{
		Ts: candles[len(candles)-1].Ts + 86400000,
		Open: shallowClose, High: shallowClose, Low: shallowClose, Close: shallowClose, Volume: 5000,
	})

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := ConvictionBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry on a shallow (1.5x ATR) extension under the 4x default, got %+v", tgt)
		}
	}
}

func TestConvictionBreakoutExitsBelowSMA(t *testing.T) {
	closes := oscillatingCloses(60, 500, 0.3, 0.3)
	sma := marketdata.SMA(closes, 20)
	base := closesToCandles(closes)

	belowSMA := sma * 0.95
	candles := append([]marketdata.Candle{}, base...)
	candles = append(candles, marketdata.Candle{
		Ts: candles[len(candles)-1].Ts + 86400000,
		Open: belowSMA, High: belowSMA, Low: belowSMA, Close: belowSMA, Volume: 1000,
	})

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: sma}},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := ConvictionBreakout(ctx)
	exited := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			exited = true
		}
	}
	if !exited {
		t.Fatalf("expected an exit once price closes back below its own %d-day average, got targets %+v", 20, result.Targets)
	}
}

func TestConvictionBreakoutHoldsAboveSMA(t *testing.T) {
	closes := oscillatingCloses(60, 500, 0.3, 0.3)
	sma := marketdata.SMA(closes, 20)
	base := closesToCandles(closes)

	aboveSMA := sma * 1.05
	candles := append([]marketdata.Candle{}, base...)
	candles = append(candles, marketdata.Candle{
		Ts: candles[len(candles)-1].Ts + 86400000,
		Open: aboveSMA, High: aboveSMA, Low: aboveSMA, Close: aboveSMA, Volume: 1000,
	})

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": candles},
		CurrentPositions: map[string]models.Position{"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: sma}},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := ConvictionBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected the position to be held while price stays above its own average, got exit: %+v", tgt)
		}
	}
}
