package main

// Temporary, not-committed verification tool: compares the OLD (pre-fix)
// exit logic against the NOW-LIVE (fixed) engine.MAStackDirectEntry, to show
// the real backtest impact of correcting stackExitSignal (internal/engine/
// strategies4.go) to exit on ANY non-bullish stack mismatch, not just a full
// bearish reversal -- per an explicit user request. The OLD variant is
// reimplemented standalone here (not by reverting the real file) so the
// live, now-fixed code is what actually ships regardless of this check.
// Delete after use; never commit.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
)

const (
	atrStopPeriod = 20
	keyOldExit    = "ma_stack_direct_entry_oldexit_temp"
)

func maStackOld(closes []float64, fastLen, midLen, slowLen int) (bullish, bearish bool) {
	if len(closes) < slowLen {
		return false, false
	}
	fast := marketdata.SMA(closes, fastLen)
	mid := marketdata.SMA(closes, midLen)
	slow := marketdata.SMA(closes, slowLen)
	return fast > mid && mid > slow, fast < mid && mid < slow
}

func oldExitSignal(closes []float64, c []marketdata.Candle, avgCost float64, fastLen, midLen, slowLen int, atrStopMult float64) bool {
	price := closes[len(closes)-1]
	mid := marketdata.SMA(closes, midLen)
	_, bearish := maStackOld(closes, fastLen, midLen, slowLen)
	atr := marketdata.ATR(c, atrStopPeriod)
	stopPrice := avgCost - atrStopMult*atr
	switch {
	case price < mid, bearish, atr > 0 && price < stopPrice:
		return true
	}
	return false
}

func oldVariant(ctx engine.StrategyContext) engine.StrategyResult {
	fastLen := ctx.Config.Int("fastLength", 8)
	midLen := ctx.Config.Int("midLength", 34)
	slowLen := ctx.Config.Int("slowLength", 50)
	volMultiple := ctx.Config.Float("volumeMultiple", 2.0)
	volLookback := ctx.Config.Int("volumeLookback", 20)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 2.0)
	posSize := ctx.Config.Float("positionSize", 0.12)
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []engine.TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < slowLen+volLookback+2 {
			continue
		}
		closes := marketdata.Closes(c)
		bullish, _ := maStackOld(closes, fastLen, midLen, slowLen)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if oldExitSignal(closes, c, pos.AvgCost, fastLen, midLen, slowLen, atrStopMult) {
				targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0, TriggeredRule: "old_exit"})
			}
			continue
		}
		if heldCount >= maxPositions || !bullish {
			continue
		}
		bullishYest, _ := maStackOld(closes[:len(closes)-1], fastLen, midLen, slowLen)
		if bullishYest {
			continue
		}
		todayVol := float64(c[len(c)-1].Volume)
		avgVol := marketdata.VolumeSMA(c[:len(c)-1], volLookback)
		if avgVol <= 0 || todayVol < avgVol*volMultiple {
			continue
		}
		today := c[len(c)-1]
		atr := marketdata.ATR(c, atrStopPeriod)
		stopPrice := today.Close - atrStopMult*atr
		targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: posSize, StopLossPrice: &stopPrice, TriggeredRule: "old_entry"})
		heldCount++
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	engine.StrategyRegistry[keyOldExit] = oldVariant

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "ma_stack_direct_entry").First(&strat).Error; err != nil {
		panic(err)
	}
	fmt.Printf("Loaded %q  capital=%.0f  config=%s\n\n", strat.Name, strat.MinCapital, strat.Config)

	variants := []backtest.Variant{
		{EngineKey: keyOldExit, ConfigJSON: strat.Config},
		{EngineKey: "ma_stack_direct_entry", ConfigJSON: strat.Config},
	}
	labels := []string{"OLD (bearish-only exit)", "NEW (any-mismatch exit, now live)"}

	full, first, second, err := backtest.RunVariants(variants, backtest.Config{Capital: strat.MinCapital})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%-34s | %-40s | %-40s | %-40s\n", "variant", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-34s | %-40s | %-40s | %-40s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades")
	for i, label := range labels {
		fmt.Printf("%-34s | %s | %s | %s\n", label, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%5.2f%% %5.2f  %5.2f%% %5.1f%% %5d", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades)
}
