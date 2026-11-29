package main

// Temporary, not-committed one-off research script: backtests two variants
// of the Breakout Rider strategy (engine key "donchian_breakout") against the
// same real stored daily history via the existing internal/backtest harness.
//
//   - ORIGINAL exit (unchanged, engine.DonchianBreakout): close below the
//     trailing 10-day Donchian low, OR close below entry price minus
//     2x ATR(20) -- whichever hits first.
//   - MODIFIED exit (this file only, NOT engine.DonchianBreakout): close at
//     or below the average CLOSE of the 10 candles immediately BEFORE the
//     entry candle (a fixed floor, set once at entry -- "loss"), OR close at
//     or below the trailing 25-candle average close, recomputed every day
//     the position is held ("profit"). Whichever hits first.
//
// Entry rule is byte-for-byte identical in both (new N-day-high close
// breakout) -- only the exit differs. engine/strategies.go is NOT modified;
// the modified variant is registered under its own temporary engine key so
// backtest.Run can replay it through the unmodified harness untouched.
//
// Delete this file after use; never commit it.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
	"math"
)

const modifiedExitKey = "donchian_breakout_modified_exit_temp"

// donchianBreakoutModifiedExit mirrors engine.DonchianBreakout's entry logic
// exactly (see strategies.go) and only replaces the isHeld branch.
func donchianBreakoutModifiedExit(ctx engine.StrategyContext) engine.StrategyResult {
	entryLen := ctx.Config.Int("entryChannel", 20)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.15)

	var targets []engine.TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < entryLen+2 {
			continue
		}
		price := c[len(c)-1].Close
		donchHigh := marketdata.DonchianHigh(c, entryLen)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			entryIdx := findEntryIndex(c, pos.AvgCost)
			if entryIdx < 0 {
				// Can't locate the entry candle (shouldn't happen -- this
				// strategy never averages into an existing position, so
				// AvgCost is always exactly some earlier candle's close).
				// Conservatively hold rather than exit on bad data.
				continue
			}
			lossLevel := avgClose(c[:entryIdx], 10)
			profitLevel := avgClose(c, 25)

			switch {
			case price <= lossLevel:
				targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, at/below the fixed 10-candle pre-entry avg close stop (%.2f)", s.Ticker, price, lossLevel),
					TriggeredRule: "breakout_exit_modified_loss"})
			case price <= profitLevel:
				targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, at/below its trailing 25-candle avg close (%.2f)", s.Ticker, price, profitLevel),
					TriggeredRule: "breakout_exit_modified_profit"})
			}
			continue
		}

		if price <= donchHigh {
			continue
		}
		targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: maxSingleWeight,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f)", s.Ticker, entryLen, price),
			TriggeredRule: "breakout_entry"})
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// findEntryIndex locates the candle this position was opened on. This
// strategy fills a position in one lump sum and never averages into it while
// held (engine.DonchianBreakout and the modified variant above both only
// ever emit TargetWeight=0 for a held symbol, never a resize), so
// pos.AvgCost is always exactly equal to some earlier candle's Close --
// scanning backward from today finds it directly without needing separate
// entry-date bookkeeping threaded through the stateless StrategyFunc
// signature.
func findEntryIndex(c []marketdata.Candle, avgCost float64) int {
	for i := len(c) - 1; i >= 0; i-- {
		if math.Abs(c[i].Close-avgCost) < 1e-6 {
			return i
		}
	}
	return -1
}

// avgClose averages the Close of the last n candles in c (or all of c if
// shorter than n).
func avgClose(c []marketdata.Candle, n int) float64 {
	if len(c) == 0 {
		return 0
	}
	if n > len(c) {
		n = len(c)
	}
	var sum float64
	for i := len(c) - n; i < len(c); i++ {
		sum += c[i].Close
	}
	return sum / float64(n)
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	engine.StrategyRegistry[modifiedExitKey] = donchianBreakoutModifiedExit

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "donchian_breakout").First(&strat).Error; err != nil {
		panic(fmt.Sprintf("could not load Breakout Rider strategy row: %v", err))
	}
	fmt.Printf("Loaded %q  capital=%.0f  config=%s\n\n", strat.Name, strat.MinCapital, strat.Config)

	origResult, modResult, err := backtest.RunPair("donchian_breakout", modifiedExitKey, backtest.Config{
		Capital:            strat.MinCapital,
		StrategyConfigJSON: strat.Config,
	})
	if err != nil {
		panic(fmt.Sprintf("backtest failed: %v", err))
	}

	printResult("ORIGINAL  (10-day Donchian low  OR  2x ATR stop)", origResult)
	printResult("MODIFIED  (fixed pre-entry 10-candle avg close  OR  trailing 25-candle avg close)", modResult)

	fmt.Printf("\n%-16s %14s %14s\n", "Metric", "Original", "Modified")
	a, b := origResult.Aggregate, modResult.Aggregate
	fmt.Printf("%-16s %13.2f%% %13.2f%%\n", "CAGR", a.CAGRPct, b.CAGRPct)
	fmt.Printf("%-16s %14.2f %14.2f\n", "Sharpe", a.Sharpe, b.Sharpe)
	fmt.Printf("%-16s %13.2f%% %13.2f%%\n", "Max Drawdown", a.MaxDrawdownPct, b.MaxDrawdownPct)
	fmt.Printf("%-16s %13.2f%% %13.2f%%\n", "Win Rate", a.WinRatePct, b.WinRatePct)
	fmt.Printf("%-16s %14d %14d\n", "Total Trades", a.TotalTrades, b.TotalTrades)
	fmt.Printf("%-16s %14.1f %14.1f\n", "Avg Hold Days", a.AvgHoldDays, b.AvgHoldDays)
	fmt.Printf("%-16s %14.0f %14.0f\n", "Ending Equity", a.EndingEquity, b.EndingEquity)
}

func printResult(label string, r backtest.Result) {
	a := r.Aggregate
	fmt.Printf("=== %s ===\n", label)
	fmt.Printf("Period:        %s to %s (%d bars, %d bars available)\n", a.Start.Format("2 Jan 2006"), a.End.Format("2 Jan 2006"), a.TradingDays, r.BarsAvailable)
	fmt.Printf("Starting/End:  %.0f -> %.0f\n", a.StartingEquity, a.EndingEquity)
	fmt.Printf("CAGR:          %.2f%%\n", a.CAGRPct)
	fmt.Printf("Sharpe:        %.2f\n", a.Sharpe)
	fmt.Printf("Max Drawdown:  %.2f%%\n", a.MaxDrawdownPct)
	fmt.Printf("Win Rate:      %.2f%%\n", a.WinRatePct)
	fmt.Printf("Total Trades:  %d\n", a.TotalTrades)
	fmt.Printf("Avg Hold Days: %.1f\n\n", a.AvgHoldDays)
}
