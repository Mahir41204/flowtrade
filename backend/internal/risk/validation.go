package risk

import (
	"fmt"
)

// MinTradableNotional is the smallest order FlowTrade will place -- a sanity
// floor so sizing/rounding noise never produces a fractional-rupee order.
// Exported because the engine's funding gate (internal/engine/funding.go)
// needs the same threshold to decide whether an automation can fund ANY
// order before it starts generating entry signals; the two must agree, or
// the engine would keep proposing trades this backstop always rejects.
const MinTradableNotional = 100.0

// ValidateTrade implements Section 12.2 Step 12: the final, post-sizing
// backstop. Per Section 12.3's own description, this re-checks the
// single-position limit one more time against the ACTUAL sized notional
// (Steps 6-7 only checked headroom in principle, before sizing existed),
// and sanity-checks the sizing model's own preconditions (e.g. a stop-loss
// price that makes sense relative to the entry price and trade direction).
func ValidateTrade(req EvalRequest, sizedNotional float64, model SizingModel) (approved bool, reason string) {
	if sizedNotional < MinTradableNotional {
		return false, fmt.Sprintf("Sized position (Rs.%.0f) is below the minimum tradable order size", sizedNotional)
	}

	price := PriceFor(req)
	if req.Signal.StopLossPrice != nil && price > 0 {
		stop := *req.Signal.StopLossPrice
		if stop <= 0 {
			return false, "Stop-loss price is not a sane positive value"
		}
		distancePct := ((price - stop) / price) * 100
		if distancePct < 0 {
			distancePct = -distancePct
		}
		if distancePct > 25 {
			return false, fmt.Sprintf("Stop-loss distance of %.1f%% from entry is implausibly wide -- rejecting rather than sizing against a likely bad input", distancePct)
		}
	}

	rs := req.RiskSettings
	portfolioValue := req.Portfolio.Cash + req.Portfolio.EquityValue
	if portfolioValue > 0 {
		existingNotional := currentNotional(req)
		maxPositionNotional := portfolioValue * (rs.MaxPositionPct / 100)
		if existingNotional+sizedNotional > maxPositionNotional*1.01 { // 1% tolerance for rounding
			return false, fmt.Sprintf("Final sized position would exceed the %.1f%% single-position limit", rs.MaxPositionPct)
		}
	}

	// Per-automation backstop (added 2026-09-12), mirroring CheckExposure's
	// own per-automation headroom check -- see MaxPositionPctOfCapital's
	// doc comment on models.RiskSetting. Re-checked here against the FINAL
	// sized notional for the same reason the whole-account check above is:
	// CheckExposure only bounded headroom in principle before sizing ran.
	if rs.MaxPositionPctOfCapital > 0 && req.Automation.Capital > 0 {
		existingOwnNotional := automationNotional(req)
		maxOwnNotional := req.Automation.Capital * (rs.MaxPositionPctOfCapital / 100)
		if existingOwnNotional+sizedNotional > maxOwnNotional*1.01 {
			return false, fmt.Sprintf("Final sized position would exceed the %.1f%% per-automation single-position limit", rs.MaxPositionPctOfCapital)
		}
	}

	return true, fmt.Sprintf("Trade validated (%s sizing)", model)
}
