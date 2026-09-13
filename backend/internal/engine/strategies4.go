package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
)

// -----------------------------------------------------------------------------
// STRATEGIES 31-33 -- three variants of the same 8/34/50-day moving-average
// stack idea, described directly by the platform owner (an 8/34/50 stack was
// observed lining up on BATA INDIA on 2026-08-05). Held back from the
// marketplace for a full backtest-and-review pass (daily AND weekly bars,
// both real, both against production data) before shipping -- now wired in
// (seed.go entries, universeScopedEngineKeys) per that review.
//
// Trade secret: per the platform owner's explicit instruction, the exact
// periods (8/34/50), the volume-confirmation multiple, the ATR stop
// multiple, and the range/lookback windows never appear in any
// customer-facing Name/Description/LongDescription -- see seed.go's entries
// for these three, which describe the shape of each rule without the
// numbers behind it, same treatment every other strategy's description
// already got this session.
//
// "Buy at the close price of the day, 2-3 minutes before the market shuts"
// is modeled as a same-day close fill, same as every other daily-bar
// strategy in this file -- this platform's backtest harness (and its
// collected market data) has no intraday tick feed to model a literal
// last-minutes-of-session price with, and the daily Close IS the honest
// stand-in every other strategy here already uses.
//
// Strategy 28 describes a short-and-reverse system ("sell them without
// actually buying them... then buy the sold stocks"). FlowTrade permits no
// short positions anywhere (risk.RoundSellQty/risk.ValidateManual: "does not
// permit short positions", 0x leverage by policy) -- see its own doc comment
// for the long-only redesign, the same substitution PairsRelativeRotation
// and TurtleSoupReversal (strategies3.go) already needed.
//
// Tuned a second time (still pre-marketplace) after reviewing the first
// backtest: all three left more than half of allocated capital in cash at
// every tick (positionSize 0.08 x maxPositions 6 = 48% max deployed) despite
// their trades being net profitable, exited only on the FULL bearish stack
// (late, on a 50-day average) with no earlier trigger, and had no stop-loss
// at all. See stackExitSignal's own doc comment for the exit change; entry
// position sizing raised to 0.12/8 (96% max deployed, more exposure to a
// strategy that already works, at the cost of proportionally larger
// drawdowns); every entry now attaches an ATR-based StopLossPrice.
//
// Strategy 27 (MAStackDirectEntry) was then redesigned again on 2026-08-31 to
// the platform owner's "direct trend entry" spec -- a price-position entry
// zone around the stack instead of the transition-day-plus-volume trigger,
// and its own two-rule exit (see its header). It no longer uses volume
// confirmation, stackExitSignal, or an ATR StopLossPrice; strategies 26 and
// 28 are unaffected.
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["ma_stack_range_breakout"] = MAStackRangeBreakout
	StrategyRegistry["ma_stack_direct_entry"] = MAStackDirectEntry
	StrategyRegistry["ma_stack_reversal_longonly"] = MAStackReversalLongOnly
}

// maStack reports whether the fast/mid/slow SMAs (named 8/34/50 after the
// platform owner's own setup, but configurable) are stacked bullish
// (fast > mid > slow) or bearish (fast < mid < slow) as of the LAST close in
// `closes`.
func maStack(closes []float64, fastLen, midLen, slowLen int) (bullish, bearish bool) {
	if len(closes) < slowLen {
		return false, false
	}
	fast := marketdata.SMA(closes, fastLen)
	mid := marketdata.SMA(closes, midLen)
	slow := marketdata.SMA(closes, slowLen)
	return fast > mid && mid > slow, fast < mid && mid < slow
}

// mostRecentBullishStackTrigger scans backward from the end of `closes`, up
// to `withinDays` trading days, for the most recent day the stack FIRST
// became bullish-aligned -- a transition, not merely "is aligned today"
// (alignment can persist for weeks; these strategies anchor their setup to
// when it started, the same way GoldenCross/MACDCrossover key off a
// crossover EVENT rather than a persisting state). Returns how many days
// ago that was (0 = today) and whether one was found at all within the
// window.
func mostRecentBullishStackTrigger(closes []float64, fastLen, midLen, slowLen, withinDays int) (daysAgo int, found bool) {
	n := len(closes)
	for back := 0; back <= withinDays; back++ {
		idx := n - 1 - back
		if idx < 1 || idx < slowLen {
			break
		}
		bullishToday, _ := maStack(closes[:idx+1], fastLen, midLen, slowLen)
		bullishYest, _ := maStack(closes[:idx], fastLen, midLen, slowLen)
		if bullishToday && !bullishYest {
			return back, true
		}
	}
	return 0, false
}

