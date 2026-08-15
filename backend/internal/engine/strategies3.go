package engine

import (
	"flowtrade/internal/marketdata"
	"flowtrade/internal/risk"
	"fmt"
	"math"
	"time"
)

// -----------------------------------------------------------------------------
// STRATEGIES 21-25 -- a third batch, added after a plain-language discussion
// with the platform owner about what else was worth trying beyond the first
// twenty. Same ground rules as strategies2.go: real, Yahoo-sourced daily
// OHLCV only, no fundamentals. Two of these are long-only redesigns of
// classically two-sided ideas -- see PairsRelativeRotation's own doc comment
// for why a textbook long/short pairs trade becomes a rotation here, and
// TurtleSoupReversal's for why only the bullish half of the original Turtle
// Soup pattern exists. This platform is long-only NSE cash equity
// (risk.RoundBuyQty/RoundSellQty, whole shares, no margin product) -- see
// session_strategies.go's identical note for the first place this
// constraint shaped a strategy.
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["bollinger_keltner_squeeze"] = BollingerKeltnerSqueeze
	StrategyRegistry["turn_of_month"] = TurnOfMonthEffect
	StrategyRegistry["pairs_relative_rotation"] = PairsRelativeRotation
	StrategyRegistry["adx_trend_gate"] = ADXGatedTrendEntry
	StrategyRegistry["turtle_soup_reversal"] = TurtleSoupReversal
}

