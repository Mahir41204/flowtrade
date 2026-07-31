package engine

import (
	"flowtrade/internal/marketdata"
	"time"
)

// -----------------------------------------------------------------------------
// SESSION CLOCK -- time-of-day and bar-freshness helpers.
// -----------------------------------------------------------------------------
// Every strategy in strategies.go and strategies2.go is time-of-day agnostic:
// it reads a daily series, forms an opinion, and doesn't care whether it's
// being evaluated at 09:20 or 15:10. The three session strategies
// (session_strategies.go) are the first that DO care -- one only acts on the
// price the pre-open auction discovered, one only holds across the overnight
// gap, one only trades the morning transmission of an overnight global move.
//
// Two things they all need, and neither existed:
//
//  1. Where in the session are we? The engine ticks every 8 seconds between
//     09:15 and 15:30 IST (risk.CheckMarketGate gates it), so ctx.Now is a
//     real wall-clock instant with a meaningful time-of-day -- it just had no
//     strategy-facing vocabulary for expressing "the first half hour" or
//     "just before the close".
//
//  2. Is the bar I'm reading actually TODAY'S? This is the load-bearing one.
//     The collector refreshes daily bars on a budget-derived interval, so at
//     09:16 the newest stored daily bar may still be yesterday's. A strategy
//     that reads `candles[len-1].Open` expecting this morning's auction price
//     and silently gets yesterday's is not slightly wrong, it is reading a
//     different day's market -- and, worse, engine.referencePrice would fill
//     it at yesterday's CLOSE, booking an overnight trade at a price that
//     makes its own P&L exactly zero. That failure has no symptom: no error,
//     no rejection, just a strategy that quietly never works. isCurrentSessionBar
//     is the guard, and every session strategy calls it before acting.
//
// Nothing here is exported beyond the package -- it's engine-internal
// vocabulary, not part of the Strategy contract.
// -----------------------------------------------------------------------------

// istZone mirrors risk.ist and marketfeed.IST: a fixed +5:30 offset rather
// than a tzdata lookup of "Asia/Kolkata", because IST never observes daylight
// saving and a fixed zone doesn't depend on the container image shipping
// tzdata. Duplicated across the three packages for the same reason those two
// are duplicated -- each owns its own session arithmetic and neither should
// import the other for a constant.
var istZone = time.FixedZone("IST", 5*3600+30*60)

// Session bounds in minutes from midnight IST. NSE cash equity trades
// 09:15-15:30; the pre-open call auction runs 09:00-09:15 ahead of it, and
// the post-close session 15:40-16:00 after it. Neither of those two is
// reachable from here -- risk.CheckMarketGate refuses to let the engine tick
// outside 09:15-15:30 -- which is a real constraint on what the session
// strategies can implement, documented at each of their call sites rather
// than papered over.
const (
	sessionOpenMinuteIST  = 9*60 + 15  // 09:15
	sessionCloseMinuteIST = 15*60 + 30 // 15:30
	// SessionLengthMinutes is the continuous session's length, 375 minutes.
	// Every window offset in a session strategy's config is expressed as
	// minutes from the open, so this is the ceiling on all of them.
	SessionLengthMinutes = sessionCloseMinuteIST - sessionOpenMinuteIST
)

// minutesIntoSession reports how many minutes past the 09:15 IST open `now`
// is. Negative before the open, greater than SessionLengthMinutes after the
// close -- callers get to decide what to do with either, rather than having
// it clamped for them.
func minutesIntoSession(now time.Time) int {
	ist := now.In(istZone)
	return ist.Hour()*60 + ist.Minute() - sessionOpenMinuteIST
}

// inSessionWindow reports whether `now` falls in [fromMinutes, toMinutes)
// measured from the open. Half-open at the top so adjacent windows can't both
// claim the same minute.
func inSessionWindow(now time.Time, fromMinutes, toMinutes int) bool {
	m := minutesIntoSession(now)
	return m >= fromMinutes && m < toMinutes
}

// istDate reduces an instant to its IST calendar date, which is the unit
// every cross-day comparison here is actually about. Returning a time.Time
// pinned to midnight IST (rather than a y/m/d triple) keeps it directly
// comparable with Before/After/Equal.
func istDate(t time.Time) time.Time {
	ist := t.In(istZone)
	return time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, istZone)
}

// candleISTDate is istDate for a stored bar's millisecond timestamp.
func candleISTDate(c marketdata.Candle) time.Time {
	return istDate(time.UnixMilli(c.Ts))
}

// isCurrentSessionBar reports whether the newest candle in the series belongs
// to the same IST calendar day as `now`.
//
// See this file's header for why every session strategy gates on it. The
// short version: a false here means "the collector hasn't caught up yet", and
// the only safe response is to abstain for this evaluation and look again on
// the next one -- NOT to act on a stale bar as if it were today's.
func isCurrentSessionBar(candles []marketdata.Candle, now time.Time) bool {
	if len(candles) == 0 {
		return false
	}
	return candleISTDate(candles[len(candles)-1]).Equal(istDate(now))
}

// latestBarBefore returns the newest candle whose IST calendar date is
// strictly earlier than `date`, and whether one exists.
//
// This is how GlobalCueGap selects the overnight US session, and the
// strictness matters in both directions. Strictly-before excludes any bar
// from today, which is what keeps a half-formed in-progress bar from being
// read as a completed session (not a live concern for the US cash indices --
// they don't open until 19:00 IST, after India has closed -- but the check
// costs nothing and is what would keep the same code correct if the series
// were ever swapped for a future that trades around the clock). And walking
// backwards to find the newest such bar, rather than assuming it's at a fixed
// index offset, is what makes it correct across a US market holiday, an
// Indian one, or a vendor gap on either calendar -- the two exchanges do not
// share a holiday schedule, so index arithmetic would silently pick the wrong
// session several times a year.
func latestBarBefore(candles []marketdata.Candle, date time.Time) (marketdata.Candle, bool) {
	target := istDate(date)
	for i := len(candles) - 1; i >= 0; i-- {
		if candleISTDate(candles[i]).Before(target) {
			return candles[i], true
		}
	}
	return marketdata.Candle{}, false
}