// volumeConfirms reports today's (the last candle in c) volume as a
// multiple of its own trailing `lookback`-day average, and whether that
// multiple clears `multiple` -- the "accumulated volume more than 2x"
// filter all three strategies share, modeled as a standard breakout-volume
// confirmation (see engine.VolumeConfirmedBreakout for the same shape at a
// default 1.5x).
func volumeConfirms(c []marketdata.Candle, lookback int, multiple float64) (ratio float64, ok bool) {
	if len(c) < 2 {
		return 0, false
	}
	avgVol := marketdata.VolumeSMA(c[:len(c)-1], lookback)
	if avgVol <= 0 {
		return 0, false
	}
	ratio = float64(c[len(c)-1].Volume) / avgVol
	return ratio, ratio >= multiple
}

// rangeBreakoutHigh returns the highest High in the rangeDays STRICTLY
// before triggerIdx (fully knowable at trigger time -- no lookahead into
// days after the trigger), and whether today (the last candle in c) is the
// FIRST day since triggerIdx that its High has reached or crossed that
// level. "Previous 5 days" sets the level; "next 5 days" (withinDays in the
// caller's mostRecentBullishStackTrigger call) is the window watched for
// the cross, not a revision of the level itself -- the only reading of the
// platform owner's description that doesn't require seeing future candles
// to compute a level in the first place.
func rangeBreakoutHigh(c []marketdata.Candle, triggerIdx, rangeDays int) (level float64, firstBreakToday bool) {
	rangeStart := triggerIdx - rangeDays
	if rangeStart < 0 || triggerIdx >= len(c) {
		return 0, false
	}
	for i := rangeStart; i < triggerIdx; i++ {
		if c[i].High > level {
			level = c[i].High
		}
	}
	if level <= 0 {
		return level, false
	}
	today := c[len(c)-1]
	if today.High < level {
		return level, false
	}
	for i := triggerIdx; i < len(c)-1; i++ {
		if c[i].High >= level {
			return level, false // already broke out on an earlier day in the window
		}
	}
	return level, true
}

// atrStopPeriod is the ATR lookback all three strategies' stop-loss uses --
// 14 days, the conventional Wilder default already used elsewhere in this
// codebase (DonchianBreakout, TurtleSoupReversal).
const atrStopPeriod = 14

// stackExitSignal reports whether a currently-held position should exit,
// and why. Originally these three only exited when the FULL bearish stack
// formed (fast < mid < slow) -- on the slow 50-day average that's a late
// signal, and by the time it fires a meaningful chunk of an open profit has
// typically already been given back. Tightened to three checks, first one
// to trip wins:
//
//  1. Price closes back below the MID-length average -- the earlier,
//     more responsive trigger this was missing. Will fire well before the
//     full bearish stack in most real cases, since a full bearish stack
//     requires an even deeper decline than a mid-cross already implies.
//  2. The full bearish stack forms anyway -- kept as a backstop for
//     whatever the mid-cross check doesn't catch, not the primary trigger
//     anymore.
//  3. Price falls through an ATR-based stop measured from the entry price
//     (avgCost) -- these three previously had no stop-loss at all, unlike
//     DonchianBreakout/TurtleSoupReversal's own ATR stops.
func stackExitSignal(closes []float64, c []marketdata.Candle, avgCost float64, fastLen, midLen, slowLen int, atrStopMult float64) (exit bool, reason, rule string) {
	price := closes[len(closes)-1]
	mid := marketdata.SMA(closes, midLen)
	// A stricter "exit on ANY non-bullish stack ordering, not just the fully
	// bearish one" variant was tried and reverted (2026-08-27, on the
	// platform owner's own instruction after seeing the backtest): it
	// matched a described intent but performed consistently worse in both
	// halves of history (more whipsaw exits on brief partial mismatches
	// that would have recovered) -- see flowtrade_ma_stack_stackexit_review
	// memory. Only the fully-reversed bearish stack exits here; don't
	// re-introduce !bullish as an exit trigger without a genuinely
	// different backtest result than that one.
	_, bearish := maStack(closes, fastLen, midLen, slowLen)
	atr := marketdata.ATR(c, atrStopPeriod)
	stopPrice := avgCost - atrStopMult*atr

	switch {
	case price < mid:
		return true, fmt.Sprintf("closed at %.2f, back below its %d-day mid average (%.2f) -- exiting ahead of the full bearish stack", price, midLen, mid), "mid_cross_exit"
	case bearish:
		return true, fmt.Sprintf("%d/%d/%d-day averages flipped fully bearish", fastLen, midLen, slowLen), "bearish_stack_exit"
	case atr > 0 && price < stopPrice:
		return true, fmt.Sprintf("closed at %.2f, below its %.1fxATR stop (%.2f)", price, atrStopMult, stopPrice), "atr_stop_exit"
	}
	return false, "", ""
}

