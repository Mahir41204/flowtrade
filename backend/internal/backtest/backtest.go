// Package backtest replays a strategy's own rule logic (internal/engine's
// StrategyRegistry, unchanged) against the real daily bars this app has
// actually collected (internal/marketfeed) -- answering "does this
// strategy's ruleset have historically produced a positive return", which
// none of the marketplace strategies had any evidence for before this
// package existed.
//
// One deliberate scope limit, because building past it is a separate,
// larger project rather than because it was missed:
//
//  1. No Risk Engine. A live/live-sim automation's actual fill differs from
//     a strategy's raw TargetPosition because internal/risk resizes,
//     rejects, or caps it. Running that full pipeline here would need a
//     real Automation/RiskSetting/Portfolio (or faithful stand-ins) and is
//     out of scope for this pass -- this package sizes directly off
//     TargetWeight * capital instead. A backtest result measures the
//     strategy's rule logic; it is not a prediction of live-account P&L.
package backtest

import (
	"flowtrade/internal/config"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"fmt"
	"sort"
	"time"
)

// isFuturesRun reports whether a Config targets the single-stock futures
// universe.
func isFuturesRun(c Config) bool { return c.Instrument == "futures" }

const dailyBarInterval = "1day"

// maxBarsPerSymbol caps how much stored daily history loadUniverse asks for
// per symbol. Deliberately NOT raised to match livemarket.deepBackfillRange
// (widened to 15 years / ~3707 bars on 2026-08-29, see that constant's own
// doc comment for the resource story behind that change) -- this is a
// separate decision than "how much history gets fetched and stored":
// raising it would make every backtest sweep read up to ~4x more bars per
// symbol, directly lengthening the daily sweep's compute time and changing
// every strategy's marketplace-facing CAGR/Sharpe/Max DD numbers, which
// wasn't asked for alongside the storage-side change. 900 trading days
// (~3.6 years) stays a safety ceiling, not an active limit on how much real
// history a backtest uses today -- raise it only as its own explicit
// decision. Was 1500 (~6 years, an initial 5-year target) briefly, then
// 10000 (~40 years, a safety ceiling for the old unbounded-history fetch);
// before THAT it was 400 (a leftover from before DeepBackfill existed, when
// the regular collector's ~300-bar rolling window was the only history any
// symbol had) -- that silently capped every backtest to its trailing ~1.5
// years regardless of how much deeper history had since been backfilled.
const maxBarsPerSymbol = 900

// maxReplayDays caps how many trading days one backtest replays. ~15 years
// spans several full market cycles -- comfortably enough to judge a strategy
// -- while keeping a synchronous request's CPU cost bounded regardless of how
// much history DeepBackfill has accumulated. History beyond this still loads
// (so long-lookback signals see their full window at the start); it just
// isn't stepped through.
const maxReplayDays = 15 * 252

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
	// Timeframe/CustomTimeframeDays resample the loaded daily bars before
	// replay, via the exact same engine.ResampleForTimeframe a live/paper
	// deployment on a coarser timeframe already uses (models.Automation.
	// Timeframe) -- empty/"1day" is the identity, unchanged behavior for
	// every existing caller. A strategy's "8-day" moving average becomes an
	// 8-WEEK one on "1week", same as it would for a real deployment set to
	// that timeframe; that's the whole point of asking for this.
	Timeframe           string
	CustomTimeframeDays int
	// Instrument is "" / "equity" (the only behaviour before this field) or
	// "futures". A futures run ranks over marketdata.FUTSymbols (the
	// continuous "-FUT" series), floors every target quantity to a whole
	// exchange lot, and prices positions at full contract value (no SPAN
	// margin / leverage / daily MTM) -- see the assumptions Run attaches.
	Instrument string
	// RollOffsetDays is recorded in the run's assumptions (how the continuous
	// series was stitched); it does not change replay, only disclosure.
	RollOffsetDays int
}

