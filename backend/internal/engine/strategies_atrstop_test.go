package engine

// Regression tests locking in the 2026-09-13 ATR-stop-tightening review:
// MAStackRangeBreakout (atrStopMultiple 2.0->1.5), MAStackReversalLongOnly
// (2.0->1.0), and ATRChannelBreakout (atrMultiple 2.0->3.0). Each fixture
// isolates the changed threshold from the strategy's OTHER exit/entry legs
// (mid-cross, full bearish stack) by using a pure uptrend with no pullback,
// so price is never below its own mid average and the stack is never
// bearish -- only the ATR-based leg under test can fire.

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

func TestMAStackRangeBreakoutTighterATRStop(t *testing.T) {
	closes := trendThenPullbackCloses(150, 0.1, 0, 0)
	c := closesToCandles(closes)
	price := closes[len(closes)-1]
	fast := marketdata.SMA(closes, 8)
	mid := marketdata.SMA(closes, 34)
	slow := marketdata.SMA(closes, 50)
	atr := marketdata.ATR(c, atrStopPeriod)

	if !(fast > mid && mid > slow) {
		t.Fatalf("fixture is not a bullish stack: fast=%.4f mid=%.4f slow=%.4f", fast, mid, slow)
	}
	if !(price >= mid) {
		t.Fatalf("fixture price %.4f is below its own mid average %.4f -- would trip the mid-cross exit instead of the ATR stop", price, mid)
	}
	if atr <= 0 {
		t.Fatalf("fixture produced a zero ATR, can't test a multiple of it")
	}

	// avgCost placed 1.7x ATR above price -- past the new 1.5x default (exits)
	// but short of the old 2.0x default (would not have exited).
	avgCost := price + 1.7*atr

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: avgCost}},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := MAStackRangeBreakout(ctx)
	exited := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			exited = true
		}
	}
	if !exited {
		t.Fatalf("expected the new 1.5x ATR-stop default to exit a position 1.7x ATR underwater, got targets %+v", result.Targets)
	}

	ctx.Config = StrategyConfig{"atrStopMultiple": float64(2.0)}
	resultOld := MAStackRangeBreakout(ctx)
	for _, tgt := range resultOld.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			t.Fatalf("expected the old 2.0x ATR-stop default NOT to exit a position only 1.7x ATR underwater, got exit: %+v", tgt)
		}
	}
}

func TestMAStackReversalLongOnlyTighterATRStop(t *testing.T) {
	closes := trendThenPullbackCloses(220, 0.1, 0, 0)
	c := closesToCandles(closes)
	price := closes[len(closes)-1]
	fast := marketdata.SMA(closes, 8)
	mid := marketdata.SMA(closes, 34)
	slow := marketdata.SMA(closes, 50)
	atr := marketdata.ATR(c, atrStopPeriod)

	if !(fast > mid && mid > slow) {
		t.Fatalf("fixture is not a bullish stack: fast=%.4f mid=%.4f slow=%.4f", fast, mid, slow)
	}
	if !(price >= mid) {
		t.Fatalf("fixture price %.4f is below its own mid average %.4f -- would trip the mid-cross exit instead of the ATR stop", price, mid)
	}
	if atr <= 0 {
		t.Fatalf("fixture produced a zero ATR, can't test a multiple of it")
	}

	// avgCost placed 1.3x ATR above price -- past the new 1.0x default (exits)
	// but short of the old 2.0x default (would not have exited).
	avgCost := price + 1.3*atr

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": c},
		CurrentPositions: map[string]models.Position{"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: avgCost}},
		Exitable:         map[string]bool{"TESTCO": true},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := MAStackReversalLongOnly(ctx)
	exited := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			exited = true
		}
	}
	if !exited {
		t.Fatalf("expected the new 1.0x ATR-stop default to exit a position 1.3x ATR underwater, got targets %+v", result.Targets)
	}

	ctx.Config = StrategyConfig{"atrStopMultiple": float64(2.0)}
	resultOld := MAStackReversalLongOnly(ctx)
	for _, tgt := range resultOld.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			t.Fatalf("expected the old 2.0x ATR-stop default NOT to exit a position only 1.3x ATR underwater, got exit: %+v", tgt)
		}
	}
}

func TestATRChannelBreakoutRequiresLargerExtension(t *testing.T) {
	// A mildly oscillating base (not a smooth trend) so ATR is a real,
	// nonzero number distinct from the plain day-to-day drift.
	closes := make([]float64, 0, 60)
	price := 500.0
	for i := 0; i < 60; i++ {
		if i%2 == 0 {
			price *= 1.01
		} else {
			price *= 0.996
		}
		closes = append(closes, price)
	}
	baseCandles := closesToCandles(closes)
	sma := marketdata.SMA(closes, 20)
	atrBase := marketdata.ATR(baseCandles, 20)
	if atrBase <= 0 {
		t.Fatalf("fixture produced a zero base ATR, can't test a multiple of it")
	}

	// Solve for a next-day close placing price at exactly targetMult times
	// the RESULTING (post-appended) ATR above the RESULTING SMA. Both the
	// 20-day SMA and the 20-day ATR include this new bar once appended, so
	// this iterates rather than solving in closed form -- a few rounds
	// converges since one new value only moves a 20-sample average a little.
	solveTodayClose := func(targetMult float64) (float64, []marketdata.Candle) {
		guess := sma + targetMult*atrBase
		var candles []marketdata.Candle
		for i := 0; i < 25; i++ {
			candles = append([]marketdata.Candle{}, baseCandles...)
			candles = append(candles, marketdata.Candle{
				Ts: candles[len(candles)-1].Ts + 86400000,
				Open: guess, High: guess, Low: guess, Close: guess, Volume: 1000,
			})
			allCloses := marketdata.Closes(candles)
			newSMA := marketdata.SMA(allCloses, 20)
			newATR := marketdata.ATR(candles, 20)
			nextGuess := newSMA + targetMult*newATR
			if abs(nextGuess-guess) < 0.0001 {
				guess = nextGuess
				break
			}
			guess = nextGuess
		}
		candles = append([]marketdata.Candle{}, baseCandles...)
		candles = append(candles, marketdata.Candle{
			Ts: candles[len(candles)-1].Ts + 86400000,
			Open: guess, High: guess, Low: guess, Close: guess, Volume: 1000,
		})
		return guess, candles
	}

	todayClose, candles := solveTodayClose(2.5)
	allCloses := marketdata.Closes(candles)
	finalSMA := marketdata.SMA(allCloses, 20)
	finalATR := marketdata.ATR(candles, 20)
	if finalATR <= 0 {
		t.Fatalf("solved fixture produced a zero ATR")
	}
	actualMult := (todayClose - finalSMA) / finalATR
	if !(actualMult > 2.0 && actualMult < 3.0) {
		t.Fatalf("fixture solve didn't land between 2x and 3x ATR: got %.3fx (sma=%.2f atr=%.2f close=%.2f)", actualMult, finalSMA, finalATR, todayClose)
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

	result := ATRChannelBreakout(ctx)
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" {
			t.Fatalf("expected no entry at a %.2fx ATR extension under the new 3.0x default, got %+v", actualMult, tgt)
		}
	}

	ctx.Config = StrategyConfig{"atrMultiple": float64(2.0)}
	resultOld := ATRChannelBreakout(ctx)
	entered := false
	for _, tgt := range resultOld.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("expected explicit atrMultiple=2.0 (the old default) to still enter at a %.2fx extension, got no targets", actualMult)
	}
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}
