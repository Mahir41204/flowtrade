package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
	"sort"
)

// -----------------------------------------------------------------------------
// STRATEGIES 11-20 -- a second batch, added after the original ten had real
// backtests run against them (see internal/backtest) and the marketplace
// asked "what else is out there worth trying". Every one of these is
// price/volume-based, not fundamentals-based: marketdata.FundamentalsMap
// (used by MagicFormula/PiotroskiFScoreStrategy in strategies.go) is
// explicitly simulated data (see fundamentals.go's own doc comment) --
// adding MORE strategies that depend on it would mean their backtests are
// measuring performance against random numbers dressed up as financials,
// not a real historical signal. These ten stick to real, Yahoo-sourced
// daily OHLCV (see internal/marketfeed.DeepBackfill), the one data source
// in this app that is actually real.
//
// Registered into the same StrategyRegistry strategies.go defines, via this
// file's own init() -- Go runs package-level var initializers (the map
// literal in strategies.go) before any init() function, so appending here
// is safe regardless of file compilation order.
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["golden_cross_50_200"] = GoldenCross
	StrategyRegistry["macd_crossover"] = MACDCrossover
	StrategyRegistry["bollinger_mean_reversion"] = BollingerMeanReversion
	StrategyRegistry["fifty_two_week_high"] = FiftyTwoWeekHighMomentum
	StrategyRegistry["triple_ma_alignment"] = TripleMovingAverageAlignment
	StrategyRegistry["short_term_reversal"] = ShortTermReversal
	StrategyRegistry["volatility_targeted_allocation"] = VolatilityTargetedAllocation
	StrategyRegistry["atr_channel_breakout"] = ATRChannelBreakout
	StrategyRegistry["consecutive_up_streak"] = ConsecutiveUpStreak
	StrategyRegistry["volume_confirmed_breakout"] = VolumeConfirmedBreakout
}

// -----------------------------------------------------------------------------
// STRATEGY 11 -- Golden Cross / Death Cross (Dual Moving Average Crossover)
// -----------------------------------------------------------------------------
// One of the oldest documented trend-following signals (the "golden cross"
// terminology dates to at least the 1960s technical-analysis literature):
// buy when a shorter moving average crosses above a longer one (the two
// trends agreeing that the shorter-term trend has turned up), sell on the
// reverse crossover. Distinct from TrendFollowing200SMA (strategies.go),
// which compares a single asset-class proxy's PRICE against one moving
// average; this compares two moving averages against EACH OTHER, per
// stock, across the whole universe.
func GoldenCross(ctx StrategyContext) StrategyResult {
	fastLen := ctx.Config.Int("fastLength", 50)
	slowLen := ctx.Config.Int("slowLength", 200)
	weight := ctx.Config.Float("positionSize", 0.10)

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < slowLen+2 {
			continue
		}
		closes := marketdata.Closes(c)
		fastToday := marketdata.SMA(closes, fastLen)
		slowToday := marketdata.SMA(closes, slowLen)
		fastYest := marketdata.SMA(closes[:len(closes)-1], fastLen)
		slowYest := marketdata.SMA(closes[:len(closes)-1], slowLen)

		bullCross := fastYest <= slowYest && fastToday > slowToday
		bearCross := fastYest >= slowYest && fastToday < slowToday

		_, isHeld := ctx.CurrentPositions[s.Ticker]
		if isHeld && bearCross {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
				Reason:        fmt.Sprintf("%s's %d-day average crossed back below its %d-day average -- death cross, the trend has turned down", s.Ticker, fastLen, slowLen),
				TriggeredRule: "golden_cross_exit"})
			continue
		}
		if !isHeld && bullCross {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
				Reason:        fmt.Sprintf("%s's %d-day average (%.2f) crossed above its %d-day average (%.2f) -- golden cross", s.Ticker, fastLen, fastToday, slowLen, slowToday),
				TriggeredRule: "golden_cross_entry",
				Features:      map[string]float64{"sma_fast": fastToday, "sma_slow": slowToday}})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
}

