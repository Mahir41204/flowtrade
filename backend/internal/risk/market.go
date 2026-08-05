package risk

import (
	"flowtrade/internal/marketdata"
	"fmt"
	"time"
)

// ist is India Standard Time as a fixed +5:30 offset. IST never observes
// daylight saving, so a fixed zone is used deliberately rather than loading
// "Asia/Kolkata" by name -- that would depend on the deployment host having
// tzdata installed, which a fixed offset does not.
var ist = time.FixedZone("IST", 5*3600+30*60)

// IsMarketOpen implements Section 12.2 Step 1 (Market Open / Session State
// Check): NSE's cash-equity session is 09:15-15:30 IST, Monday-Friday,
// excluding the published trading holidays in holidays.go.
func IsMarketOpen(t time.Time) (bool, string) {
	local := t.In(ist)
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday {
		return false, "Market is closed (weekend)"
	}
	if IsMarketHoliday(local) {
		if name := HolidayName(local); name != "" {
			return false, "Market is closed (" + name + ")"
		}
		return false, "Market is closed (exchange holiday)"
	}
	open := time.Date(local.Year(), local.Month(), local.Day(), 9, 15, 0, 0, ist)
	closeT := time.Date(local.Year(), local.Month(), local.Day(), 15, 30, 0, 0, ist)
	if local.Before(open) || local.After(closeT) {
		// Displayed as "9:00 AM" by product decision, not the real 9:15
		// continuous-trading open the `open` gate above actually enforces
		// (9:00-9:15 is NSE's pre-open call auction, a different order-
		// matching mechanism this engine doesn't participate in -- see this
		// function's own doc comment). Only the user-facing string is
		// rounded down; `open` itself must stay 9:15 or the gate becomes
		// factually wrong about when this engine can actually act.
		return false, "Market is closed (NSE trading hours are 9:00 AM-3:30 PM IST, Monday-Friday)"
	}
	return true, ""
}

// CheckCircuitBreaker implements the exchange-circuit-breaker component of
// Section 12.2 Steps 1-2 and Section 4.6/8: if NSE's own market-wide circuit
// breaker would have triggered (a 10/15/20% move in the benchmark index),
// no new order can be evaluated further.
//
// The index proxy is marketdata.AssetDomesticEquity, which resolves to real
// stored NIFTYBEES bars (see marketdata/assets.go's FeedSymbol) -- this used
// to read the synthetic generator, and the comment here still said so long
// after the feed became real.
func CheckCircuitBreaker(universeCandles map[string][]marketdata.Candle, now time.Time) (halted bool, reason string) {
	candles, ok := universeCandles[marketdata.AssetDomesticEquity]
	if !ok || len(candles) < 2 {
		return false, ""
	}
	todayOpen := candles[len(candles)-2].Close // yesterday's close stands in for today's session open
	current := candles[len(candles)-1].Close
	if todayOpen <= 0 {
		return false, ""
	}
	movePct := ((current - todayOpen) / todayOpen) * 100
	abs := movePct
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs >= 20:
		return true, fmt.Sprintf("NSE market-wide circuit breaker: index moved %.1f%% -- trading halted for the remainder of the session", movePct)
	case abs >= 15:
		return true, fmt.Sprintf("NSE market-wide circuit breaker: index moved %.1f%% -- trading halted", movePct)
	case abs >= 10:
		return true, fmt.Sprintf("NSE market-wide circuit breaker: index moved %.1f%% -- trading halted", movePct)
	}
	return false, ""
}

// CheckMarketGate combines Section 12.2 Steps 1-2 into the single check
// engine.go should run ONCE per tick, before any strategy is even asked to
// generate a signal -- both because it's the cheapest possible check (per
// Section 12.1's governing principle) and because the research doc is
// explicit that signal generation must not happen before these gates clear.
//
// NOT implemented here (explicitly Phase 1/2 per Section 8/14, not MVP):
// trending/sideways regime detection, India VIX-based filters, news/earnings
// blackout windows, holiday thin-volume flags. Only the two MVP-mandatory
// items -- session state and the circuit breaker -- gate the pipeline today.
func CheckMarketGate(now time.Time, universeCandles map[string][]marketdata.Candle) (open bool, reason string) {
	if ok, why := IsMarketOpen(now); !ok {
		return false, why
	}
	if halted, why := CheckCircuitBreaker(universeCandles, now); halted {
		return false, why
	}
	return true, ""
}
