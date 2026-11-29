package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
)

// -----------------------------------------------------------------------------
// STRATEGY -- Volume Surge Crossover, transcribed from a handwritten note the
// platform owner photographed (2026-09-13). Corrected 2026-09-15 after the
// platform owner reviewed the first backtest and flagged the volume rule
// (entry condition 2) as misread -- see that condition's own comment below
// for the correction. Ambiguities still open, recorded so they can be
// revisited if a backtest or live result looks wrong for a reason traceable
// to either one:
//
//   - The note's volume rule describes an INTRADAY ("5min") accumulated-
//     volume comparison. This platform's backtest harness has no historical
//     intraday bar archive to test that against -- 5-min bars
//     (internal/marketfeed/collector.go) are only kept live, ~75 minutes
//     deep per poll, never deep-backfilled the way daily bars are
//     (internal/marketfeed/deepbackfill.go) -- and Yahoo Finance itself
//     (this platform's only market-data source) serves at most ~60 days of
//     5-min history even going forward, too short for a trustworthy
//     backtest regardless of new infra. Per the platform owner's explicit
//     choice (2026-09-13), approximated with the same daily-bar volume
//     filter every other strategy in this file already uses (volumeConfirms):
//     a day's volume >= volumeMultiple times ITS OWN trailing
//     volumeAvgLookback-day average. Not literally the note's rule, but the
//     same shape the platform owner has described this exact filter with
//     before (see volumeConfirms's own doc comment: "the 'accumulated volume
//     more than 2x' filter").
//   - "Entry and exit at 3:25 PM" is modeled as a same-bar close fill, same
//     as every other bar-close strategy in this file (see MAStackDirectEntry's
//     own header comment) -- no intraday tick feed exists to do otherwise.
//     This also means backtesting on weekly bars (Config.Timeframe="1week")
//     models "3:25 PM" as the week's last close, same substitution one level
//     up.
//
// Entry (both required, evaluated as a persisting state -- not a one-bar-only
// crossover trigger -- the same convention MAStackDirectEntry uses for its
// own bullish-stack gate):
//
//	(1) SMA(fastLength) > SMA(midLength) on closes (default 8/34).
//	(2) One or more of the last volumeSpikeWindowDays bars (default 15,
//	    platform owner specified a 10-20 range 2026-09-15) had that bar's
//	    volume >= volumeMultiple (default 2x) times ITS OWN trailing
//	    volumeAvgLookback-bar (default 10) average -- an existence check over
//	    a lookback window, NOT a same-bar-only check. Corrected 2026-09-15:
//	    the first implementation wrongly required the spike on the entry bar
//	    itself; the platform owner's actual rule allows the spike to have
//	    happened on any bar within the window, still valid today as long as
//	    condition (1) also currently holds.
//
// requireSpikeHeld (default false): NOT part of the note, and NOT a change
// to condition (2) above -- an optional filter layered on top of it. When
// true, a spike within the window only counts if today's price is still at
// or above that spike bar's close, i.e. the spike's gain hasn't already
// been given back. This re-tests (against the corrected window logic) the
// one thing that measurably worked in the 2026-09-13 review: the old
// confirmDays=4 version (spike + still-holding, but WITHOUT today's
// window-existence correction) was the only config all that day where
// second-half Sharpe went positive (-0.74 -> +0.19 on NIFTY 500). Every
// single cut of data since -- NIFTY 500, full ~2527-symbol universe, every
// volumeSpikeWindowDays value -- has shown the same shape: quick exits
// (<=2 bars held) net LOSE money, slower-held trades net MAKE money. That's
// what this filter targets directly. See cmd/volumesurgeverify's sweep
// output for whether it actually recovers the improvement here; if it
// doesn't, revert to false (the default) rather than leave it half-tuned.
//
// Exit (either, first one to trip wins):
//
//	(1) Price closes exitBufferPct% (default 0, i.e. plain crossing) or more
//	    below its SMA(exitSlowLength) (default 50). Same whipsaw-dampening
//	    technique as directTrendExitSignal's own exitBufferPct (see that
//	    function's doc comment for the validated 2026-09-12/13 backtests
//	    behind it) -- a 2026-09-13 sweep against the (now-superseded) entry
//	    logic found this mostly noise rather than a real fix; left as a
//	    configurable knob (default off) rather than removed, since it may
//	    behave differently against the corrected entry.
//	(2) A "dry candle" -- a bar whose range (High-Low) is less than
//	    dryCandleRatio (default 50%) of its own trailing dryCandleLookback-bar
//	    (default 10) average range -- occurred at any point in the last
//	    dryCandleLookback bars. "Dry candle" has no established definition
//	    elsewhere in this codebase; this is the platform owner's own
//	    confirmed reading of the note as a narrow-range/low-volatility
//	    candle (2026-09-13) -- flag for review if a backtest looks off in a
//	    way traceable to this exit leg specifically.
//
// Held back from the marketplace pending a backtest review, same as every
// other strategy in this file before it shipped.
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["volume_surge_crossover"] = VolumeSurgeCrossover
}

