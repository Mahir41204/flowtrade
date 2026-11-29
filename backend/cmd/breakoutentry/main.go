package main

// Temporary, not-committed research tool: tests two entry-side filters on
// Breakout Rider (donchian_breakout), leaving the exit rule byte-for-byte
// identical to the live strategy in every variant. Built after
// cmd/breakoutdiag found 186 trades (0% win rate, ~9-day holds, ~2.8% avg
// peak favorable move) that look like fast breakout failures, and
// cmd/breakoutsweep found that tuning the exit's ATR-stop distance doesn't
// fix it (and the apparent "fix" at 1.25x didn't survive a finer sweep --
// it was noise). This tests filtering the ENTRY instead:
//
//   - confirm2day: only enter if TODAY's close is a new N-day high AND
//     YESTERDAY's close was also a new N-day high as of yesterday (the
//     breakout has to persist a second day, not just tag the level once).
//   - volconfirm:  only enter if today's volume clears volumeMultiple times
//     its own N-day trailing average -- same filter and default (1.5x)
//     internal/engine/strategies2.go's existing VolumeConfirmedBreakout
//     strategy already uses, reused here for consistency.
//
// Each variant is registered under its own scratch engine key at runtime;
// internal/engine/strategies.go is never touched. Delete after use; never
// commit.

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
	keyConfirm2Day = "donchian_breakout_confirm2day_temp"
	keyVolConfirm  = "donchian_breakout_volconfirm_temp"
)

// donchianExit replicates engine.DonchianBreakout's isHeld branch exactly
// (strategies.go) -- every variant below shares this, unchanged, so only
// the entry condition differs between variants.
func donchianExit(ctx engine.StrategyContext, s marketdata.Symbol, c []marketdata.Candle, exitLen int, atrStopMult float64, targets *[]engine.TargetPosition) bool {
	pos, isHeld := ctx.CurrentPositions[s.Ticker]
	if !isHeld {
		return false
	}
	price := c[len(c)-1].Close
	atr := marketdata.ATR(c, 20)
	donchLow := marketdata.DonchianLow(c, exitLen)
	stopPrice := pos.AvgCost - atrStopMult*atr
	if price < donchLow || price < stopPrice {
		*targets = append(*targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
			Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low (%.2f) or its %.1fxATR stop (%.2f)", s.Ticker, price, exitLen, donchLow, atrStopMult, stopPrice),
			TriggeredRule: "breakout_exit"})
	}
	return true
}

func confirm2Day(ctx engine.StrategyContext) engine.StrategyResult {
	entryLen := ctx.Config.Int("entryChannel", 20)
	exitLen := ctx.Config.Int("exitChannel", 10)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 2.0)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.15)

	var targets []engine.TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < entryLen+3 {
			continue
		}
		if donchianExit(ctx, s, c, exitLen, atrStopMult, &targets) {
			continue
		}

		price := c[len(c)-1].Close
		donchHigh := marketdata.DonchianHigh(c, entryLen)
		if price <= donchHigh {
			continue
		}
		yesterdaySlice := c[:len(c)-1]
		yesterdayPrice := yesterdaySlice[len(yesterdaySlice)-1].Close
		yesterdayDonchHigh := marketdata.DonchianHigh(yesterdaySlice, entryLen)
		if yesterdayPrice <= yesterdayDonchHigh {
			continue // breakout didn't persist a second day -- skip
		}

		atr := marketdata.ATR(c, 20)
		if atr <= 0 {
			continue
		}
		stopPrice := price - atrStopMult*atr
		targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: maxSingleWeight, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f), confirmed for a 2nd day", s.Ticker, entryLen, price),
			TriggeredRule: "breakout_entry_confirmed"})
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

func volConfirm(ctx engine.StrategyContext) engine.StrategyResult {
	entryLen := ctx.Config.Int("entryChannel", 20)
	exitLen := ctx.Config.Int("exitChannel", 10)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 2.0)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.15)
	volMultiple := ctx.Config.Float("volumeMultiple", 1.5)

	var targets []engine.TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < entryLen+2 {
			continue
		}
		if donchianExit(ctx, s, c, exitLen, atrStopMult, &targets) {
			continue
		}

		price := c[len(c)-1].Close
		donchHigh := marketdata.DonchianHigh(c, entryLen)
		if price <= donchHigh {
			continue
		}
		todayVol := float64(c[len(c)-1].Volume)
		avgVol := marketdata.VolumeSMA(c[:len(c)-1], entryLen)
		if avgVol <= 0 || todayVol < avgVol*volMultiple {
			continue // breakout without volume confirmation -- skip
		}

		atr := marketdata.ATR(c, 20)
		if atr <= 0 {
			continue
		}
		stopPrice := price - atrStopMult*atr
		targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: maxSingleWeight, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f) on volume %.1fx average", s.Ticker, entryLen, price, todayVol/avgVol),
			TriggeredRule: "breakout_entry_volconfirmed"})
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	engine.StrategyRegistry[keyConfirm2Day] = confirm2Day
	engine.StrategyRegistry[keyVolConfirm] = volConfirm

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "donchian_breakout").First(&strat).Error; err != nil {
		panic(err)
	}

	variants := []backtest.Variant{
		{EngineKey: "donchian_breakout", ConfigJSON: strat.Config},
		{EngineKey: keyConfirm2Day, ConfigJSON: strat.Config},
		{EngineKey: keyVolConfirm, ConfigJSON: strat.Config},
	}
	labels := []string{"original", "confirm2day", "volconfirm(1.5x)"}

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