// -----------------------------------------------------------------------------
// STRATEGY 26 -- MA Stack + Range Breakout (8/34/50, prior-5-day high, 2x volume)
// -----------------------------------------------------------------------------
// The 8/34/50-day SMAs stack bullish (8 highest, 50 lowest, 34 between) --
// trend context, not the trigger itself. The trigger is price reaching the
// highest high of the 5 trading days BEFORE that alignment first appeared,
// within the following 5 trading days, on at least 2x average volume.
func MAStackRangeBreakout(ctx StrategyContext) StrategyResult {
	fastLen := ctx.Config.Int("fastLength", 8)
	midLen := ctx.Config.Int("midLength", 34)
	slowLen := ctx.Config.Int("slowLength", 50)
	rangeDays := ctx.Config.Int("rangeDays", 5)
	entryWindowDays := ctx.Config.Int("entryWindowDays", 5)
	volMultiple := ctx.Config.Float("volumeMultiple", 2.0)
	volLookback := ctx.Config.Int("volumeLookback", 20)
	// atrStopMultiple lowered 2.0->1.5 (2026-09-13 review, real live losses:
	// e.g. one deployment's SHAHALLOYS position lost 15.7% before its exit
	// fired). Validated via backtest.RunVariants against real NSE history,
	// full period + both halves: cuts full-period max drawdown 19.11%->13.45%
	// and second-half drawdown 17.76%->16.85%, at essentially flat CAGR
	// (8.79%->8.69%) and Sharpe (0.25->0.24) -- a real risk-adjusted win, not
	// a free one (1.0 was tried too and was worse on every metric, so this
	// isn't "tighter is always better").
	atrStopMult := ctx.Config.Float("atrStopMultiple", 1.5)
	// positionSize/maxPositions raised from 0.08/6 (48% max deployed) to
	// 0.12/8 (96% max deployed) -- more than half of allocated capital sat
	// in cash at every tick under the old defaults despite the underlying
	// trades being net profitable. Drawdown scales up with this too; it is
	// not a free improvement, just a deliberate trade of more idle-cash
	// drag for more exposure to a strategy that already works.
	posSize := ctx.Config.Float("positionSize", 0.12)
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < slowLen+rangeDays+entryWindowDays+volLookback+2 {
			continue
		}
		closes := marketdata.Closes(c)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if exit, reason, rule := stackExitSignal(closes, c, pos.AvgCost, fastLen, midLen, slowLen, atrStopMult); exit {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason: fmt.Sprintf("%s %s", s.Ticker, reason), TriggeredRule: "ma_stack_breakout_" + rule})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}

		triggerDaysAgo, found := mostRecentBullishStackTrigger(closes, fastLen, midLen, slowLen, entryWindowDays)
		if !found {
			continue
		}
		triggerIdx := len(c) - 1 - triggerDaysAgo
		level, brokeToday := rangeBreakoutHigh(c, triggerIdx, rangeDays)
		if !brokeToday {
			continue
		}
		ratio, volOK := volumeConfirms(c, volLookback, volMultiple)
		if !volOK {
			continue
		}

		today := c[len(c)-1]
		atr := marketdata.ATR(c, atrStopPeriod)
		stopPrice := today.Close - atrStopMult*atr
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s's %d/%d/%d-day averages aligned bullish %d day(s) ago; today's high (%.2f) crossed the %d-day range high set beforehand (%.2f) on %.1fx average volume", s.Ticker, fastLen, midLen, slowLen, triggerDaysAgo, today.High, rangeDays, level, ratio),
			TriggeredRule: "ma_stack_breakout_entry",
			Features:      map[string]float64{"reference_high": level, "volume_ratio": ratio, "trigger_days_ago": float64(triggerDaysAgo)}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 27 -- MA Stack Direct Entry (8/34/50 trend context, price-position entry)