type Trade struct {
	Symbol   string    `json:"symbol"`
	Side     string    `json:"side"` // buy|sell
	Qty      float64   `json:"qty"`
	Price    float64   `json:"price"`
	Date     time.Time `json:"date"`
	PnL      float64   `json:"pnl"`       // only meaningful for sell
	HoldDays int       `json:"hold_days"` // only meaningful for sell
	// EntryDate/EntryPrice are only meaningful for a sell -- the date the
	// position being closed was originally opened (from flat) and its
	// average cost at the moment of this sell. Populated from the same
	// openedAt/AvgCost bookkeeping simulate() already keeps for HoldDays/PnL,
	// not recomputed -- exact, not derived by subtracting HoldDays from Date.
	// The one consumer is persist.go's updateExampleTrades, which needs a
	// real entry point to chart alongside the exit for the admin Strategy
	// Guide's win/loss examples.
	EntryDate  time.Time `json:"entry_date"`
	EntryPrice float64   `json:"entry_price"`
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
	// Trades is every individual fill this period generated, in chronological
	// order -- populated by summarize() but not read by RunAndPersist (which
	// only pulls the aggregate stats above into models.BacktestRun/
	// BacktestWindowResult) and not reachable through the public
	// POST .../backtest response (BacktestHandler.Run returns the persisted
	// DB rows, never this struct directly). The one consumer is
	// BacktestHandler.ExampleTrades, an admin-only endpoint that calls Run
	// directly to chart real entry/exit points for the admin strategy guide
	// -- see that handler's own doc comment.
	Trades []Trade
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

// ErrNotBacktestable means this harness cannot honestly price the strategy.
// Distinct from ErrNoUsableHistory: there is plenty of data, it's the wrong
// SHAPE of data, and no amount of collecting more will fix it. Which
// strategies, and why, is models.BacktestUnsupported -- kept there rather
// than here because the seed needs the same fact to mark the marketplace row
// before a user ever clicks Run.
var ErrNotBacktestable = fmt.Errorf("backtest: this strategy cannot be evaluated by a daily-bar backtest")

// Run executes cfg against whatever real daily history marketfeed has
// stored. See the package doc comment for what this deliberately does not
// model.
func Run(cfg Config) (Result, error) {
	stratFn, ok := engine.StrategyRegistry[cfg.EngineKey]
	if !ok {
		return Result{}, fmt.Errorf("backtest: no strategy registered for engine key %q", cfg.EngineKey)
	}
	if why, refuse := models.BacktestUnsupportedReason(cfg.EngineKey); refuse {
		return Result{}, fmt.Errorf("%w: %s", ErrNotBacktestable, why)
	}
	if cfg.Capital <= 0 {
		cfg.Capital = 100000
	}
	futures := isFuturesRun(cfg)
	if len(cfg.Universe) == 0 {
		if futures {
			cfg.Universe = marketdata.FUTSymbols
		} else {
			cfg.Universe = marketdata.NSESymbols
		}
	}
	if futures {
		// A single stock-futures lot is often Rs.3-20 lakh, so an ordinary
		// MinCapital-sized run can't afford even one contract.
		floor := config.AppConfig.FuturesMinCapital
		if floor <= 0 {
			floor = 300000 // LoadConfig's default; fallback when config wasn't loaded
		}
		if floor > cfg.Capital {
			cfg.Capital = floor
		}
	}

	// lotSizeOf is nil for an equity run (targetQty stays un-rounded, so the
	// output is byte-identical to before this feature); non-nil for futures,
	// where every target is floored to a whole exchange lot for the replay
	// day, using the lot size that was actually in force then.
	var lotSizeOf func(symbol string, day time.Time) float64
	if futures {
		lotSizeOf = func(symbol string, day time.Time) float64 {
			return marketdata.LotSizeAsOf(symbol, day)
		}
	}

	fullCandles, barsAvailable := loadUniverse(cfg.Universe, !futures)
	// Resampling BEFORE tradingDays/simulate ever see the candles is what
	// makes this work with zero changes to either: both walk fullCandles by
	// timestamp, never by daily-specific assumptions (see simulate's own
	// doc comment on its cursor), so a strategy's "8-day" moving average
	// genuinely becomes an 8-WEEK one against resampled weekly bars, same
	// as a live deployment on that timeframe would see.
	fullCandles = engine.ResampleForTimeframe(fullCandles, cfg.Timeframe, cfg.CustomTimeframeDays)
	days := tradingDays(fullCandles)
	if len(days) < 2 {
		return Result{}, ErrNoUsableHistory
	}
	ppy := periodsPerYear(cfg.Timeframe)

	// Bound the replay. DeepBackfill can leave decades of daily history for an
	// old listing, and the cost here is O(days x universe x strategy work) per
	// window -- unbounded, on a synchronous request. The most recent
	// maxReplayDays are also the most decision-relevant; a 1996 regime tells a
	// prospective deployer very little.
	truncated := 0
	if len(days) > maxReplayDays {
		truncated = len(days) - maxReplayDays
		days = days[truncated:]
	}

	timeframeLabel := cfg.Timeframe
	if timeframeLabel == "" {
		timeframeLabel = "1day"
	}
	roundingAssumption := "Quantities are not rounded to whole shares here, unlike live execution -- a real fill is floored to whole shares, so real position sizes are marginally smaller."
	if futures {
		roundingAssumption = "Quantities are floored to whole exchange lots (per-stock, using the lot size in force on each replay day)."
	}
	assumptions := []string{
		fmt.Sprintf("Signals use completed %s bars and fill at the next available bar open; %.2f%% transaction cost per trade, no slippage model beyond that.", barWord(cfg.Timeframe), transactionCostBps/100),
		"StopLossPrice exits use daily OHLC bars: a gap through the stop fills at the bar open; otherwise a low touching the stop fills at the stop price. Invalid OHLC bars do not trigger stops. This is a daily-bar approximation and does not model intraday order sequence or stop-limit non-fills.",
		"Position sizing is TargetWeight × capital directly -- the Risk Engine (position limits, correlation, drawdown caps) is not applied.",
		roundingAssumption,
		fmt.Sprintf("Sharpe is excess return over a %.1f%% assumed annual risk-free rate.", engine.DefaultRiskFreeAnnualPct),
		replayWindowAssumption(days, truncated, cfg.Timeframe),
		fmt.Sprintf("Ranked over a %d-symbol universe -- the same pool a deployment for this user would get.", len(cfg.Universe)),
	}
	if futures {
		assumptions = append(assumptions,
			"Futures positions tie up full contract value (price × lot size × lots) as cash -- no SPAN margin, no leverage, no daily mark-to-market. Modelled as buying the underlying in lot-size chunks.",
			fmt.Sprintf("Continuous back-adjusted near-month series, ratio-adjusted at each monthly roll %d session(s) before expiry. Roll-day bid/ask and roll slippage are not modelled.", cfg.RollOffsetDays),
			"Long-only -- short signals are not represented.",
		)
	}
	if timeframeLabel != "1day" {
		assumptions = append(assumptions, fmt.Sprintf("Resampled to %s bars before replay -- every moving average/lookback a strategy computes is in %s units, not daily.", timeframeLabel, barWord(cfg.Timeframe)))
	}
	result := Result{
		StrategyEngineKey: cfg.EngineKey,
		BarsAvailable:     barsAvailable,
		Assumptions:       assumptions,
	}

	strategyCfg := engine.ParseStrategyConfig(cfg.StrategyConfigJSON)

	result.Aggregate = simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, 0, len(days), cfg.Capital, ppy, lotSizeOf)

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
			result.Windows = append(result.Windows, simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, start, end, cfg.Capital, ppy, lotSizeOf))
		}
	}

	return result, nil
}

