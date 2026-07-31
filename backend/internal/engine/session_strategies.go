package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
	"math"
)

// -----------------------------------------------------------------------------
// STRATEGIES 23-25 -- SESSION-TIMED STRATEGIES
// -----------------------------------------------------------------------------
// Requested as "pre-open market based", "after 3:30 market based" and "SGX
// Nifty based". All three are built from a real research pass (sources in
// each strategy's own comment) rather than assumed technique, and all three
// differ from strategies 1-22 in one structural way: they care what TIME it
// is, not just what the price series says. See session.go for the clock and
// bar-freshness vocabulary they share.
//
// THE EXECUTION CONSTRAINT, stated once here because it bounds all three and
// is the single most important thing to understand before deploying any of
// them.
//
// This engine can only act between 09:15 and 15:30 IST. risk.CheckMarketGate
// refuses to let a tick proceed outside NSE's continuous session, and that is
// correct -- but it means the two auction windows these strategies are NAMED
// after are both unreachable:
//
//	09:00-09:15  pre-open call auction   -- engine not ticking
//	15:40-16:00  post-close session      -- engine not ticking
//
// So none of these strategies trades IN the auction. What they do instead:
//
//	PreOpenGapFade   reads the price the pre-open auction DISCOVERED. NSE's
//	                 opening print at 09:15 is the equilibrium price of the
//	                 09:00-09:08 order collection and 09:08-09:12 matching
//	                 phases -- which means the daily bar's Open field IS the
//	                 pre-open session's output. No separate pre-open feed is
//	                 needed to act on pre-open price discovery, and this app
//	                 does not have one.
//
//	OvernightDrift   enters near 15:20 and exits near 09:20, not at the
//	                 15:30 close and 09:15 open. That is a compromise forced
//	                 by the gate above -- but it is also, independently, what
//	                 Zerodha's own writeup of this effect recommends testing
//	                 on, precisely because close-to-open figures are not
//	                 tradeable numbers. The measured effect and the
//	                 implementable one are NOT the same size, and the
//	                 difference is where an edge this thin can disappear
//	                 entirely.
//
//	GlobalCueGap     reads a completed overnight US session, which settles
//	                 hours before India opens. Timing is not a constraint for
//	                 its INPUT; only for its execution, which is intraday.
//
// A second constraint, smaller but real: fills book at the reference price
// (engine.referencePrice = the newest stored bar's close), and the collector
// refreshes that bar on a budget-derived interval, so a fill lands at a price
// up to one poll interval stale. Fine for a strategy holding for months;
// material for one measuring a 0.05% overnight drift. Sized accordingly in
// each seed config's MinCapital and risk level.
//
// WHAT IS DELIBERATELY NOT HERE: none of these three shorts. Gap-up fades,
// over-reaction fades and negative-cue trades are all real halves of the
// published research and all of them require selling something you don't own.
// This platform is long-only NSE cash equity (risk.RoundBuyQty/RoundSellQty,
// whole shares, no margin product), so each strategy below implements only
// the long half and says so in its own comment rather than silently
// presenting half a strategy as the whole one.
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["preopen_gap_fade"] = PreOpenGapFade
	StrategyRegistry["overnight_drift"] = OvernightDrift
	StrategyRegistry["global_cue_gap"] = GlobalCueGap
}

// gapPercent is the overnight gap: today's opening print against yesterday's
// close, as a percentage. Positive is a gap up.
//
// On NSE this is not merely "the first trade of the day" -- the opening print
// is the call auction's equilibrium price, the single price at which the
// largest volume of accumulated pre-open orders could cross. It is the market
// clearing an entire order book at once against overnight information, which
// is why all three strategies here treat it as a distinct signal rather than
// just another tick.
func gapPercent(todayOpen, prevClose float64) float64 {
	if prevClose <= 0 {
		return 0
	}
	return (todayOpen - prevClose) / prevClose * 100
}