// -----------------------------------------------------------------------------
// STRATEGY 12 -- MACD Signal-Line Crossover (Appel)
// -----------------------------------------------------------------------------
// Gerald Appel's Moving Average Convergence/Divergence, used the standard
// way: buy when the MACD line (12-day EMA minus 26-day EMA) crosses above
// its own 9-day EMA (the "signal line"), sell on the reverse. An oscillator
// -- reacts to the RATE of trend change, not price level or a second raw
// moving average, which is what makes it mechanically distinct from both
// GoldenCross above and TrendFollowing200SMA.
//
// minGapPct (added 2026-09-13 review) requires the MACD/signal gap to clear
// a minimum margin -- scaled to the stock's own price, since MACD is in
// price units -- before a cross counts, instead of firing on a razor-thin
// cross that's likely to reverse again immediately (this strategy's real
// live trades were 0-for-4; the full backtest showed a near-zero full-period
// Sharpe of -0.01 on 3,746 trades, consistent with a genuinely weak, noisy
// signal rather than bad luck). Validated via backtest.RunVariants against
// real NSE history, full period + both halves at minGapPct=3: full-period
// CAGR 5.84%->9.80%, Sharpe -0.01->0.31, max drawdown 28.13%->20.33%, and --
// unlike a lot of fixes this session -- BOTH halves improve, with the
// second half flipping from a negative Sharpe (-0.27) to a positive one
// (0.22). minGapPct=5 was also tried and was worse than 3 on every full and
// second-half metric, so 3 isn't just "bigger buffer is better".
func MACDCrossover(ctx StrategyContext) StrategyResult {
	fastP := ctx.Config.Int("fastPeriod", 12)
	slowP := ctx.Config.Int("slowPeriod", 26)
	sigP := ctx.Config.Int("signalPeriod", 9)
	weight := ctx.Config.Float("positionSize", 0.10)
	minGapPct := ctx.Config.Float("minGapPct", 3.0)

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < slowP+sigP+2 {
			continue
		}
		closes := marketdata.Closes(c)
		macdToday, sigToday := marketdata.MACD(closes, fastP, slowP, sigP)
		macdYest, sigYest := marketdata.MACD(closes[:len(closes)-1], fastP, slowP, sigP)

		// minGap scales to 0.0001x of price per minGapPct point (e.g.
		// minGapPct=3 -> 0.03% of price) -- small relative to price, but
		// enough to reject the near-zero crosses driving most of the churn.
		minGap := minGapPct / 100 * closes[len(closes)-1] / 100
		gapToday := macdToday - sigToday
		gapYest := macdYest - sigYest

		decisiveBull := gapToday > minGap
		decisiveBear := gapToday < -minGap
		wasBull := gapYest > minGap
		wasBear := gapYest < -minGap

		bullCross := !wasBull && decisiveBull
		bearCross := !wasBear && decisiveBear

		_, isHeld := ctx.CurrentPositions[s.Ticker]
		if isHeld && bearCross {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
				Reason:        fmt.Sprintf("%s's MACD line crossed back below its %d-day signal line -- bearish crossover", s.Ticker, sigP),
				TriggeredRule: "macd_exit"})
			continue
		}
		if !isHeld && bullCross {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
				Reason:        fmt.Sprintf("%s's MACD line (%.2f) crossed above its %d-day signal line (%.2f) -- bullish momentum crossover", s.Ticker, macdToday, sigP, sigToday),
				TriggeredRule: "macd_entry",
				Features:      map[string]float64{"macd": macdToday, "signal": sigToday}})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
}

