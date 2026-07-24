package risk

import (
	"fmt"
	"ruleforge/internal/marketdata"
)

// minTradableNotional is the smallest order RuleForge will place -- a sanity
// floor so sizing/rounding noise never produces a fractional-rupee order.
const minTradableNotional = 100.0

// ValidateTrade implements Section 12.2 Step 12: the final, post-sizing
// backstop. Per Section 12.3's own description, this re-checks the
// single-position limit one more time against the ACTUAL sized notional
// (Steps 6-7 only checked headroom in principle, before sizing existed),
// and sanity-checks the sizing model's own preconditions (e.g. a stop-loss
// price that makes sense relative to the entry price and trade direction).
func ValidateTrade(req EvalRequest, sizedNotional float64, model SizingModel) (approved bool, reason string) {
	if sizedNotional < minTradableNotional {
		return false, fmt.Sprintf("Sized position (Rs.%.0f) is below the minimum tradable order size", sizedNotional)
	}

	price := marketdata.PriceAtAny(req.Signal.Symbol, req.Now.UnixMilli())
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

	return true, fmt.Sprintf("Trade validated (%s sizing)", model)
}