// -----------------------------------------------------------------------------
// STRATEGY 23 -- Pre-Open Gap Fade
// -----------------------------------------------------------------------------
// Trades the NSE pre-open call auction's own output: a stock whose 09:15
// equilibrium price came in materially BELOW yesterday's close, in the size
// band where gaps have historically tended to fill, once it has started
// recovering off that auction price.
//
// The research this implements:
//
//   - Gap size decides gap-fill odds, and the relationship is strong. Small
//     Nifty gaps (under ~70 points, roughly 0.3%) have been reported filling
//     within the first 90 minutes about 62% of the time, while gaps of 1%+
//     filled the same session only about 29% of the time. The band below is
//     set from that: big enough to be a real dislocation rather than noise,
//     small enough that the fill is still the base case.
//   - Volume separates continuation from fade -- a gap on heavy volume is
//     institutions transacting INTO it and tends to continue; a gap on thin
//     volume tends to be given back. This strategy cannot use that filter
//     directly (see confirmation below).
//   - Practitioner guidance is consistently to wait for the 09:45-10:00
//     window before committing to a gap trade, by which point the initial
//     direction has either confirmed or reversed. entryFromMinutes defaults
//     to that window rather than to the open.
//
// WHY ONLY GAP-DOWNS. The better-documented half of this effect is fading gap
// UPS (small 1-1.5% gap-ups have been measured closing below their open 55.4%
// of the time, average intraday return -0.32%). Fading a gap up means selling
// stock you don't hold. Long-only, so this trades the mirror case -- buying a
// gap DOWN back toward the prior close -- which is the same mean-reversion
// thesis applied to the side that can actually be expressed here, and it is
// the weaker-evidenced half. Deploy accordingly.
//
// WHY "has started recovering" INSTEAD OF A VOLUME FILTER. The clean version
// of the volume test needs the breakout bar's own volume against its trailing
// average, which is what VolumeConfirmedBreakout (strategies2.go) does with
// completed daily bars. Here the current day's bar is still forming: its
// volume is a partial, time-of-day-dependent number, and comparing a
// half-session's volume against a full session's average would read as "thin"
// every morning by construction. Rather than scale it by elapsed session
// fraction -- which invents a within-day volume distribution this app has no
// data for -- the confirmation is taken from price directly: the stock must
// have traded back ABOVE its auction price by the time we look. That is the
// same question ("did the sellers who caused this gap keep selling?") asked
// with data that is actually trustworthy at 09:45.
func PreOpenGapFade(ctx StrategyContext) StrategyResult {
	minGapPct := ctx.Config.Float("minGapDownPct", 0.75)
	maxGapPct := ctx.Config.Float("maxGapDownPct", 3.0)
	entryFrom := ctx.Config.Int("entryFromMinutes", 30)        // 09:45
	entryTo := ctx.Config.Int("entryToMinutes", 75)            // 10:30
	flattenAfter := ctx.Config.Int("flattenAfterMinutes", 355) // 15:10
	stopBelowOpenPct := ctx.Config.Float("stopBelowOpenPct", 1.0)
	posSize := ctx.Config.Float("positionSize", 0.08)
	maxPositions := ctx.Config.Int("maxPositions", 4)
	trendFilterLen := ctx.Config.Int("trendFilterLength", 100)

	inEntryWindow := inSessionWindow(ctx.Now, entryFrom, entryTo)
	pastFlatten := minutesIntoSession(ctx.Now) >= flattenAfter

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < trendFilterLen+2 {
			continue
		}

		_, isHeld := ctx.CurrentPositions[s.Ticker]

		// Time-based flatten is checked BEFORE the bar-freshness gate, and
		// deliberately so. This is an intraday strategy: carrying a position
		// overnight is not a smaller version of the intended trade, it is a
		// different trade with a different risk profile that the user did not
		// choose. So the end-of-day exit must not be conditional on the
		// collector being current -- a stale bar is a reason to fill at a
		// slightly old price, not a reason to hold something overnight that
		// was never meant to be held overnight.
		if isHeld && pastFlatten && ctx.CanExit(s.Ticker) {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
				Reason:        fmt.Sprintf("Closing %s before the end of the session -- this is an intraday gap trade and does not hold positions overnight", s.Ticker),
				TriggeredRule: "preopen_gap_flatten"})
			continue
		}

		// Everything past this point reads TODAY's opening auction price, so
		// it needs today's bar. See session.go's isCurrentSessionBar: acting
		// on yesterday's Open here would be reading a different day's
		// auction, with no error to show for it.
		if !isCurrentSessionBar(c, ctx.Now) {
			continue
		}

		today := c[len(c)-1]
		prevClose := c[len(c)-2].Close
		price := today.Close // the running bar's close is the live price
		gapPct := gapPercent(today.Open, prevClose)

		if isHeld {
			if !ctx.CanExit(s.Ticker) {
				continue
			}
			stopPrice := today.Open * (1 - stopBelowOpenPct/100)
			switch {
			case price >= prevClose:
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s has traded back up to yesterday's close of %.2f -- the opening gap has filled, which is the whole trade", s.Ticker, prevClose),
					TriggeredRule: "preopen_gap_filled"})
			case price <= stopPrice:
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s has fallen %.1f%% below its %.2f opening auction price -- sellers kept selling, so the fade thesis is wrong", s.Ticker, stopBelowOpenPct, today.Open),
					TriggeredRule: "preopen_gap_stop"})
			}
			continue
		}

		if !inEntryWindow || heldCount >= maxPositions {
			continue
		}
		// Gap must be a down-gap inside the fill-friendly band.
		if gapPct > -minGapPct || gapPct < -maxGapPct {
			continue
		}
		// Confirmation: trading above the auction price (the recovery has
		// started) but still below yesterday's close (the gap has not already
		// filled, so there is something left to capture).
		if price <= today.Open || price >= prevClose {
			continue
		}
		closes := marketdata.Closes(c)
		trendSMA := marketdata.SMA(closes, trendFilterLen)
		if price <= trendSMA {
			continue // a gap down inside a downtrend is not a dislocation, it's the trend
		}

		stopPrice := today.Open * (1 - stopBelowOpenPct/100)
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize, StopLossPrice: &stopPrice,
			Reason: fmt.Sprintf("%s opened %.1f%% below yesterday's close in the pre-open auction (%.2f vs %.2f) and has since recovered to %.2f, while holding above its %d-day average -- buying the rest of the gap back to %.2f",
				s.Ticker, -gapPct, today.Open, prevClose, price, trendFilterLen, prevClose),
			TriggeredRule: "preopen_gap_entry",
			Features: map[string]float64{
				"gap_pct":       gapPct,
				"auction_open":  today.Open,
				"prev_close":    prevClose,
				"price":         price,
				"gap_remaining": (prevClose - price) / prevClose * 100,
			}})
		heldCount++
	}

	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 24 -- Overnight Drift
