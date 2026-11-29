package main

// Temporary, not-committed research tool: tests adding a hard per-trade
// loss cap UNDERNEATH Breakout Rider's existing exits (never replacing
// them -- the hard stop only fires if price has already blown through both
// the 10-day Donchian low AND the 2xATR stop without either one having
// caught it yet, which only happens on a gap). Entry is byte-for-byte
// identical to the live strategy in every variant.
//
// Built after cmd/breakoutdiag found AQYLON's -86.8% trade: an 87% adverse
// move before the existing exit (the 10-day low) finally caught it --
// almost certainly a gap, not a slow decline a daily-bar trailing stop
// could react to in time. A hard cap on how far price is allowed to fall
// below entry before force-exiting is the standard fix for that specific
// failure mode (gap risk), distinct from and complementary to the existing
// volatility-scaled/trailing exits.
//
// Delete after use; never commit.

import (
	"encoding/json"
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
)

const keyHardStop = "donchian_breakout_hardstop_temp"

func hardStopVariant(ctx engine.StrategyContext) engine.StrategyResult {
	entryLen := ctx.Config.Int("entryChannel", 20)
	exitLen := ctx.Config.Int("exitChannel", 10)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 2.0)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.15)
	hardStopPct := ctx.Config.Float("hardStopPct", 0.25) // fraction, e.g. 0.25 = 25%

	var targets []engine.TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < entryLen+2 {
			continue
		}
		price := c[len(c)-1].Close
		atr := marketdata.ATR(c, 20)
		donchHigh := marketdata.DonchianHigh(c, entryLen)
		donchLow := marketdata.DonchianLow(c, exitLen)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			stopPrice := pos.AvgCost - atrStopMult*atr
			hardFloor := pos.AvgCost * (1 - hardStopPct)
			switch {
			case price < hardFloor:
				targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its hard %.0f%% loss cap (%.2f) -- gap risk override", s.Ticker, price, hardStopPct*100, hardFloor),
					TriggeredRule: "breakout_exit_hardstop"})
			case price < donchLow || price < stopPrice:
				targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low (%.2f) or its %.1fxATR stop (%.2f)", s.Ticker, price, exitLen, donchLow, atrStopMult, stopPrice),
					TriggeredRule: "breakout_exit"})
			}
			continue
		}
		if atr <= 0 || price <= donchHigh {
			continue
		}
		stopPrice := price - atrStopMult*atr
		targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: maxSingleWeight, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f)", s.Ticker, entryLen, price),
			TriggeredRule: "breakout_entry"})
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	engine.StrategyRegistry[keyHardStop] = hardStopVariant

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "donchian_breakout").First(&strat).Error; err != nil {
		panic(err)
	}

	var base map[string]interface{}
	if err := json.Unmarshal([]byte(strat.Config), &base); err != nil {
		panic(err)
	}

	caps := []float64{1.0, 0.30, 0.25, 0.20, 0.15} // 1.0 = effectively disabled, the baseline
	labels := []string{"original(no cap)", "cap=30%", "cap=25%", "cap=20%", "cap=15%"}
	var variants []backtest.Variant
	for _, capPct := range caps {
		variant := map[string]interface{}{}
		for k, v := range base {
			variant[k] = v
		}
		variant["hardStopPct"] = capPct
		b, _ := json.Marshal(variant)
		variants = append(variants, backtest.Variant{EngineKey: keyHardStop, ConfigJSON: string(b)})
	}

	full, first, second, err := backtest.RunVariants(variants, backtest.Config{Capital: strat.MinCapital})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%-18s | %-40s | %-40s | %-40s\n", "variant", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-18s | %-40s | %-40s | %-40s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades")
	for i, label := range labels {
		fmt.Printf("%-18s | %s | %s | %s\n", label, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%5.2f%% %5.2f  %5.2f%% %5.1f%% %5d", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades)
}