// -----------------------------------------------------------------------------
// STRATEGY 21 -- Bollinger-Keltner Squeeze (TTM Squeeze)
// -----------------------------------------------------------------------------
// John Carter's "squeeze": when Bollinger Bands (price-standard-deviation
// based) contract inside the Keltner Channel (ATR-based), volatility has
// compressed to an unusually tight range -- a coiled spring. The signal is
// the RELEASE: the bar the Bollinger Bands expand back outside the Keltner
// Channel. Direction is read off price against the Keltner midline (an EMA)
// rather than the full linear-regression momentum histogram the original
// indicator uses -- a deliberate simplification, not a claim to reproduce
// TTM's exact oscillator.
func BollingerKeltnerSqueeze(ctx StrategyContext) StrategyResult {
	bbPeriod := ctx.Config.Int("bbPeriod", 20)
	bbStdDev := ctx.Config.Float("bbStdDev", 2.0)
	kcPeriod := ctx.Config.Int("kcPeriod", 20)
	kcMultiple := ctx.Config.Float("kcMultiple", 1.5)
	posSize := ctx.Config.Float("positionSize", 0.08)
	maxPositions := ctx.Config.Int("maxPositions", 6)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	squeezeOn := func(closes []float64, candles []marketdata.Candle) bool {
		_, bbUpper, bbLower := marketdata.BollingerBands(closes, bbPeriod, bbStdDev)
		_, kcUpper, kcLower := marketdata.KeltnerChannels(candles, kcPeriod, kcMultiple)
		return bbUpper < kcUpper && bbLower > kcLower
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < maxInt(bbPeriod, kcPeriod)+2 {
			continue
		}
		closes := marketdata.Closes(c)
		price := closes[len(closes)-1]
		kcMiddle, _, _ := marketdata.KeltnerChannels(c, kcPeriod, kcMultiple)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if price < kcMiddle {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed back below its Keltner midline (%.2f) -- the squeeze breakout has faded", s.Ticker, kcMiddle),
					TriggeredRule: "squeeze_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}

		squeezeWasOn := squeezeOn(closes[:len(closes)-1], c[:len(c)-1])
		released := squeezeWasOn && !squeezeOn(closes, c)
		if released && price > kcMiddle {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
				Reason:        fmt.Sprintf("%s's Bollinger Bands just expanded back outside its Keltner Channel after a volatility squeeze, with price (%.2f) above the channel midline (%.2f) -- a bullish squeeze release", s.Ticker, price, kcMiddle),
				TriggeredRule: "squeeze_entry",
				Features:      map[string]float64{"price": price, "kc_middle": kcMiddle}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 22 -- Turn-of-the-Month Effect
// -----------------------------------------------------------------------------
// A documented calendar anomaly (Ariel 1987, replicated across multiple
// markets including India): equity returns cluster around month
// boundaries -- the last handful of trading days of one month through the
// first handful of the next -- far more than a uniform distribution across
// the month would predict. Trades the broad-market sleeve (NIFTYBEES, the
// same proxy TrendFollowing200SMA/VolatilityTargetedAllocation use) rather
// than ranking individual stocks, since this is a market-wide effect, not a
// stock-picking one. Sits in cash the rest of the month.
func TurnOfMonthEffect(ctx StrategyContext) StrategyResult {
	daysBeforeMonthEnd := ctx.Config.Int("daysBeforeMonthEnd", 2)
	daysAfterMonthStart := ctx.Config.Int("daysAfterMonthStart", 3)
	posSize := ctx.Config.Float("positionSize", 0.9)

	c := ctx.Candles[marketdata.AssetDomesticEquity]
	if len(c) < 5 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
	}

	inWindow := tradingDaysUntilMonthEnd(ctx.Now) < daysBeforeMonthEnd || tradingDayOfMonth(ctx.Now) <= daysAfterMonthStart

	equityWeight := 0.0
	reason := fmt.Sprintf("Outside the turn-of-month window (last %d / first %d trading days of the month) -- sitting in cash", daysBeforeMonthEnd, daysAfterMonthStart)
	rule := "turn_of_month_flat"
	if inWindow {
		equityWeight = posSize
		reason = fmt.Sprintf("Inside the turn-of-month window (last %d / first %d trading days of the month) -- a calendar effect documented across multiple markets", daysBeforeMonthEnd, daysAfterMonthStart)
		rule = "turn_of_month_entry"
	}
	cashWeight := 1.0 - equityWeight

	return StrategyResult{
		Targets: []TargetPosition{
			{Symbol: marketdata.AssetDomesticEquity, TargetWeight: equityWeight, Reason: reason, TriggeredRule: rule},
			{Symbol: marketdata.AssetCash, TargetWeight: cashWeight, Reason: reason, TriggeredRule: rule},
		},
		RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily),
	}
}

// isEngineTradingDay is a small local copy of the same weekday+holiday check
// internal/report/scheduler.go's (unexported) isTradingDay makes -- that
// helper isn't exported, and this is the only other place in the codebase
// that needs to walk a calendar counting real trading days rather than
// calendar ones.
func isEngineTradingDay(t time.Time) bool {
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && !risk.IsMarketHoliday(t)
}

// tradingDaysUntilMonthEnd counts real trading days remaining in t's own
// calendar month, walking forward from t (exclusive) until the month rolls
// over.
func tradingDaysUntilMonthEnd(t time.Time) int {
	count := 0
	for d := t.AddDate(0, 0, 1); d.Month() == t.Month(); d = d.AddDate(0, 0, 1) {
		if isEngineTradingDay(d) {
			count++
		}
	}
	return count
}

// tradingDayOfMonth counts how many real trading days have elapsed since
// (and including) the first trading day of t's calendar month, up to and
// including t itself.
func tradingDayOfMonth(t time.Time) int {
	count := 0
	for d := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location()); !d.After(t); d = d.AddDate(0, 0, 1) {
		if isEngineTradingDay(d) {
			count++
		}
	}
	return count
}

// -----------------------------------------------------------------------------
// STRATEGY 23 -- Pairs Relative-Value Rotation (TCS / Infosys)
// -----------------------------------------------------------------------------
// Classic pairs trading/statistical arbitrage goes long the cheap leg AND
// short the rich leg of two historically co-moving instruments, betting on
// the spread reverting -- FlowTrade permits no short positions at all (see
// risk.RoundSellQty/risk.ValidateManual: "FlowTrade does not permit short
// positions", 0x leverage by policy). This is the long-only redesign: rather
// than shorting the rich leg, it simply holds NOTHING in it and rotates 100%
// of this automation's capital into whichever leg is currently cheap
// relative to the other, going to cash once the spread has reverted back
// near its own mean. Same "hold one of several sleeve keys, zero the rest"
// shape as DualMomentumGEM, just on two individual stocks instead of two
// asset classes.
//
// TCS and Infosys are both large-cap Indian IT services majors -- the
// standard textbook example of a domestically correlated pair on the NSE.
// The pair is configurable (legA/legB) but defaults to this one.
func PairsRelativeRotation(ctx StrategyContext) StrategyResult {
	legA := ctx.Config.String("legA", "TCS")
	legB := ctx.Config.String("legB", "INFY")
	lookback := ctx.Config.Int("lookbackDays", 60)
	entryZ := ctx.Config.Float("entryZ", 1.5)
	exitZ := ctx.Config.Float("exitZ", 0.3)
	posSize := ctx.Config.Float("positionSize", 0.9)

	candlesA := ctx.Candles[legA]
	candlesB := ctx.Candles[legB]
	if len(candlesA) < lookback+2 || len(candlesB) < lookback+2 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
	}
	closesA := marketdata.Closes(candlesA)
	closesB := marketdata.Closes(candlesB)
	tailA := closesA[len(closesA)-lookback-1:]
	tailB := closesB[len(closesB)-lookback-1:]

	n := len(tailA)
	if len(tailB) < n {
		n = len(tailB)
	}
	spreads := make([]float64, 0, n-1)
	for i := 1; i < n; i++ {
		spreads = append(spreads, math.Log(tailA[i])-math.Log(tailB[i]))
	}
	if len(spreads) < 2 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
	}

	mean := 0.0
	for _, sp := range spreads {
		mean += sp
	}
	mean /= float64(len(spreads))
	var variance float64
	for _, sp := range spreads {
		variance += (sp - mean) * (sp - mean)
	}
	variance /= float64(len(spreads))
	stddev := math.Sqrt(variance)
	if stddev <= 0 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
	}

	currentSpread := math.Log(closesA[len(closesA)-1]) - math.Log(closesB[len(closesB)-1])
	z := (currentSpread - mean) / stddev
	reasonBase := fmt.Sprintf("%s/%s log-spread z-score is %.2f (%d-day mean %.4f, stddev %.4f)", legA, legB, z, lookback, mean, stddev)

	_, heldA := ctx.CurrentPositions[legA]
	_, heldB := ctx.CurrentPositions[legB]

	var targets []TargetPosition
	switch {
	case heldA:
		if z >= -exitZ {
			targets = append(targets, TargetPosition{Symbol: legA, TargetWeight: 0,
				Reason: reasonBase + " -- spread has reverted back toward its mean, exiting", TriggeredRule: "pairs_exit"})
		}
	case heldB:
		if z <= exitZ {
			targets = append(targets, TargetPosition{Symbol: legB, TargetWeight: 0,
				Reason: reasonBase + " -- spread has reverted back toward its mean, exiting", TriggeredRule: "pairs_exit"})
		}
	default:
		if z < -entryZ {
			targets = append(targets, TargetPosition{Symbol: legA, TargetWeight: posSize,
				Reason:        reasonBase + fmt.Sprintf(" -- %s is cheap relative to %s, rotating into %s", legA, legB, legA),
				TriggeredRule: "pairs_entry_a", Features: map[string]float64{"z_score": z, "spread": currentSpread, "mean": mean, "stddev": stddev}})
		} else if z > entryZ {
			targets = append(targets, TargetPosition{Symbol: legB, TargetWeight: posSize,
				Reason:        reasonBase + fmt.Sprintf(" -- %s is cheap relative to %s, rotating into %s", legB, legA, legB),
				TriggeredRule: "pairs_entry_b", Features: map[string]float64{"z_score": z, "spread": currentSpread, "mean": mean, "stddev": stddev}})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceDaily)}
}

