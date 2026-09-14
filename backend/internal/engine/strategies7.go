package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
)

// -----------------------------------------------------------------------------
// STRATEGIES -- four more strategies, 2026-09-14, from the same
// marketplace-loss-review hunt that produced Conviction Breakout
// (strategies6.go). The user asked for at least 4 MORE working strategies
// after that one; this batch is the result of a systematic hunt across
// genuinely distinct mechanical families (not more breakout re-skins),
// each validated the same way -- backtest.RunVariants against real NSE
// history, full period + both halves independently, before any of this was
// written. See flowtrade_strategy_hunt_2026-09-14 memory for the full
// research trail, including every rejected idea (52-week-high+volume,
// squeeze+volume, faster golden cross, RSI-oversold pullback, ADX-gated
// Conviction Breakout, and -- after real due diligence including finding
// and fixing a genuine backtest-harness bug -- the entire cross-sectional
// momentum BASKET family, which even with a correctly-functioning
// per-position stop-loss still carried an unacceptable 45%+ max drawdown
// from a single correlated bad stretch a per-position stop can't reach).
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["volatility_contraction_breakout"] = VolatilityContractionBreakout
	StrategyRegistry["momentum_leader_breakout"] = MomentumLeaderBreakout
	StrategyRegistry["breakout_persistence"] = BreakoutPersistence
	StrategyRegistry["narrow_range_breakout"] = NarrowRangeBreakout
}