// -----------------------------------------------------------------------------
// Holds the domestic equity index across the overnight gap and nothing else:
// in near the close, out near the next open, flat all day.
//
// This is the "after 3:30" strategy, and the post-close session it is named
// after is why the trade is placeable at all in principle -- NSE runs a
// 15:40-16:00 window where market orders execute at the day's calculated
// closing price, which exists precisely so someone can transact at the close
// after the close. (This engine can't reach that window; see the file header.)
//
// The research this implements is unusually strong for something this simple.
// The close-to-open ("overnight") return and the open-to-close ("intraday")
// return behave like two different assets:
//
//   - AQR's 2020 work found S&P 500 overnight returns averaging ~0.04%/day
//     from 1990-2020 while intraday returns were approximately zero -- the
//     entire equity risk premium in that sample arrived while the market was
//     shut. Victor Haghani has called it "the grandmother of all market
//     anomalies".
//   - India specifically: Nifty overnight returns have been consistently
//     positive and intraday returns consistently negative from 2011 onward,
//     with Sensex showing the same split back to 2000. The Indian break
//     lines up with October 2010, when NSE introduced the pre-open call
//     auction -- which is a genuinely satisfying causal story rather than a
//     coincidence, because a call auction is a mechanism for moving price
//     discovery OUT of the continuous session and into the gap. Note this
//     makes strategies 23 and 24 two views of one phenomenon: 23 trades the
//     auction's occasional over-corrections, 24 collects its average drift.
//   - The proposed economics: overnight is when macro announcements, results
//     and global moves land, so holding across it is compensated risk-bearing
//     rather than a free lunch.
//
// THREE HONEST CAVEATS, all of which cut the same way:
//
//  1. Entry is ~15:20 and exit ~09:20, not 15:30/09:15 (file header). The
//     published figures are close-to-open; this captures a strict subset of
//     that window and gives back some of it in the first minutes of trade.
//  2. NSE's official closing price is a 15:00-15:30 VWAP, not the last trade,
//     so even a true 15:30 fill would differ from the number the research
//     measures.
//  3. The effect is a few basis points a day. Round-trip costs on a daily
//     round trip are a large fraction of that, and this app has no real cost
//     model (internal/backtest assumes a flat 10bps and says so). Deployed on
//     a small account with per-trade brokerage, the costs plausibly exceed
//     the entire edge. That is not a reason not to build it; it IS a reason
//     the seed config uses a broad index ETF rather than single stocks, and
//     why it carries a trend filter instead of trading every night.
//
// The trend filter is not in the source research. It's here because the
// papers document an unconditional average, and an unconditional average is
// a bad thing to hold leveraged-to-100% exposure against during a bear
// market, where overnight gaps are exactly where crashes arrive. Turn it off
// with requireUptrend:false to run the effect as published.
func OvernightDrift(ctx StrategyContext) StrategyResult {
	symbol := ctx.Config.String("symbol", marketdata.AssetDomesticEquity)
	entryFrom := ctx.Config.Int("entryFromMinutes", 355) // 15:10
	entryTo := ctx.Config.Int("entryToMinutes", 375)     // 15:30, the close
	requireUptrend := ctx.Config.Bool("requireUptrend", true)
	trendFilterLen := ctx.Config.Int("trendFilterLength", 200)
	weight := ctx.Config.Float("equityWeight", 1.0)

	c := ctx.Candles[symbol]
	_, isHeld := ctx.CurrentPositions[symbol]
	inEntryWindow := inSessionWindow(ctx.Now, entryFrom, entryTo)

	// The exit rule is "held and NOT in the entry window", which is stateless
	// by design and worth explaining, because the obvious alternative is
	// worse. A position can only have been opened inside an entry window, and
	// the next evaluation outside one is the following morning -- so this
	// expresses "sell the next morning" without the strategy needing to
	// remember when it bought (which it cannot: TargetPosition/StrategyContext
	// carry no per-strategy state, and models.Position.UpdatedAt moves on any
	// write, not just the opening one). It is also self-healing: if anything
	// at all goes wrong -- a missed evaluation, a restart, an automation
	// paused overnight and resumed -- the very next evaluation outside the
	// entry window closes the position rather than leaving it stranded in a
	// trade whose thesis expired hours ago.
	if isHeld {
		if inEntryWindow {
			return StrategyResult{RebalanceIntervalMinutes: 0} // still the same afternoon, keep holding
		}
		// Unlike PreOpenGapFade's flatten, this exit DOES require a current
		// bar, and for a specific reason: the entire trade is the overnight
		// gap, and engine.referencePrice fills at the newest stored bar's
		// close. Selling against yesterday's close would book the exit at the
		// same price as the entry and report the overnight move as exactly
		// zero P&L -- a silently wrong number rather than a missing one. If
		// the collector hasn't refreshed yet, waiting for the next evaluation
		// costs a few minutes of drift; not waiting costs the trade's whole
		// measurement.
		if !isCurrentSessionBar(c, ctx.Now) {
			return StrategyResult{RebalanceIntervalMinutes: 0}
		}
		prevClose := 0.0
		if len(c) >= 2 {
			prevClose = c[len(c)-2].Close
		}
		gapPct := gapPercent(c[len(c)-1].Open, prevClose)
		return StrategyResult{
			Targets: []TargetPosition{{
				Symbol: symbol, TargetWeight: 0,
				Reason: fmt.Sprintf("Closing the overnight hold. %s opened at %.2f against yesterday's close of %.2f, a gap of %+.2f%% -- this strategy holds only across the gap and stays flat through the session",
					symbol, c[len(c)-1].Open, prevClose, gapPct),
				TriggeredRule: "overnight_drift_exit",
				Features:      map[string]float64{"gap_pct": gapPct, "open": c[len(c)-1].Open, "prev_close": prevClose},
			}},
			RebalanceIntervalMinutes: 0,
		}
	}

	if !inEntryWindow {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	if len(c) < trendFilterLen+1 || !isCurrentSessionBar(c, ctx.Now) {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}

	closes := marketdata.Closes(c)
	price := closes[len(closes)-1]
	trendSMA := marketdata.SMA(closes, trendFilterLen)
	if requireUptrend && price <= trendSMA {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}

	reason := fmt.Sprintf("Buying %s into the close to hold across the overnight gap. Since 2011 the Indian index's returns have accrued overnight while intraday returns have averaged negative -- a split that dates to the 2010 introduction of the pre-open auction, which moved price discovery into the gap", symbol)
	if requireUptrend {
		reason += fmt.Sprintf(". Trading at %.2f, above its %d-day average of %.2f", price, trendFilterLen, trendSMA)
	}
	return StrategyResult{
		Targets: []TargetPosition{{
			Symbol: symbol, TargetWeight: weight, Reason: reason,
			TriggeredRule: "overnight_drift_entry",
			Features:      map[string]float64{"price": price, "trend_sma": trendSMA, "minutes_into_session": float64(minutesIntoSession(ctx.Now))},
		}},
		RebalanceIntervalMinutes: 0,
	}
}

// -----------------------------------------------------------------------------
// STRATEGY 25 -- Global Cue Follow-Through (the "SGX / GIFT Nifty" strategy)
// -----------------------------------------------------------------------------
// Buys the domestic index for the session when a strong overnight global move
// was only PARTLY transmitted into India's opening auction, on the thesis
// that the remaining transmission happens during the session.
//
// FIRST, WHAT THIS IS NOT. It does not read SGX Nifty or GIFT Nifty, because
// neither is obtainable here. SGX Nifty ceased to exist as a live benchmark
// in July 2023 when trading migrated to GIFT Nifty on NSE International
// Exchange; GIFT Nifty is not carried by the free Yahoo endpoint this app's
// collector uses, and the one broker adapter is NSE-only. See
// marketdata/reference.go for the full account, including what was tested.
//
// What it reads instead is the overnight US cash session -- the dominant
// input to what GIFT Nifty itself is pricing overnight. The substitution is
// honest but it is a substitution, and it loses the 21:00-03:45 UTC stretch
// between the US close and the Indian open that GIFT Nifty does cover.
//
// WHY THIS IS NOT JUST STRATEGY 23 AGAIN. A fair objection to any "GIFT Nifty
// strategy" running inside a system that cannot act before 09:15 is that the
// pre-open auction has ALREADY absorbed the overnight cue by then -- that is
// what price discovery does -- so the cue adds nothing the opening price
// doesn't already contain. That objection is correct, and it is why this
// strategy does not trade the cue and does not trade the gap. It trades the
// RESIDUAL between them: the published correlation work is explicit that
// while direction transmits reliably (a >0.5% GIFT Nifty gap confirms at the
// Indian open far more often than a <0.2% one, and most reliably when the
// overnight US move exceeded 0.5%), the MAGNITUDE routinely does not. This
// strategy is a bet on that magnitude gap closing intraday. Strategy 23 never
// looks outside India; this one is only ever interested in the difference.
//
// THE DATE ALIGNMENT, which is the part most likely to be silently wrong.
// India's session for date D+1 opens at 03:45 UTC. The US cash session for
// date D ran 13:30-21:00 UTC on D -- after India closed on D (10:00 UTC) and
// before India opened on D+1. It sits entirely inside the overnight window
// with no overlap at either end, so "the most recent US bar strictly before
// today's IST date" is an exact answer with no partial bars to filter. The
// cue is measured OPEN-TO-CLOSE on that US session rather than close-to-close
// on purpose: close-to-close would reach back to the prior US close, and
// India's own previous session happened in the middle of that span, so part
// of the move would be information India had already traded through. See
// session.go's latestBarBefore for why the lookup walks backwards instead of
// using an index offset (the two exchanges' holiday calendars do not agree).
//
// LONG-ONLY, and here that omission bites harder than elsewhere: the natural
// expression of a NEGATIVE overnight cue is to short, and this strategy can
// only decline to be long. A user running it is getting the upside half of a
// two-sided signal.
func GlobalCueGap(ctx StrategyContext) StrategyResult {
	refKey := ctx.Config.String("referenceSeries", marketdata.RefUSLargeCap)
	symbol := ctx.Config.String("symbol", marketdata.AssetDomesticEquity)
	minCuePct := ctx.Config.Float("minCuePct", 0.5)
	transmissionFloor := ctx.Config.Float("transmissionFloor", 0.5)
	entryFrom := ctx.Config.Int("entryFromMinutes", 10)        // 09:25
	entryTo := ctx.Config.Int("entryToMinutes", 60)            // 10:15
	flattenAfter := ctx.Config.Int("flattenAfterMinutes", 355) // 15:10
	weight := ctx.Config.Float("equityWeight", 1.0)

	c := ctx.Candles[symbol]
	_, isHeld := ctx.CurrentPositions[symbol]
	pastFlatten := minutesIntoSession(ctx.Now) >= flattenAfter

	// Exits are evaluated before anything that touches the reference series,
	// so a missing or stale US feed can never trap an open position. An
	// intraday strategy that can enter but not exit is strictly worse than
	// one that can do neither.
	if isHeld && pastFlatten {
		return StrategyResult{
			Targets: []TargetPosition{{
				Symbol: symbol, TargetWeight: 0,
				Reason:        "Closing before the end of the session -- this strategy trades the intraday follow-through of an overnight move and does not hold overnight",
				TriggeredRule: "global_cue_flatten",
			}},
			RebalanceIntervalMinutes: 0,
		}
	}

	if len(c) < 2 || !isCurrentSessionBar(c, ctx.Now) {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	today := c[len(c)-1]
	prevClose := c[len(c)-2].Close
	price := today.Close
	gapPct := gapPercent(today.Open, prevClose)

	// The overnight cue. An absent reference series (feed not collected yet,
	// or a key that doesn't resolve) means abstain -- never fall back to
	// treating "no data" as "no move", which would read a quiet night and a
	// broken feed as the same thing.
	ref := ctx.Candles[refKey]
	cueBar, ok := latestBarBefore(ref, ctx.Now)
	if !ok || cueBar.Open <= 0 {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	cuePct := (cueBar.Close - cueBar.Open) / cueBar.Open * 100

	// impliedOpen is where the Indian index would have opened had it
	// transmitted the overnight move one-for-one. It is the target, and the
	// distance to it is the trade.
	impliedOpen := prevClose * (1 + cuePct/100)

	if isHeld {
		if price >= impliedOpen {
			return StrategyResult{
				Targets: []TargetPosition{{
					Symbol: symbol, TargetWeight: 0,
					Reason: fmt.Sprintf("%s has reached %.2f, the level implied by the overnight %+.2f%% move in %s -- the follow-through this trade was waiting for has happened",
						symbol, price, cuePct, refKey),
					TriggeredRule: "global_cue_target",
					Features:      map[string]float64{"price": price, "implied_open": impliedOpen, "cue_pct": cuePct},
				}},
				RebalanceIntervalMinutes: 0,
			}
		}
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}

	if !inSessionWindow(ctx.Now, entryFrom, entryTo) {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	// Only a decisively positive cue. Below minCuePct the published
	// confirmation rate falls off sharply, and a weak cue's "under-
	// transmission" is indistinguishable from noise in the opening print.
	if cuePct < minCuePct {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	// India must have transmitted only part of it...
	if gapPct >= cuePct*transmissionFloor {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	// ...but must not have gapped DOWN against a positive global cue. That
	// case is not under-reaction, it is domestic news overriding the global
	// one -- which the correlation research names directly as when the signal
	// is least reliable (institutional rebalancing, RBI action, corporate or
	// political developments), and is precisely the setup where "the gap will
	// close" is the wrong conclusion.
	if gapPct < 0 {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}
	// Still below the implied level, so there is something left to capture.
	if price >= impliedOpen {
		return StrategyResult{RebalanceIntervalMinutes: 0}
	}

	transmitted := 0.0
	if cuePct != 0 {
		transmitted = math.Max(0, gapPct/cuePct*100)
	}
	return StrategyResult{
		Targets: []TargetPosition{{
			Symbol: symbol, TargetWeight: weight,
			Reason: fmt.Sprintf("%s closed %+.2f%% overnight while India opened only %+.2f%% higher -- the pre-open auction transmitted about %.0f%% of the global move, and this buys %s at %.2f against the %.2f the cue implies",
				refKey, cuePct, gapPct, transmitted, symbol, price, impliedOpen),
			TriggeredRule: "global_cue_entry",
			Features: map[string]float64{
				"cue_pct":         cuePct,
				"gap_pct":         gapPct,
				"transmitted_pct": transmitted,
				"implied_open":    impliedOpen,
				"price":           price,
			},
		}},
		RebalanceIntervalMinutes: 0,
	}
}
