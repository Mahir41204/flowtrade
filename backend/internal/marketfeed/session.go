// Package marketfeed keeps this app's own store of market bars current
// (models.MarketBar), so charts and quote metadata read from Postgres
// instead of hitting a vendor on every page load.
//
// It exists because no single upstream gives us what a live-trading UI
// needs for NSE:
//   - Motilal Oswal has no historical/intraday candle endpoint at all. Its
//     only OHLCV route (geteoddatabyexchangename) ignores the scrip code and
//     returns the WHOLE exchange for a single date -- useful as a daily
//     snapshot, useless as history.
//   - Twelve Data's free tier excludes Indian exchanges outright.
//
// So bars are accumulated here over time and served from our own table.
package marketfeed

import "time"

// IST is fixed rather than loaded from the system tzdata database, which
// isn't present in minimal container images (same reasoning as the
// motilaloswal adapter's own ist var).
var IST = time.FixedZone("IST", 5*3600+30*60)

// NSE's continuous equity session in IST. Note this starts at 09:15, not
// 09:00: 09:00-09:15 is the pre-open call-auction window (order collection
// and price discovery), during which there is no continuous trading and
// therefore no meaningful stream of traded prices to sample.
//
// Close moved from 15:30 to 15:35 on 2026-08-03 (see risk.IsMarketOpen's
// doc comment for the full Closing Auction Session explanation) -- the
// collector needs to keep polling through that window too, or it would
// stop sampling 5 minutes before a large share of the tracked universe's
// official close price is actually set.
const (
	sessionOpenHour   = 9
	sessionOpenMin    = 15
	sessionCloseHour  = 15
	sessionCloseMin   = 35
	sessionSeconds    = ((15*60 + 35) - (9*60 + 15)) * 60 // 22,800s = 6h20m
	postCloseSnapshot = 10 * time.Minute                  // settle time before the EOD sweep
)

// SessionWindow reports the session bounds for t's own IST calendar day.
func SessionWindow(t time.Time) (open, close time.Time) {
	ist := t.In(IST)
	open = time.Date(ist.Year(), ist.Month(), ist.Day(), sessionOpenHour, sessionOpenMin, 0, 0, IST)
	close = time.Date(ist.Year(), ist.Month(), ist.Day(), sessionCloseHour, sessionCloseMin, 0, 0, IST)
	return open, close
}

// IsTradingDay reports whether t falls on a weekday in IST.
//
// Weekends only -- NSE's trading-holiday calendar is published annually and
// isn't encoded here, so a holiday looks like a trading day to this check.
// The consequence is benign: the collector polls, the upstream returns the
// previous close unchanged, and the upsert is a no-op rather than corrupting
// anything. Worth wiring a real holiday calendar in before this drives
// anything automated.
func IsTradingDay(t time.Time) bool {
	switch t.In(IST).Weekday() {
	case time.Saturday, time.Sunday:
		return false
	default:
		return true
	}
}

// IsMarketOpen reports whether NSE's continuous session is live at t.
func IsMarketOpen(t time.Time) bool {
	if !IsTradingDay(t) {
		return false
	}
	open, close := SessionWindow(t)
	ist := t.In(IST)
	return !ist.Before(open) && !ist.After(close)
}

// NextOpen returns the start of the next session at or after t, skipping
// weekends -- used to park the collector until the market reopens instead of
// spinning through the overnight hours.
func NextOpen(t time.Time) time.Time {
	ist := t.In(IST)
	open, _ := SessionWindow(ist)
	if ist.Before(open) && IsTradingDay(ist) {
		return open
	}
	for day := 1; day <= 7; day++ {
		candidate := ist.AddDate(0, 0, day)
		if IsTradingDay(candidate) {
			next, _ := SessionWindow(candidate)
			return next
		}
	}
	return open.AddDate(0, 0, 1) // unreachable: a 7-day span always has a weekday
}

// PollInterval implements the requested budget-driven cadence: split the
// session across the calls we're allowed to spend, accounting for the fact
// that ONE poll cycle costs one call per symbol.
//
//	interval = sessionSeconds / (dailyBudget / symbolCount)
//
// dailyBudget is configuration rather than a constant because Motilal
// Oswal does not publish its rate limits -- their docs say so outright and
// point you at tradingapi@motilaloswal.com. Rather than invent a number,
// the budget is set in config and this derives the cadence from it; when MO
// states a real limit, only that value changes.
//
// The result is clamped: floor keeps a large budget from turning into a
// hot loop, ceiling keeps a small one from making charts look frozen.
func PollInterval(dailyBudget, symbolCount int, floor, ceiling time.Duration) time.Duration {
	if symbolCount < 1 {
		symbolCount = 1
	}
	if dailyBudget < 1 {
		return ceiling
	}

	cycles := dailyBudget / symbolCount
	if cycles < 1 {
		// Budget can't even cover one pass over every symbol in a session.
		return ceiling
	}

	interval := time.Duration(sessionSeconds/cycles) * time.Second
	if interval < floor {
		return floor
	}
	if interval > ceiling {
		return ceiling
	}
	return interval
}