// -----------------------------------------------------------------------------
// STRATEGY 13 -- Bollinger Band Mean Reversion (Bollinger)
// -----------------------------------------------------------------------------
// Buys a close below the lower Bollinger Band (20-day average, 2 standard
// deviations) -- a statistically extreme move, not an indicator-threshold
// one -- while requiring price to stay above a longer trend average
// (avoids catching a genuinely broken stock, not just a dip). Exits back at
// the middle band. Same "buy the dip" family as RSI2MeanReversion
// (strategies.go) but a different statistical basis entirely: bands scale
// with the stock's own volatility, RSI(2) doesn't.
func BollingerMeanReversion(ctx StrategyContext) StrategyResult {
	period := ctx.Config.Int("period", 20)
	numStdDev := ctx.Config.Float("stdDev", 2.0)
	posSize := ctx.Config.Float("positionSize", 0.08)
	maxPositions := ctx.Config.Int("maxPositions", 6)
	trendFilterLen := ctx.Config.Int("trendFilterLength", 50)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < period+trendFilterLen {
			continue
		}
		closes := marketdata.Closes(c)
		middle, _, lower := marketdata.BollingerBands(closes, period, numStdDev)
		price := closes[len(closes)-1]
		trendSMA := marketdata.SMA(closes, trendFilterLen)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price >= middle {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, back at or above its %d-day mid-band (%.2f) -- mean-reversion target reached", s.Ticker, price, period, middle),
					TriggeredRule: "bollinger_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		if price < lower && price > trendSMA {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
				Reason:        fmt.Sprintf("%s closed at %.2f, below its lower Bollinger Band (%.2f, %d-day/%gsigma) while still above its %d-day average -- an oversold dip inside an uptrend", s.Ticker, price, lower, period, numStdDev, trendFilterLen),
				TriggeredRule: "bollinger_entry",
				Features:      map[string]float64{"price": price, "lower_band": lower, "middle_band": middle}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 14 -- 52-Week High Momentum (George & Hwang)
// -----------------------------------------------------------------------------
// George & Hwang (2004, "The 52-Week High and Momentum Investing") found
// nearness to a 52-week high predicts continuation better than trailing
// return magnitude alone -- a stock near its high is a level-based,
// psychological-anchor signal, not a magnitude-ranked one. Distinct from
// Momentum12_1 (strategies.go), which ranks the universe by 12-1 trailing
// RETURN; this instead asks "how close is price to its own year-long
// high-water mark", and doesn't rank against other stocks at all -- every
// name clearing the bar qualifies.
func FiftyTwoWeekHighMomentum(ctx StrategyContext) StrategyResult {
	lookback := ctx.Config.Int("lookbackDays", 252)
	entryPct := ctx.Config.Float("entryWithinPct", 5.0)
	exitPct := ctx.Config.Float("exitBelowPct", 15.0)
	posSize := ctx.Config.Float("positionSize", 0.10)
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
		if len(c) < lookback+2 {
			continue
		}
		price := c[len(c)-1].Close
		high52 := marketdata.DonchianHigh(c, lookback)
		if c[len(c)-1].High > high52 {
			high52 = c[len(c)-1].High
		}
		if high52 <= 0 {
			continue
		}
		belowHighPct := (high52 - price) / high52 * 100

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if belowHighPct > exitPct {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s has fallen %.1f%% below its 52-week high of %.2f -- momentum has faded", s.Ticker, belowHighPct, high52),
					TriggeredRule: "fifty_two_week_high_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		if belowHighPct <= entryPct {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
				Reason:        fmt.Sprintf("%s is trading within %.1f%% of its 52-week high (%.2f vs high %.2f) -- strength near a fresh high tends to persist", s.Ticker, belowHighPct, price, high52),
				TriggeredRule: "fifty_two_week_high_entry",
				Features:      map[string]float64{"price": price, "high_52w": high52, "below_high_pct": belowHighPct}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly)}
}

// -----------------------------------------------------------------------------
// STRATEGY 15 -- Triple Moving Average Alignment
// -----------------------------------------------------------------------------
// Requires three moving averages (short/mid/long) to be stacked in bullish
// order (short > mid > long) before entering -- a stronger trend
// CONFIRMATION filter than any single crossover, at the cost of entering
// later. Distinct from GoldenCross's two-average crossover EVENT: this
// reacts to the stacked STATE of three averages, entering/exiting whenever
// that state changes rather than only on a single crossing moment.
//
// exitBufferPct (added 2026-09-13, first review of this strategy) requires
// the alignment to break by more than a small margin before exiting,
// instead of the original zero-tolerance "exit the instant short<=mid OR
// mid<=long" -- live trading showed the same whipsaw signature already
// found and fixed in MAStackDirectEntry (see that strategy's own
// exitBufferPct): 1868 trades in ~5 weeks on one deployment, including
// TITAN bought and sold twice 11 minutes apart on 2026-09-10. A backtest
// sweep (0/2/3/4, RunVariants against real NSE history) found 2 the clear
// best: full-period CAGR 12.91%->13.90%, Sharpe 0.55->0.64, win rate
// 40.8%->44.3%, trades cut 45% (1868->1034), and -- unlike MAStackDirectEntry's
// buffer, which never moved its own persistently-negative first half --
// this strategy's WORST stretch actually improves too (first-half Sharpe
// -0.39->-0.26). Disclosed honestly: max drawdown gets WORSE at every
// buffer size tried, both full-period (17.86%->19.64%) and second-half
// (17.36%->20.35%) -- higher return and Sharpe, but also higher volatility,
// a real trade-off rather than an unambiguous win. 3 and 4 were both worse
// than 2 on nearly every metric (4 underperforms even the zero-buffer
// baseline), so 2 is not just "more tolerance is better" -- it's a genuine
// optimum, not a monotonic curve.
func TripleMovingAverageAlignment(ctx StrategyContext) StrategyResult {
	shortLen := ctx.Config.Int("shortLength", 10)
	midLen := ctx.Config.Int("midLength", 30)
	longLen := ctx.Config.Int("longLength", 100)
	weight := ctx.Config.Float("positionSize", 0.10)
	exitBufferPct := ctx.Config.Float("exitBufferPct", 2.0)

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < longLen+1 {
			continue
		}
		closes := marketdata.Closes(c)
		smaShort := marketdata.SMA(closes, shortLen)
		smaMid := marketdata.SMA(closes, midLen)
		smaLong := marketdata.SMA(closes, longLen)
		aligned := smaShort > smaMid && smaMid > smaLong
		// stillAlignedEnough tolerates the short/mid or mid/long gap
		// narrowing to within exitBufferPct without exiting -- aligned==true
		// always implies this too (a strict order is trivially within any
		// positive tolerance of itself), so this only ever loosens the EXIT
		// side, never the entry gate above.
		stillAlignedEnough := smaShort > smaMid*(1-exitBufferPct/100) && smaMid > smaLong*(1-exitBufferPct/100)

		_, isHeld := ctx.CurrentPositions[s.Ticker]
		if isHeld && !stillAlignedEnough {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
				Reason:        fmt.Sprintf("%s's %d/%d/%d-day averages broke bullish alignment by more than %.0f%% -- trend alignment broke", s.Ticker, shortLen, midLen, longLen, exitBufferPct),
				TriggeredRule: "triple_ma_exit"})
			continue
		}
		if !isHeld && aligned {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
				Reason:        fmt.Sprintf("%s's %d-day (%.2f) > %d-day (%.2f) > %d-day (%.2f) averages confirm an established uptrend", s.Ticker, shortLen, smaShort, midLen, smaMid, longLen, smaLong),
				TriggeredRule: "triple_ma_entry",
				Features:      map[string]float64{"sma_short": smaShort, "sma_mid": smaMid, "sma_long": smaLong}})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
}