// -----------------------------------------------------------------------------
// Redesigned 2026-08-31 on the platform owner's own spec ("direct trend
// entry"), replacing the earlier "buy the transition day on 2x volume, exit
// on the stackExitSignal cascade" version.
//
//	Entry -- the 8/34/50 SMAs must be stacked bullish first (this is a TREND
//	entry, and "between the 8/34/50 averages" only has a defined meaning when
//	the three are ordered). Given that, buy when ANY ONE of:
//	  (1) price is within the band the three averages span -- i.e. >= the slow
//	      (50) average and <= the fast (8) one -- a pullback INTO the averages;
//	  (2) price is above the fast (8) average; or
//	  (3) price is no more than pullbackTolerancePct (default 1%) below the
//	      fast average -- a shallow dip just under it.
//	Price broken down below all of that => no entry.
//
//	Exit -- when EITHER:
//	  (1) the fast (8) average crosses below the mid (34) average; or
//	  (2) price closes below its trailing exitAverageLength-candle (default 20)
//	      average.
//
// No volume filter and no ATR stop anymore -- the spec defines entry and exit
// in full and names neither. NOTE on exit (2): the spec says "the average of
// 20 candles AFTER the buy", but a strategy function here cannot see its own
// entry bar (StrategyContext carries Qty/AvgCost only, no open date) -- the
// same limitation every avgCost-anchored stop in this file works around. So
// this is the trailing 20-candle SMA of close, evaluated while the position
// is held, not a window anchored to the entry date. Strategies 26 and 28 are
// unchanged and still use maStack / volumeConfirms / stackExitSignal.
//
// Entry additionally skips any symbol that would ALREADY satisfy exit rule
// (2) (see the directTrendExitSignal call below) -- entry bands (1) and (3)
// are defined purely against the fast/mid/slow stack, with nothing tying
// them to where the exit average sits, so without this guard a pullback deep
// enough to sit "in band" or "shallow dip" can already be below the trailing
// 20-candle average that triggers an exit. That produced real same-day
// buy-then-sell round-trips in production (found 2026-09-01) -- this closes
// the gap without changing either rule the platform owner actually specified.
func MAStackDirectEntry(ctx StrategyContext) StrategyResult {
	fastLen := ctx.Config.Int("fastLength", 8)
	midLen := ctx.Config.Int("midLength", 34)
	slowLen := ctx.Config.Int("slowLength", 50)
	pullbackTolPct := ctx.Config.Float("pullbackTolerancePct", 1.0)
	exitAvgLen := ctx.Config.Int("exitAverageLength", 20)
	// exitBufferPct: see directTrendExitSignal's own doc comment for the
	// 2026-09-12/13 backtests that validated this value against real history.
	exitBufferPct := ctx.Config.Float("exitBufferPct", 4.0)
	posSize := ctx.Config.Float("positionSize", 0.12) // see MAStackRangeBreakout's own comment on this change
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	minBars := slowLen + 2
	if exitAvgLen+2 > minBars {
		minBars = exitAvgLen + 2
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minBars {
			continue
		}
		closes := marketdata.Closes(c)
		price := closes[len(closes)-1]
		fast := marketdata.SMA(closes, fastLen)
		mid := marketdata.SMA(closes, midLen)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if exit, reason, rule := directTrendExitSignal(closes, fast, mid, fastLen, midLen, exitAvgLen, exitBufferPct); exit {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason: fmt.Sprintf("%s %s", s.Ticker, reason), TriggeredRule: "ma_stack_direct_" + rule})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}

		bullish, _ := maStack(closes, fastLen, midLen, slowLen)
		if !bullish {
			continue // trend context: no bullish 8/34/50 stack, no entry
		}
		slow := marketdata.SMA(closes, slowLen)

		// The entry band (in_band/shallow_dip below) is defined purely against
		// the fast/mid/slow stack and has no idea where the exitAverageLength
		// trailing average sits -- nothing stops it from firing on a symbol
		// that's ALREADY below that average, i.e. already past exit rule (2).
		// Reported live 2026-09-01: positions opened this way got closed on
		// the very next evaluation (dueForEvaluation's 15-minute floor, since
		// an exit is never delayed by the entry cooldown -- see pacing.go),
		// which reads as "buys and sells immediately". Skipping any entry
		// that's already exit-eligible closes the round-trip without changing
		// the entry bands or exit rules the platform owner actually specified.
		if wouldExit, _, _ := directTrendExitSignal(closes, fast, mid, fastLen, midLen, exitAvgLen, exitBufferPct); wouldExit {
			continue
		}

		var entryRule string
		switch {
		case price >= slow && price <= fast:
			entryRule = "in_band"
		case price > fast:
			entryRule = "above_fast"
		case price >= fast*(1-pullbackTolPct/100):
			entryRule = "shallow_dip"
		default:
			continue // price has broken down through the averages -- no entry
		}

		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
			Reason: fmt.Sprintf("%s: %d/%d/%d-day averages stacked bullish, price %.2f vs 8-day %.2f / 50-day %.2f (%s) -- direct trend entry",
				s.Ticker, fastLen, midLen, slowLen, price, fast, slow, entryRule),
			TriggeredRule: "ma_stack_direct_" + entryRule,
			Features:      map[string]float64{"price": price, "fast_ma": fast, "mid_ma": mid, "slow_ma": slow}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// directTrendExitSignal implements MAStackDirectEntry's two-rule exit (see
