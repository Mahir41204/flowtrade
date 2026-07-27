// Package backtest replays a strategy's own rule logic (internal/engine's
// StrategyRegistry, unchanged) against the real daily bars this app has
// actually collected (internal/marketfeed) -- answering "does this
// strategy's ruleset have historically produced a positive return", which
// none of the 10 marketplace strategies had any evidence for before this.
//
// Two deliberate scope limits, both because building past them is a
// separate, larger project rather than because they were missed:
//
//  1. History depth. marketfeed.Collector keeps ~300 daily bars per symbol
//     (see its collectOnce, "300, not a rounder 250"), roughly the trailing
//     14 months -- there's no separate historical-backfill mechanism, this
//     package reads whatever's already in models.MarketBar. A strategy with
//     a long lookback (Momentum12_1 needs 260 days just to produce its
//     first signal) will show few or no trades in that short a window --
//     that's an honest reflection of the available data, not a bug to work
//     around by fabricating history.
//  2. No Risk Engine. A live/live-sim automation's actual fill differs from
//     a strategy's raw TargetPosition because internal/risk resizes,
//     rejects, or caps it. Running that full pipeline here would need a
//     real Automation/RiskSetting/Portfolio (or faithful stand-ins) and is
//     out of scope for this pass -- this package sizes directly off
//     TargetWeight * capital instead. A backtest result measures the
//     strategy's rule logic; it is not a prediction of live-account P&L.
package backtest

import (
	"fmt"
	"ruleforge/internal/engine"
	"ruleforge/internal/marketdata"
	"ruleforge/internal/marketfeed"
	"ruleforge/internal/models"
	"sort"
	"time"
)

const dailyBarInterval = "1day"

// maxBarsPerSymbol caps how much stored daily history loadUniverse asks
// for per symbol. 10000 trading days is ~40 years -- comfortably above
// what marketfeed.DeepBackfill can ever produce (it requests a 30y range
// from Yahoo; see yahoo.go's FetchMaxDailyHistory), so this is a safety
// ceiling, not an active limit on how much real history a backtest uses.
// Previously 400 (a leftover from before DeepBackfill existed, when the
// regular collector's ~300-bar rolling window was the only history any
// symbol had) -- that silently capped every backtest to its trailing ~1.5
// years regardless of how much deeper history had since been backfilled.
const maxBarsPerSymbol = 10000

// transactionCostBps is a flat round-trip-agnostic cost applied to every
// buy and sell's notional, standing in for brokerage + STT + slippage.
// Approximate on purpose (this app has no real cost-model input) --
// documented rather than hidden, see Result.Assumptions.
const transactionCostBps = 10.0 // 0.10%

// Config parameterizes one backtest run.
type Config struct {
	EngineKey string
	Capital   float64
	// StrategyConfigJSON is the strategy's own tunable-parameter overrides
	// (models.Strategy.Config, jsonb) -- the same value a live deployment
	// of this strategy would use, parsed with engine.ParseStrategyConfig.
	StrategyConfigJSON string
	// Windows is how many equal-length walk-forward periods to additionally
	// report alongside the full-period aggregate. 0 or 1 disables
	// windowing (aggregate only).
	Windows int
	// Universe is the candidate pool the strategy ranks over. Nil means the
	// full tracked NIFTY 50. Callers pass the SAME pool a deployment of this
	// strategy would get (engine.ResolveUniverse) -- a backtest that ranks
	// over 50 names while the live deployment ranks over the user's 6-stock
	// watchlist is not a test of the thing they're about to run.
	Universe []marketdata.Symbol
}

type Trade struct {
	Symbol   string
	Side     string // buy|sell
	Qty      float64
	Price    float64
	Date     time.Time
	PnL      float64 // only meaningful for sell
	HoldDays int     // only meaningful for sell
}

// PeriodResult is one simulated stretch of time -- either the full backtest
// (Result.Aggregate) or a single walk-forward slice of it (Result.Windows).
// Every period starts fresh (Config.Capital, no positions) even though the
// strategy's own signal generation sees full history regardless of where
// the period starts -- see the package doc comment.
type PeriodResult struct {
	Start, End     time.Time
	StartingEquity float64
	EndingEquity   float64
	CAGRPct        float64
	Sharpe         float64
	MaxDrawdownPct float64
	WinRatePct     float64
	TotalTrades    int
	AvgHoldDays    float64
	TradingDays    int
}

type Result struct {
	StrategyEngineKey string
	Aggregate         PeriodResult
	Windows           []PeriodResult
	BarsAvailable     int
	Assumptions       []string
}

// ErrNoUsableHistory means every symbol in the universe had fewer bars than
// the strategy needs to ever produce a signal -- there is nothing to
// backtest, not a bug in the harness.
var ErrNoUsableHistory = fmt.Errorf("backtest: no usable market history for this strategy yet")