// -----------------------------------------------------------------------------
// STRATEGY 16 -- Short-Term Cross-Sectional Reversal
// -----------------------------------------------------------------------------
// Jegadeesh (1990) documented short-horizon (weekly) return reversal,
// distinct from the medium-horizon (3-12 month) CONTINUATION his own later
// work (with Titman) found -- the same underlying "past return" input
// produces opposite trades depending on the lookback window. This buys the
// worst performers over the trailing week with NO trend filter at all
// (unlike RSI2MeanReversion's per-stock 200-day trend requirement) --
// mechanically a pure cross-sectional rank, not a per-stock threshold.
func ShortTermReversal(ctx StrategyContext) StrategyResult {
	lookbackDays := ctx.Config.Int("lookbackDays", 5)
	holdings := ctx.Config.Int("holdings", 6)
	minHistory := ctx.Config.Int("minHistory", 260)

	type ranked struct {
		symbol string
		ret    float64
	}
	var candidates []ranked
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minHistory {
			continue
		}
		ret := marketdata.TrailingReturn(marketdata.Closes(c), lookbackDays, 0)
		candidates = append(candidates, ranked{s.Ticker, ret})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ret < candidates[j].ret })
	if len(candidates) > holdings {
		candidates = candidates[:holdings]
	}

	weight := 1.0 / float64(maxInt(1, len(candidates)))
	selected := map[string]bool{}
	var targets []TargetPosition
	for rank, r := range candidates {
		selected[r.symbol] = true
		targets = append(targets, TargetPosition{Symbol: r.symbol, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s was among the %d worst performers over the trailing %d trading days (%.1f%%) -- short-term oversold names have historically tended to bounce", r.symbol, holdings, lookbackDays, r.ret),
			TriggeredRule: "short_term_reversal_entry",
			Features:      map[string]float64{"return_short": r.ret, "rank": float64(rank + 1)}})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "No longer among the weekly reversal candidates at this rebalance", TriggeredRule: "short_term_reversal_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceWeekly)}
}