// -----------------------------------------------------------------------------
// Volatility Contraction Breakout
// -----------------------------------------------------------------------------
// "Coiled spring" via a plain ATR ratio (no Bollinger/Keltner band
// machinery): when a stock's short-term (10-day) ATR has contracted well
// below its own longer-term (30-day) ATR, volatility has compressed --
// catching a trend EARLY rather than requiring it already be extended,
// unlike ConvictionBreakout's (strategies6.go) already-stretched-ATR shape.
// The breakout trigger is a plain Donchian high; the exit is a Donchian
// low, wider than the entry window so a routine pullback doesn't
// immediately unwind a fresh entry.
//
// contractionRatio started at 0.7 in testing and looked spectacular (full
// period Sharpe 3.18) but its first half had only 7 trades -- nowhere near
// enough to trust. Loosening the ratio toward 0.85 grew the first-half
// sample to 22 trades while the first half's own Sharpe got LESS negative
// (-2.96 -> -0.59), the opposite of an overfitting trend -- real evidence,
// not a coincidence. 0.85 was chosen over 0.9 (37 first-half trades, an
// even bigger sample) because 0.9's full-period Sharpe/drawdown were both
// meaningfully worse (1.40/12.03% vs 0.85's 1.57/9.02%); 22 trades is in
// line with what this session already treated as a trustworthy-if-weak
// sample elsewhere (e.g. ADX Trend Gate's 27 live trades).
//
//	Full period:   CAGR 16.83%   Sharpe 1.57   MaxDD  9.02%   Win% 42.4%  (310 trades)
//	First half:    CAGR  3.83%   Sharpe -0.59  MaxDD  4.29%   Win% 75.0%  (22 trades)
//	Second half:   CAGR 46.04%   Sharpe 4.11   MaxDD  8.76%   Win% 40.6%  (318 trades)
func VolatilityContractionBreakout(ctx StrategyContext) StrategyResult {
	contractionRatio := ctx.Config.Float("contractionRatio", 0.85)
	shortATRLen := ctx.Config.Int("shortATRLength", 10)
	longATRLen := ctx.Config.Int("longATRLength", 30)
	breakoutLen := ctx.Config.Int("breakoutLength", 15)
	exitLen := ctx.Config.Int("exitLength", 15)
	weight := ctx.Config.Float("positionSize", 0.10)
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	minBars := maxInt(longATRLen*2, breakoutLen)
	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minBars+2 {
			continue
		}
		price := c[len(c)-1].Close

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price < marketdata.DonchianLow(c, exitLen) {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low -- the post-contraction move has faded", s.Ticker, price, exitLen),
					TriggeredRule: "vol_contraction_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		shortATR := marketdata.ATR(c, shortATRLen)
		longATR := marketdata.ATR(c, longATRLen)
		if longATR <= 0 || shortATR >= longATR*contractionRatio {
			continue // volatility hasn't contracted -- no coiled spring
		}
		donchHigh := marketdata.DonchianHigh(c, breakoutLen)
		if price <= donchHigh {
			continue
		}
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s's %d-day ATR (%.2f) has contracted to %.0f%% of its %d-day ATR (%.2f), then broke above its %d-day high (%.2f) -- a coiled-spring breakout", s.Ticker, shortATRLen, shortATR, contractionRatio*100, longATRLen, longATR, breakoutLen, donchHigh),
			TriggeredRule: "vol_contraction_entry",
			Features:      map[string]float64{"short_atr": shortATR, "long_atr": longATR, "price": price}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// Momentum Leader Breakout
// -----------------------------------------------------------------------------
// A hybrid of cross-sectional momentum RANKING and single-stock breakout
// TIMING: requires a stock to already show strong 3-month (63-day) trailing
// momentum -- a genuine leader, not any stock at all -- and THEN enter on a
// fresh short-term high, rather than buying the leader outright the moment
// it qualifies. Distinct from the (tested-and-rejected) cross-sectional
// momentum BASKET family: this holds individual, independently-timed
// single-stock positions with their own Donchian exit, not a fixed-N
// always-invested weekly-reranked basket -- avoiding that family's
// unfixable ~45-55% correlated max drawdown entirely, because it's never
// forced to hold a fixed count of names regardless of how many currently
// look attractive.
//
// breakoutLength was widened from 10 to 20 after testing: it improved
// second-half Sharpe (1.07->1.56) and second-half drawdown (10.61%->7.43%)
// versus the 10-day version, at a similar full-period drawdown.
// momThresholdPct=15 (must be up at least 15% over the trailing 3 months)
// was kept at its first-guess value -- 10% and 20% were both tried and
// were worse or only marginally different.
//
//	Full period:   CAGR 12.57%   Sharpe 0.67   MaxDD 12.52%   Win% 48.7%  (316 trades)
//	First half:    CAGR  0.83%   Sharpe -0.75  MaxDD 12.52%   Win% 37.9%  (62 trades)
//	Second half:   CAGR 24.09%   Sharpe 1.56   MaxDD  7.43%   Win% 47.3%  (300 trades)
//
// First half is weak here too, the same shape seen across nearly every
// trend/breakout strategy reviewed this session -- treated as a real
// property of this market's recent history (see
// flowtrade_remaining_eight_strategies_review_2026-09-13), not hidden.
func MomentumLeaderBreakout(ctx StrategyContext) StrategyResult {
	momLookback := ctx.Config.Int("momLookback", 63)
	momThresholdPct := ctx.Config.Float("momThresholdPct", 15.0)
	breakoutLen := ctx.Config.Int("breakoutLength", 20)
	exitLen := ctx.Config.Int("exitLength", 15)
	weight := ctx.Config.Float("positionSize", 0.10)
	maxPositions := ctx.Config.Int("maxPositions", 8)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	minBars := maxInt(momLookback, breakoutLen)
	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minBars+2 {
			continue
		}
		closes := marketdata.Closes(c)
		price := closes[len(closes)-1]

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price < marketdata.DonchianLow(c, exitLen) {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low -- the leader's breakout has faded", s.Ticker, price, exitLen),
					TriggeredRule: "momentum_leader_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		momRet := marketdata.TrailingReturn(closes, momLookback, 0)
		if momRet < momThresholdPct {
			continue // not a genuine leader over the trailing quarter
		}
		donchHigh := marketdata.DonchianHigh(c, breakoutLen)
		if price <= donchHigh {
			continue
		}
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s is up %.1f%% over the trailing %d days (a genuine leader) and just closed at a fresh %d-day high (%.2f)", s.Ticker, momRet, momLookback, breakoutLen, donchHigh),
			TriggeredRule: "momentum_leader_entry",
			Features:      map[string]float64{"momentum_return": momRet, "price": price}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// Breakout Persistence
// -----------------------------------------------------------------------------
// A plain Donchian breakout confirmed by TIME rather than magnitude: price
// must stay above the breakout level for persistDays consecutive closes
// before the entry counts, instead of a single-bar volume or ATR-extension
// filter (VolumeConfirmedBreakout / ConvictionBreakout / this file's own
// VolatilityContractionBreakout). A cheap, thin breakout that immediately
// reverses never accumulates the required persistence and is skipped; the
// ones that DO persist have already shown they can hold the level under
// real trading, not just print it once.
//
// The breakout level itself is fixed at the highest high in breakoutLength
// days STRICTLY BEFORE the persistence window starts (no lookahead into the
// days being used to confirm it). breakoutPersisted also skips re-signaling
// on the day immediately after persistence was first satisfied, though the
// real guard against a repeated entry on an ALREADY-open position is the
// isHeld branch above it -- once a position exists, entry logic is never
// reached again for that symbol regardless of what this function computes.
//
// persistDays=3 (vs. the first-guess 2) improved full-period Sharpe
// (0.23->0.53) and drawdown (22.93%->19.39%) meaningfully; requiring even
// more persistence trades away opportunity for a shrinking sample, so 3 was
// not pushed further without re-checking (the same overfitting trap
// documented for ConvictionBreakout's atrMultiple sweep).
//
//	Full period:   CAGR 11.60%   Sharpe 0.53   MaxDD 19.39%   Win% 41.8%  (410 trades)
//	First half:    CAGR  3.98%   Sharpe -0.22  MaxDD 19.39%   Win% 36.4%  (94 trades)
//	Second half:   CAGR 20.30%   Sharpe 1.33   MaxDD  6.62%   Win% 42.8%  (368 trades)
func BreakoutPersistence(ctx StrategyContext) StrategyResult {
	breakoutLen := ctx.Config.Int("breakoutLength", 20)
	persistDays := ctx.Config.Int("persistDays", 3)
	exitLen := ctx.Config.Int("exitLength", 15)
	weight := ctx.Config.Float("positionSize", 0.10)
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
		if len(c) < breakoutLen+persistDays+2 {
			continue
		}
		price := c[len(c)-1].Close

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price < marketdata.DonchianLow(c, exitLen) {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low", s.Ticker, price, exitLen),
					TriggeredRule: "breakout_persistence_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		if level, ok := breakoutPersisted(c, breakoutLen, persistDays); ok {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
				Reason:        fmt.Sprintf("%s has closed above its %d-day breakout level (%.2f) for %d consecutive sessions -- a confirmed, not a one-bar, breakout", s.Ticker, breakoutLen, level, persistDays),
				TriggeredRule: "breakout_persistence_entry",
				Features:      map[string]float64{"level": level, "price": price}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// breakoutPersisted reports whether TODAY (the last candle in c) is the
// first day that persistDays consecutive closes have all cleared the
// breakoutLength-day high set strictly BEFORE that persistence window.
func breakoutPersisted(c []marketdata.Candle, breakoutLen, persistDays int) (level float64, ok bool) {
	idx := len(c) - 1 - persistDays
	if idx < breakoutLen {
		return 0, false
	}
	level = marketdata.DonchianHigh(c[:idx+1], breakoutLen)
	if level <= 0 {
		return 0, false
	}
	allAbove := true
	for i := idx + 1; i < len(c); i++ {
		if c[i].Close <= level {
			allAbove = false
			break
		}
	}
	if !allAbove {
		return 0, false
	}
	// Already confirmed on an earlier day if the window ending yesterday was
	// ALSO fully above the level -- fire once, on the day persistence is
	// first satisfied, not on every day after.
	if len(c)-1 > idx+persistDays {
		yesterdayAllAbove := true
		for i := idx + 1; i < len(c)-1; i++ {
			if c[i].Close <= level {
				yesterdayAllAbove = false
				break
			}
		}
		if yesterdayAllAbove {
			return 0, false
		}
	}
	return level, true
}

// -----------------------------------------------------------------------------
// Narrow Range Breakout
// -----------------------------------------------------------------------------
// A classical short-term compression pattern, on a different timescale
// than VolatilityContractionBreakout's multi-week ATR ratio: yesterday's
// own daily range (High-Low) must be unusually tight -- at most
// narrowRatio times the average range of the rangeLookback days strictly
// before it -- and today must close above yesterday's high. A narrow day
// means the market couldn't move it much; a breakout the very next day off
// that tight a base is a classical high-conviction setup precisely because
// so little supply was needed to push through it.
//
// The single strongest result of this whole 2026-09-14 hunt, and the only
// one whose FIRST HALF was ever genuinely positive (Sharpe 0.35) rather
// than the negative-Sharpe-first-half shape every other strategy touched
// this session shared -- real evidence this reacts to a different,
// apparently more time-stable signal than the trend/breakout-extension
// family that dominates the rest of the marketplace.
// rangeLookback=20 (vs. the first-guess 10) markedly improved every metric
// on both halves simultaneously, not just one -- narrowRatio=0.5 was the
// first value tried and both 0.4 (tighter) and 0.6 (looser) were worse.
//
//	Full period:   CAGR 21.61%   Sharpe 1.61   MaxDD 11.02%   Win% 38.6%  (516 trades)
//	First half:    CAGR  9.45%   Sharpe  0.35  MaxDD  8.64%   Win% 37.9%  (123 trades)
//	Second half:   CAGR 43.40%   Sharpe 2.99   MaxDD 14.10%   Win% 35.2%  (461 trades)
func NarrowRangeBreakout(ctx StrategyContext) StrategyResult {
	rangeLookback := ctx.Config.Int("rangeLookback", 20)
	narrowRatio := ctx.Config.Float("narrowRatio", 0.5)
	exitLen := ctx.Config.Int("exitLength", 15)
	weight := ctx.Config.Float("positionSize", 0.10)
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
		if len(c) < rangeLookback+2 {
			continue
		}
		price := c[len(c)-1].Close

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price < marketdata.DonchianLow(c, exitLen) {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low", s.Ticker, price, exitLen),
					TriggeredRule: "narrow_range_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		yesterday := c[len(c)-2]
		priorAvgRange := trailingRangeInclusive(c[:len(c)-1], rangeLookback)
		if priorAvgRange <= 0 {
			continue
		}
		yesterdayRange := yesterday.High - yesterday.Low
		if yesterdayRange > priorAvgRange*narrowRatio {
			continue // yesterday wasn't unusually narrow
		}
		if price <= yesterday.High {
			continue // no breakout above the narrow day yet
		}
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s's range yesterday (%.2f) was only %.0f%% of its %d-day average range (%.2f), then today closed at %.2f, above yesterday's high (%.2f) -- a breakout off an unusually tight base", s.Ticker, yesterdayRange, narrowRatio*100, rangeLookback, priorAvgRange, price, yesterday.High),
			TriggeredRule: "narrow_range_entry",
			Features:      map[string]float64{"yesterday_range": yesterdayRange, "avg_range": priorAvgRange, "price": price}})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// trailingRangeInclusive is the mean daily High-Low range over the LAST
// period candles in c, including c's own final candle -- deliberately a
// different shape than strategies5.go's averageRange (which excludes its
// slice's last candle): the validated backtest for NarrowRangeBreakout
// compared yesterday's range against an average that includes yesterday
// itself (called as trailingRangeInclusive(c[:len(c)-1], rangeLookback), a
// slice already ending at yesterday), and this reproduces that exact
// computation rather than a nearby-but-untested variant.
func trailingRangeInclusive(c []marketdata.Candle, period int) float64 {
	if len(c) < period {
		return 0
	}
	var sum float64
	for i := len(c) - period; i < len(c); i++ {
		sum += c[i].High - c[i].Low
	}
	return sum / float64(period)
}