// averageRange returns the mean bar range (High-Low) over the trailing
// `lookback` candles STRICTLY BEFORE the last one in c -- mirrors
// marketdata.VolumeSMA's own trailing-average shape, since no equivalent
// helper exists in internal/marketdata for range.
func averageRange(c []marketdata.Candle, lookback int) float64 {
	n := len(c)
	if n < 2 {
		return 0
	}
	end := n - 1 // exclusive of the last candle -- no lookahead into itself
	start := end - lookback
	if start < 0 {
		start = 0
	}
	if end <= start {
		return 0
	}
	sum := 0.0
	count := 0
	for i := start; i < end; i++ {
		sum += c[i].High - c[i].Low
		count++
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

// dryCandleInLastNDays reports whether any of the last `days` candles in c
// (today included) had a range less than `ratio` of its OWN trailing
// `rangeLookback`-day average range, computed strictly before that candle so
// there's no lookahead.
func dryCandleInLastNDays(c []marketdata.Candle, rangeLookback, days int, ratio float64) bool {
	n := len(c)
	start := n - days
	if start < 0 {
		start = 0
	}
	for i := start; i < n; i++ {
		avgRange := averageRange(c[:i+1], rangeLookback)
		if avgRange <= 0 {
			continue
		}
		dayRange := c[i].High - c[i].Low
		if dayRange < avgRange*ratio {
			return true
		}
	}
	return false
}

// volumeSurgeInLastNDays reports whether ANY of the last `days` candles in c
// (today included) had that candle's volume >= `multiple` times its OWN
// trailing `avgLookback`-candle average volume (volumeConfirms, computed
// strictly before that candle -- no lookahead). This is an existence check
// over the window, independent of any other entry condition -- it does NOT
// require SMA(fastLen)>SMA(midLen) to also have held on the spike bar
// itself, only that it holds TODAY (checked separately by the caller).
// Returns how many bars ago the most recent qualifying spike was (0 = today),
// that spike bar's close (for the optional requireSpikeHeld check -- see
// VolumeSurgeCrossover), and whether one was found at all.
func volumeSurgeInLastNDays(c []marketdata.Candle, avgLookback, days int, multiple float64) (daysAgo int, spikeClose float64, found bool) {
	n := len(c)
	start := n - days
	if start < 0 {
		start = 0
	}
	for i := n - 1; i >= start; i-- {
		if _, ok := volumeConfirms(c[:i+1], avgLookback, multiple); ok {
			return n - 1 - i, c[i].Close, true
		}
	}
	return 0, 0, false
}

func VolumeSurgeCrossover(ctx StrategyContext) StrategyResult {
	fastLen := ctx.Config.Int("fastLength", 8)
	midLen := ctx.Config.Int("midLength", 34)
	exitSlowLen := ctx.Config.Int("exitSlowLength", 50)
	volMultiple := ctx.Config.Float("volumeMultiple", 2.0)
	volAvgLookback := ctx.Config.Int("volumeAvgLookback", 10)
	volSpikeWindow := ctx.Config.Int("volumeSpikeWindowDays", 15)
	dryLookback := ctx.Config.Int("dryCandleLookback", 10)
	dryRatio := ctx.Config.Float("dryCandleRatio", 0.5)
	exitBufferPct := ctx.Config.Float("exitBufferPct", 0)
	requireSpikeHeld := ctx.Config.Bool("requireSpikeHeld", false)
	posSize := ctx.Config.Float("positionSize", 0.12)
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	minBars := midLen
	for _, v := range []int{exitSlowLen, volAvgLookback + volSpikeWindow, dryLookback * 2} {
		if v > minBars {
			minBars = v
		}
	}
	minBars += 5

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minBars {
			continue
		}
		closes := marketdata.Closes(c)
		price := closes[len(closes)-1]

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			slow := marketdata.SMA(closes, exitSlowLen)
			slowStop := slow * (1 - exitBufferPct/100)
			switch {
			case price < slowStop:
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, %.0f%%+ below its %d-bar average (%.2f)", s.Ticker, price, exitBufferPct, exitSlowLen, slow),
					TriggeredRule: "volume_surge_slow_cross_exit"})
			case dryCandleInLastNDays(c, dryLookback, dryLookback, dryRatio):
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s printed a dry (narrow-range) candle within the last %d bars", s.Ticker, dryLookback),
					TriggeredRule: "volume_surge_dry_candle_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}

		fast := marketdata.SMA(closes, fastLen)
		mid := marketdata.SMA(closes, midLen)
		if fast <= mid {
			continue
		}
		daysAgo, spikeClose, volOK := volumeSurgeInLastNDays(c, volAvgLookback, volSpikeWindow, volMultiple)
		if !volOK {
			continue
		}
		if requireSpikeHeld && price < spikeClose {
			// The spike's gain has already been given back -- not tuning,
			// re-testing a fix already validated once (2026-09-13
			// confirmDays=4, the only config all last week where second-half
			// Sharpe went positive) against the platform owner's corrected
			// window logic. Default off: this is layered ON TOP of, not a
			// replacement for, the corrected rule -- it only narrows WHICH
			// spikes in the window still count, it doesn't change the window
			// itself.
			continue
		}

		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
			Reason: fmt.Sprintf("%s: %d-bar average (%.2f) above %d-bar (%.2f), volume surge %d bar(s) ago within the last %d",
				s.Ticker, fastLen, fast, midLen, mid, daysAgo, volSpikeWindow),
			TriggeredRule: "volume_surge_entry",
			Features:      map[string]float64{"fast_ma": fast, "mid_ma": mid, "spike_bars_ago": float64(daysAgo)}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}