// Run executes cfg against whatever real daily history marketfeed has
// stored. See the package doc comment for what this deliberately does not
// model.
func Run(cfg Config) (Result, error) {
	stratFn, ok := engine.StrategyRegistry[cfg.EngineKey]
	if !ok {
		return Result{}, fmt.Errorf("backtest: no strategy registered for engine key %q", cfg.EngineKey)
	}
	if cfg.Capital <= 0 {
		cfg.Capital = 100000
	}
	if len(cfg.Universe) == 0 {
		cfg.Universe = marketdata.NSESymbols
	}

	fullCandles, barsAvailable := loadUniverse()
	days := tradingDays(fullCandles)
	if len(days) < 2 {
		return Result{}, ErrNoUsableHistory
	}

	// dayCandles[i] is what the strategy would have seen AS OF days[i] --
	// full history up to and including that day, regardless of which
	// period (aggregate or a specific window) later replays it. This is
	// what makes walk-forward windows meaningful for a long-lookback
	// strategy: a window starting on day 200 still sees days 1-200 of
	// price history, it just only starts COUNTING P&L from day 200.
	dayCandles := snapshotPerDay(fullCandles, days)

	result := Result{
		StrategyEngineKey: cfg.EngineKey,
		BarsAvailable:     barsAvailable,
		Assumptions: []string{
			fmt.Sprintf("Fills at same-day close, %.2f%% transaction cost per trade, no slippage model beyond that.", transactionCostBps/100),
			"Position sizing is TargetWeight × capital directly -- the Risk Engine (position limits, correlation, drawdown caps) is not applied.",
			fmt.Sprintf("Backtest period is bounded by the %d real daily bars per symbol this app has collected (~%d trading days) -- not a multi-year history.", maxBarsPerSymbol, len(days)),
		},
	}

	strategyCfg := engine.ParseStrategyConfig(cfg.StrategyConfigJSON)

	result.Aggregate = simulate(stratFn, strategyCfg, cfg.Universe, dayCandles, days, 0, len(days), cfg.Capital)

	if cfg.Windows > 1 {
		windowSize := len(days) / cfg.Windows
		if windowSize < 5 {
			// Too little data to split meaningfully -- report the
			// aggregate only rather than N near-empty windows.
			return result, nil
		}
		for w := 0; w < cfg.Windows; w++ {
			start := w * windowSize
			end := start + windowSize
			if w == cfg.Windows-1 {
				end = len(days) // last window absorbs any remainder
			}
			result.Windows = append(result.Windows, simulate(stratFn, strategyCfg, cfg.Universe, dayCandles, days, start, end, cfg.Capital))
		}
	}

	return result, nil
}

// loadUniverse loads every NSE symbol's and asset class's full stored
// history once, converted to marketdata.Candle -- mirrors
// engine.buildUniverseCandles, but reads the FULL stored depth
// (maxBarsPerSymbol) instead of one tick's worth, and never falls back to
// the synthetic generator: a backtest running on fabricated prices would
// be worse than useless, it would be actively misleading.
func loadUniverse() (map[string][]marketdata.Candle, int) {
	out := make(map[string][]marketdata.Candle, len(marketdata.NSESymbols)+len(marketdata.AssetClasses))
	total := 0

	for _, sym := range marketdata.NSESymbols {
		bars, err := marketfeed.LoadBars(sym.Ticker, dailyBarInterval, maxBarsPerSymbol)
		if err != nil || len(bars) == 0 {
			continue
		}
		out[sym.Ticker] = candlesFromBars(bars)
		total += len(bars)
	}
	for _, a := range marketdata.AssetClasses {
		bars, err := marketfeed.LoadBars(a.FeedSymbol, dailyBarInterval, maxBarsPerSymbol)
		if err != nil || len(bars) == 0 {
			continue
		}
		out[a.Key] = candlesFromBars(bars)
		total += len(bars)
	}
	return out, total
}

func candlesFromBars(bars []models.MarketBar) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, len(bars))
	for _, b := range bars {
		out = append(out, marketdata.Candle{
			Ts: b.TS.UnixMilli(), Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume,
		})
	}
	return out
}

// tradingDays is the union of every symbol's bar timestamps, deduplicated
// and sorted ascending -- the day index the whole backtest steps through.
// A union (not one reference symbol's calendar) so a single symbol's
// vendor gap doesn't silently shrink the day index for every other symbol.
func tradingDays(universe map[string][]marketdata.Candle) []time.Time {
	seen := map[int64]bool{}
	var days []time.Time
	for _, candles := range universe {
		for _, c := range candles {
			if !seen[c.Ts] {
				seen[c.Ts] = true
				days = append(days, time.UnixMilli(c.Ts).UTC())
			}
		}
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	return days
}

// snapshotPerDay precomputes, for every day index, each symbol's candle
// slice truncated to "as of that day" -- cheap (re-slicing shares the
// underlying array) and lets both the aggregate run and every window reuse
// identical, correctly-scoped history without recomputing cursors per
// period.
func snapshotPerDay(universe map[string][]marketdata.Candle, days []time.Time) []map[string][]marketdata.Candle {
	cursor := make(map[string]int, len(universe))
	out := make([]map[string][]marketdata.Candle, len(days))

	for i, day := range days {
		dayMs := day.UnixMilli()
		snap := make(map[string][]marketdata.Candle, len(universe))
		for symbol, candles := range universe {
			c := cursor[symbol]
			for c < len(candles) && candles[c].Ts <= dayMs {
				c++
			}
			cursor[symbol] = c
			if c > 0 {
				snap[symbol] = candles[:c]
			}
		}
		out[i] = snap
	}
	return out
}