// replayWindowAssumption describes the period actually stepped through, and
// says so explicitly when older history was left out -- a silently truncated
// window would read as "this is all the history there is".
func replayWindowAssumption(days []time.Time, truncated int, timeframe string) string {
	unit := barWord(timeframe)
	base := fmt.Sprintf("Replayed over %d %s bars (%s to %s).",
		len(days), unit, days[0].Format("2 Jan 2006"), days[len(days)-1].Format("2 Jan 2006"))
	if truncated > 0 {
		base += fmt.Sprintf(" %d earlier %s bars of available history were not replayed (capped at the most recent %d).",
			truncated, unit, maxReplayDays)
	}
	return base
}

// barWord names the bar unit Assumptions text should use -- "trading day"
// unchanged for every caller that never set Config.Timeframe (the default,
// pre-existing wording), or the calendar bucket name for a resampled run.
func barWord(timeframe string) string {
	switch timeframe {
	case "1week":
		return "week"
	case "1month":
		return "month"
	case "3month":
		return "quarter"
	case "6month":
		return "half-year"
	case "1year":
		return "year"
	case "custom":
		return "custom-bucket"
	default:
		return "trading day"
	}
}

// periodsPerYear returns how many bars of a given timeframe occur in a
// calendar year, on average -- annualizes Sharpe's per-bar mean/stddev
// (see simulate/summarize). 252 (the conventional NSE trading-day count)
// is unchanged for every caller that never set Config.Timeframe. "custom"
// keeps 252 too: its own bar length is user-chosen and genuinely variable,
// and 252 is the closest still-sane default rather than guessing wrong in
// a specific direction.
func periodsPerYear(timeframe string) float64 {
	switch timeframe {
	case "1week":
		return 365.25 / 7
	case "1month":
		return 12
	case "3month":
		return 4
	case "6month":
		return 2
	case "1year":
		return 1
	default:
		return tradingDaysPerYear
	}
}