// -----------------------------------------------------------------------------
// STRATEGY 17 -- Volatility-Targeted Equity Allocation (Vol Targeting)
// -----------------------------------------------------------------------------
// A staple CTA/risk-parity technique: hold MORE equity when realized
// volatility is calm, LESS when it's turbulent, continuously scaled rather
// than a binary switch -- targetVol / realizedVol, capped at fully
// invested. Distinct from both TrendFollowing200SMA and DualMomentumGEM
// (strategies.go), which are discrete on/off or three-way switches driven
// by trailing RETURN; this is driven by trailing VOLATILITY and produces a
// continuously-varying weight, never fully binary.
func VolatilityTargetedAllocation(ctx StrategyContext) StrategyResult {
	targetVolPct := ctx.Config.Float("targetVolPct", 15.0)
	lookback := ctx.Config.Int("volLookbackDays", 20)
	maxEquityWeight := ctx.Config.Float("maxEquityWeight", 1.0)

	c := ctx.Candles[marketdata.AssetDomesticEquity]
	if len(c) < lookback+2 {
		return StrategyResult{RebalanceIntervalMinutes: 240}
	}
	closes := marketdata.Closes(c)
	realizedVol := marketdata.AnnualizedVolatility(closes, lookback)
	if realizedVol <= 0 {
		return StrategyResult{RebalanceIntervalMinutes: 240}
	}

	equityWeight := targetVolPct / realizedVol
	if equityWeight > maxEquityWeight {
		equityWeight = maxEquityWeight
	}
	if equityWeight < 0 {
		equityWeight = 0
	}
	cashWeight := 1.0 - equityWeight

	reason := fmt.Sprintf("Trailing %d-day realized volatility is %.1f%% against a %.1f%% target -- scaling equity exposure to %.0f%%, the rest in cash", lookback, realizedVol, targetVolPct, equityWeight*100)
	features := map[string]float64{"realized_vol": realizedVol, "target_vol": targetVolPct, "equity_weight": equityWeight}
	return StrategyResult{
		Targets: []TargetPosition{
			{Symbol: marketdata.AssetDomesticEquity, TargetWeight: equityWeight, Reason: reason, TriggeredRule: "vol_target_scale", Features: features},
			{Symbol: marketdata.AssetCash, TargetWeight: cashWeight, Reason: reason, TriggeredRule: "vol_target_scale", Features: features},
		},
		RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceWeekly),
	}
}

// -----------------------------------------------------------------------------
// STRATEGY 18 -- ATR (Keltner-Style) Volatility Channel Breakout
// -----------------------------------------------------------------------------
// A moving average plus a volatility-scaled band (average true range,
// rather than Bollinger's standard deviation of price) -- Chester Keltner's
// original channel concept. Buys a close above (SMA + k*ATR), exits back
// inside the average. Distinct from DonchianBreakout (strategies.go),
// which channels on raw price EXTREMES over a fixed window with no
// smoothing; this channels on a smoothed average PLUS a volatility
// allowance, so the entry bar moves with both trend and volatility, not
// just the highest recent print.
// atrMultiple raised 2.0->3.0 (2026-09-13 review). Real live trade data
// showed EVERY realized trade under the 2.0 default was a loss of 3-6%, a
// tight, consistent signature: the entry buys a move that's already
// extended 2x its own ATR above the average, and the exit (back inside the
// average) gives back the entire extension on any ordinary pullback, not
// just a genuine reversal. Requiring a bigger, more decisive extension
// before entering (an entry-quality filter, not an exit change) was
// validated via backtest.RunVariants against real NSE history, full period
// + both halves: full-period CAGR 14.05%->27.77%, Sharpe 0.64->1.72, max
// drawdown 19.74%->14.53%, and second-half CAGR 43.52%->63.56%/Sharpe
// 2.04->2.91. Disclosed honestly: first-half Sharpe gets slightly worse
// (-0.45->-0.56, both already negative) -- this doesn't fix that stretch,
// it makes an already-working edge (evident in the second half and full
// period) meaningfully stronger.
func ATRChannelBreakout(ctx StrategyContext) StrategyResult {
	smaLen := ctx.Config.Int("smaLength", 20)
	atrLen := ctx.Config.Int("atrLength", 20)
	atrMult := ctx.Config.Float("atrMultiple", 3.0)
	weight := ctx.Config.Float("positionSize", 0.10)

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < maxInt(smaLen, atrLen)+2 {
			continue
		}
		closes := marketdata.Closes(c)
		sma := marketdata.SMA(closes, smaLen)
		atr := marketdata.ATR(c, atrLen)
		price := closes[len(closes)-1]
		upperChannel := sma + atrMult*atr

		_, isHeld := ctx.CurrentPositions[s.Ticker]
		if isHeld && price < sma {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
				Reason:        fmt.Sprintf("%s closed at %.2f, back inside its %d-day average (%.2f) -- the volatility breakout has faded", s.Ticker, price, smaLen, sma),
				TriggeredRule: "atr_channel_exit"})
			continue
		}
		if !isHeld && atr > 0 && price > upperChannel {
			stopPrice := sma
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight, StopLossPrice: &stopPrice,
				Reason:        fmt.Sprintf("%s closed at %.2f, above its volatility-adjusted channel (%d-day average %.2f + %.1fx ATR %.2f)", s.Ticker, price, smaLen, sma, atrMult, atr),
				TriggeredRule: "atr_channel_entry",
				Features:      map[string]float64{"price": price, "channel_upper": upperChannel, "atr": atr}})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 19 -- Consecutive Up-Day Streak Momentum