// that function's header). fast/mid are SMA(closes,fastLen)/SMA(closes,midLen),
// already computed by the caller. Unlike stackExitSignal (which strategies 26
// and 28 still share) this exits on the 8-below-34 cross, not price<SMA(34),
// and has no ATR stop leg.
//
// exitBufferPct requires price to close that many PERCENT below the trailing
// average, not merely below it -- added 2026-09-12 after live trading showed
// the bare "below the average" version churning badly (231 trades in ~3
// weeks on one deployment, most exits reversing within days). A backtest
// comparison against real NSE history (RunVariants, full period + both
// halves independently) confirmed a 2-point buffer isn't just curve-fit to
// one stretch: full-period CAGR 8.79%->11.47%, Sharpe 0.29->0.56, max
// drawdown 11.07%->10.85%, win rate 30.7%->35.2%, trade count down 35% --
// and every one of those improved on BOTH halves of history independently,
// not just in aggregate. The fast-below-mid leg is untouched: that's a real
// structural stack break, not the noise this buffer targets.
//
// Raised 2->4 on 2026-09-13 after a follow-up sweep (2/3/4/5) against the
// same real history: 4 further improves full-period CAGR (11.47%->12.67%)
// and Sharpe (0.56->0.65), and second-half Sharpe more sharply (1.39->1.60)
// -- 5 is barely different from 4 (12.72%/0.65), so 4 is preferred as the
// smaller change for the same benefit. Disclosed honestly: this does NOT
// fix the strategy's persistently negative first-half Sharpe (-0.15 at
// buffer=2, -0.14 at buffer=4, essentially unmoved) -- buffer size alone
// cannot fix whatever else is wrong with that stretch, and full-period
// max drawdown gets slightly WORSE (10.85%->11.46%) even as second-half
// drawdown improves (9.09%->7.98%). A real, validated incremental gain,
// not a resolution of the user's own "not good enough" verdict on this
// strategy -- see flowtrade_direct_trend_entry_partial_fix memory.
func directTrendExitSignal(closes []float64, fast, mid float64, fastLen, midLen, exitAvgLen int, exitBufferPct float64) (exit bool, reason, rule string) {
	price := closes[len(closes)-1]
	if fast < mid {
		return true, fmt.Sprintf("its %d-day average fell below its %d-day average", fastLen, midLen), "fast_below_mid_exit"
	}
	if exitAvg := marketdata.SMA(closes, exitAvgLen); price < exitAvg*(1-exitBufferPct/100) {
		return true, fmt.Sprintf("closed at %.2f, %.0f%%+ below its trailing %d-candle average (%.2f)", price, exitBufferPct, exitAvgLen, exitAvg), "avg_lookback_exit"
	}
	return false, "", ""
}