// loadUniverse loads full stored history for exactly the symbols this
// backtest can actually consider -- universe (cfg.Universe, already resolved
// by the caller to either the full tracked index or a narrower
// watchlist/custom pool -- see Run's own default-fill) plus every asset
// class unconditionally, since fixed-sleeve strategies (Permanent
// Portfolio, ...) read ctx.Candles[AssetDomesticEquity] etc. directly,
// never through ctx.Universe. Mirrors engine.buildUniverseCandles, but
// reads the FULL stored depth (maxBarsPerSymbol) instead of one tick's
// worth, and never falls back to the synthetic generator: a backtest
// running on fabricated prices would be worse than useless, it would be
// actively misleading.
//
// Scoped to `universe` rather than always loading marketdata.NSESymbols in
// full: a backtest for a 3-stock custom automation has no use for the other
// ~500 symbols' history, and at the NIFTY 500 scale that used to mean ~500
// sequential single-symbol DB round-trips on every backtest request
// regardless of how narrow the actual pool was.
//
// includeAssetSleeves loads the marketdata.AssetClasses ETF proxies on top of
// the stock universe -- always true for an equity run (fixed-sleeve strategies
// read them directly), false for a futures run, where the universe is the
// continuous "-FUT" tickers and no sleeve strategy applies. A "-FUT" ticker
// resolves against the same market_bars table via LoadBars with zero further
// change -- the Stage-1 bhavcopy sync stores the continuous series under the
// ticker and interval "1day".
func loadUniverse(universe []marketdata.Symbol, includeAssetSleeves bool) (map[string][]marketdata.Candle, int) {
	out := make(map[string][]marketdata.Candle, len(universe)+len(marketdata.AssetClasses))
	total := 0

	for _, sym := range universe {
		bars, err := marketfeed.LoadBars(sym.Ticker, dailyBarInterval, maxBarsPerSymbol)
		if err != nil || len(bars) == 0 {
			continue
		}
		out[sym.Ticker] = candlesFromBars(bars)
		total += len(bars)
	}
	if includeAssetSleeves {
		for _, a := range marketdata.AssetClasses {
			bars, err := marketfeed.LoadBars(a.FeedSymbol, dailyBarInterval, maxBarsPerSymbol)
			if err != nil || len(bars) == 0 {
				continue
			}
			out[a.Key] = candlesFromBars(bars)
			total += len(bars)
		}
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