// -----------------------------------------------------------------------------
// STRATEGY 24 -- ADX-Gated Trend Entry
// -----------------------------------------------------------------------------
// A trend-strength FILTER layered in front of a trend-following entry,
// rather than a trend signal on its own: Wilder's ADX measures how strongly
// a market is trending regardless of direction, so requiring ADX above a
// threshold before taking a moving-average trend entry is meant to skip the
// whipsaw-prone chop a raw crossover (GoldenCross, TripleMovingAverageAlignment)
// would otherwise trade through. +DI leading -DI supplies the direction ADX
// itself doesn't carry.
func ADXGatedTrendEntry(ctx StrategyContext) StrategyResult {
	adxPeriod := ctx.Config.Int("adxPeriod", 14)
	adxThreshold := ctx.Config.Float("adxThreshold", 25)
	trendSMALen := ctx.Config.Int("trendSMALength", 50)
	posSize := ctx.Config.Float("positionSize", 0.08)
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
		if len(c) < maxInt(adxPeriod*2+1, trendSMALen)+2 {
			continue
		}
		closes := marketdata.Closes(c)
		price := closes[len(closes)-1]
		trendSMA := marketdata.SMA(closes, trendSMALen)
		adx, plusDI, minusDI := marketdata.ADX(c, adxPeriod)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if adx < adxThreshold || price < trendSMA {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s's ADX fell to %.1f or price broke its %d-day average -- the trend that justified this entry has weakened", s.Ticker, adx, trendSMALen),
					TriggeredRule: "adx_gate_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		if adx >= adxThreshold && plusDI > minusDI && price > trendSMA {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
				Reason:        fmt.Sprintf("%s's %d-day ADX is %.1f (above the %.0f trend-strength gate) with +DI (%.1f) leading -DI (%.1f), confirming a genuine uptrend rather than a choppy range", s.Ticker, adxPeriod, adx, adxThreshold, plusDI, minusDI),
				TriggeredRule: "adx_gate_entry",
				Features:      map[string]float64{"adx": adx, "plus_di": plusDI, "minus_di": minusDI}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 25 -- Turtle Soup (Failed-Breakdown Reversal)
// -----------------------------------------------------------------------------
// Linda Bradford Raschke's "Turtle Soup": a deliberate fade of the original
// Turtle system's own entry signal. When price breaks below its trailing
// N-day low -- exactly the kind of breakdown DonchianBreakout enters ON --
// but closes back above that broken level within a day or two, the
// breakdown likely swept out the stop-loss orders sitting just below the
// range (a "stop hunt") rather than starting a real move, and often
// reverses hard. The original pattern is symmetric (fades failed breakOUTs
// too, entering short); only the bullish half exists here, for the same
// long-only reason PairsRelativeRotation and session_strategies.go's three
// strategies are each missing their short half.
func TurtleSoupReversal(ctx StrategyContext) StrategyResult {
	lookback := ctx.Config.Int("lookbackDays", 20)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 1.5)
	posSize := ctx.Config.Float("positionSize", 0.08)
	maxPositions := ctx.Config.Int("maxPositions", 6)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < lookback+3 {
			continue
		}
		atr := marketdata.ATR(c, 14)
		today := c[len(c)-1]

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			stopPrice := pos.AvgCost - atrStopMult*atr
			if today.Close < stopPrice {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %.1fxATR stop (%.2f) -- the reversal failed to hold", s.Ticker, today.Close, atrStopMult, stopPrice),
					TriggeredRule: "turtle_soup_exit"})
			}
			continue
		}
		if heldCount >= maxPositions || atr <= 0 {
			continue
		}

		// priorLow excludes yesterday itself -- the N-day low over the days
		// BEFORE yesterday, the level a genuine breakdown has to clear.
		priorLow := marketdata.DonchianLow(c[:len(c)-1], lookback)
		yesterday := c[len(c)-2]
		if priorLow <= 0 {
			continue
		}
		brokeDown := yesterday.Low < priorLow
		reclaimed := today.Close > priorLow
		if brokeDown && reclaimed {
			stopPrice := yesterday.Low - 0.5*atr
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize, StopLossPrice: &stopPrice,
				Reason:        fmt.Sprintf("%s broke below its prior %d-day low (%.2f) yesterday but closed back above it today (%.2f) -- a failed breakdown, the classic Turtle Soup reversal", s.Ticker, lookback, priorLow, today.Close),
				TriggeredRule: "turtle_soup_entry",
				Features:      map[string]float64{"prior_low": priorLow, "yesterday_low": yesterday.Low, "close": today.Close}})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}