// -----------------------------------------------------------------------------
// STRATEGY 28 -- MA Stack Reversal (long-only redesign)
// -----------------------------------------------------------------------------
// Described as: bearish stack (8 lowest, 50 highest) is a sell/short signal;
// cover and flip long when a later signal fires. FlowTrade permits no short
// positions at all (0x leverage by policy, enforced in risk.ValidateManual
// and risk.RoundSellQty) -- there is no "sell without owning it" here, so
// the bearish leg is simply skipped, same substitution as every other
// long-only redesign this session.
//
// Per the platform owner's own correction, Strategy 27 (MAStackDirectEntry)
// and this one are each other's exit signal: Strategy 27 sells on a bearish
// stack (this strategy's own entry condition); this strategy's "buy back"
// leg fires on Strategy 27's OWN entry condition (bullish stack + volume,
// no breakout wait) -- not Strategy 26's range-breakout condition, which an
// earlier version of this function used before that correction. The one
// thing that still keeps this a distinct strategy from plain Strategy 27,
// rather than a duplicate of it long-only: this only takes the entry as a
// REVERSAL, gated on a genuine bearish episode having preceded it within
// bearishLookback days. Without that gate every trade Strategy 27 takes
// would also be a trade this strategy takes, since both would fire off the
// identical bullish trigger.
func MAStackReversalLongOnly(ctx StrategyContext) StrategyResult {
	fastLen := ctx.Config.Int("fastLength", 8)
	midLen := ctx.Config.Int("midLength", 34)
	slowLen := ctx.Config.Int("slowLength", 50)
	bearishLookback := ctx.Config.Int("bearishLookbackDays", 60)
	volMultiple := ctx.Config.Float("volumeMultiple", 2.0)
	volLookback := ctx.Config.Int("volumeLookback", 20)
	// atrStopMultiple lowered 2.0->1.0 (2026-09-13 review, same live-loss
	// evidence as MAStackRangeBreakout: e.g. IFCI lost 9.5% before its exit
	// fired here). Backtested separately from that strategy since the two
	// don't share a live optimum: this one improves on full-period CAGR
	// (8.05%->10.79%), Sharpe (0.18->0.44) and second-half Sharpe
	// (0.72->1.08). Disclosed honestly: this strategy's persistently
	// negative first-half Sharpe barely moves (-1.20->-1.23, essentially
	// unchanged) -- tightening the stop helps the risk/reward of trades that
	// work, it does not fix whatever else is wrong with that stretch. 1.5 was
	// also tried and sits between baseline and 1.0 on every metric, so 1.0 is
	// the clear pick, not just "tighter is better" by default.
	atrStopMult := ctx.Config.Float("atrStopMultiple", 1.0)
	posSize := ctx.Config.Float("positionSize", 0.12) // see MAStackRangeBreakout's own comment on this change
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < slowLen+bearishLookback+volLookback+2 {
			continue
		}
		closes := marketdata.Closes(c)
		bullishToday, _ := maStack(closes, fastLen, midLen, slowLen)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if exit, reason, rule := stackExitSignal(closes, c, pos.AvgCost, fastLen, midLen, slowLen, atrStopMult); exit {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason: fmt.Sprintf("%s %s (this platform can't short the bearish leg)", s.Ticker, reason), TriggeredRule: "ma_stack_reversal_" + rule})
			}
			continue
		}
		if heldCount >= maxPositions || !bullishToday {
			continue
		}
		bullishYest, _ := maStack(closes[:len(closes)-1], fastLen, midLen, slowLen)
		if bullishYest {
			continue // only the day the bullish stack FIRST forms, same timing as Strategy 27
		}

		hadPriorBearish := false
		lookStart := len(closes) - 1 - bearishLookback
		if lookStart < slowLen {
			lookStart = slowLen
		}
		for i := lookStart; i < len(closes)-1; i++ {
			if _, bear := maStack(closes[:i+1], fastLen, midLen, slowLen); bear {
				hadPriorBearish = true
				break
			}
		}
		if !hadPriorBearish {
			continue // an ordinary bullish flip, not a reversal FROM a bearish stack
		}

		ratio, volOK := volumeConfirms(c, volLookback, volMultiple)
		if !volOK {
			continue
		}

		today := c[len(c)-1]
		atr := marketdata.ATR(c, atrStopPeriod)
		stopPrice := today.Close - atrStopMult*atr
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s had a bearish %d/%d/%d-day stack within the prior %d days, and its averages just flipped back to bullish on %.1fx average volume -- the buy-back leg of a reversal, entered the same way Strategy 27 would (no breakout wait)", s.Ticker, fastLen, midLen, slowLen, bearishLookback, ratio),
			TriggeredRule: "ma_stack_reversal_entry",
			Features:      map[string]float64{"volume_ratio": ratio}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}