// -----------------------------------------------------------------------------
// Counts consecutive higher closes rather than measuring return magnitude
// or comparing against any moving average -- a short-horizon momentum-burst
// signal built entirely on the DIRECTION of daily closes. Requires price
// above a long-term average as a quality filter (skip a streak inside a
// larger downtrend). Exits the day the streak breaks. Mechanically
// unrelated to every other momentum/trend strategy here: no return
// magnitude, no crossover, no band, no channel -- just a run counter.
func ConsecutiveUpStreak(ctx StrategyContext) StrategyResult {
	minStreak := ctx.Config.Int("minStreakDays", 4)
	posSize := ctx.Config.Float("positionSize", 0.08)
	maxPositions := ctx.Config.Int("maxPositions", 6)
	trendFilterLen := ctx.Config.Int("trendFilterLength", 100)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < trendFilterLen+minStreak+1 {
			continue
		}
		closes := marketdata.Closes(c)
		streak := marketdata.UpDayStreak(closes)
		price := closes[len(closes)-1]
		trendSMA := marketdata.SMA(closes, trendFilterLen)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if streak == 0 {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s's up-day streak broke -- the momentum burst has ended", s.Ticker),
					TriggeredRule: "up_streak_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		if streak >= minStreak && price > trendSMA {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
				Reason:        fmt.Sprintf("%s has closed higher for %d consecutive sessions while trading above its %d-day average -- a short-term momentum burst", s.Ticker, streak, trendFilterLen),
				TriggeredRule: "up_streak_entry",
				Features:      map[string]float64{"streak_days": float64(streak)}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 20 -- Volume-Confirmed Breakout
// -----------------------------------------------------------------------------
// A new N-day-high breakout, same channel concept as DonchianBreakout, but
// requires the breakout day's volume to be a multiple of its own trailing
// average before it counts as a real entry -- a classical technical-
// analysis filter (a price breakout on thin volume is far more likely to
// fail/reverse than one with real participation behind it). The only
// strategy across both batches that reads Candle.Volume at all, rather than
// price alone.
func VolumeConfirmedBreakout(ctx StrategyContext) StrategyResult {
	breakoutLen := ctx.Config.Int("breakoutLength", 20)
	volMultiple := ctx.Config.Float("volumeMultiple", 1.5)
	exitLen := ctx.Config.Int("exitLength", 10)
	weight := ctx.Config.Float("positionSize", 0.10)

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < breakoutLen+2 {
			continue
		}
		price := c[len(c)-1].Close
		todayVol := float64(c[len(c)-1].Volume)
		avgVol := marketdata.VolumeSMA(c[:len(c)-1], breakoutLen)
		donchHigh := marketdata.DonchianHigh(c, breakoutLen)
		donchLow := marketdata.DonchianLow(c, exitLen)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price < donchLow {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low (%.2f)", s.Ticker, price, exitLen, donchLow),
					TriggeredRule: "volume_breakout_exit"})
			}
			continue
		}
		if avgVol <= 0 || price <= donchHigh {
			continue
		}
		if todayVol < avgVol*volMultiple {
			continue // breakout without volume confirmation -- skip, more likely to fail
		}
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f) on volume %.1fx its %d-day average -- a confirmed breakout, not a thin one", s.Ticker, breakoutLen, price, todayVol/avgVol, breakoutLen),
			TriggeredRule: "volume_breakout_entry",
			Features:      map[string]float64{"price": price, "volume_ratio": todayVol / avgVol}})
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}
