package risk

import (
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"

	"github.com/google/uuid"
)

// ---------------------------------------------------------------------------
// MANUAL ORDER VALIDATION
// ---------------------------------------------------------------------------
// CLAUDE.md states the rule without qualification: "Every candidate order
// passes through the Risk Engine before it can reach a broker. No code path
// calls a broker adapter directly from strategy or portal code."
//
// Manual orders did exactly that. api/handlers/manual_trade.go called
// broker.PlaceOrder directly for real-money orders and wrote a paper fill
// directly for simulated ones, and Validate() was reachable from nowhere but
// the two engine runtimes. So the kill switch, the daily/weekly/monthly loss
// circuit breakers, the single-position cap, the sector cap, the max-open-
// positions limit and the 0x-leverage floor applied to automated orders and
// to no manual order at all -- while the Risk Controls screen told the user
// "Hard limits enforced by the engine on every order" and described the kill
// switch as halting everything.
//
// ValidateManual closes that hole. It is deliberately NOT Validate():
//
//   - Validate SIZES the position (Step 11). A manual order already has a
//     quantity, chosen by the user; re-sizing it would silently place a
//     different order than the one they submitted, which is worse than
//     rejecting.
//   - So this runs the GATES -- everything that can say no -- against the
//     quantity as submitted, and either approves it unchanged or rejects it
//     with the reason.
//
// The asymmetry Validate documents is preserved: reducing or closing a
// position passes everything except the kill switch, because these controls
// exist to stop risk growing, not to trap someone in a position they are
// trying to get out of.
// ---------------------------------------------------------------------------

// ManualRequest is one user-submitted order awaiting approval.
type ManualRequest struct {
	UserID       uuid.UUID
	Mode         string
	RiskSettings models.RiskSetting
	Portfolio    models.Portfolio
	// CurrentPositions is the book the order acts on, keyed by symbol.
	CurrentPositions map[string]models.Position
	UniverseCandles  map[string][]marketdata.Candle
	Symbol           string
	Side             string
	Qty              float64
	// Price is the reference price the order will execute at (the marketable
	// price for a market order, the limit for a limit order).
	Price float64
	// LotSizeOverride is a test-only hook -- see EvalRequest.LotSizeOverride.
	// Production leaves it 0; lotSizeForManual resolves the real lot from
	// marketdata.LotSizeFor(Symbol).
	LotSizeOverride float64
}

// ValidateManual runs the account-level and position-level gates against a
// user-submitted order. Returns a Decision whose FinalQty is the submitted
// quantity when approved -- never a resized one.
func ValidateManual(req ManualRequest, universe []marketdata.Symbol) Decision {
	var stages []StageResult

	if req.Qty <= 0 {
		return manualAudit(req, Decision{Approved: false,
			Reason: "Quantity must be at least one share",
			Stages: []StageResult{{Stage: "quantity_check", Status: "reject", Reason: "Quantity must be positive"}}})
	}
	// Whole shares (equity) or whole lots (futures) -- same rule the automated
	// path enforces (see quantity.go). lot is 1 for cash equity.
	lot := lotSizeForManual(req)
	if req.Qty != RoundToLot(req.Qty, lot) {
		msg := fmt.Sprintf("Quantity must be a whole number of shares -- NSE cash equity cannot trade %.4f units", req.Qty)
		if lot > 1 {
			msg = fmt.Sprintf("Quantity must be a whole multiple of the %.0f-unit lot size for %s (you asked for %.4f)", lot, req.Symbol, req.Qty)
		}
		return manualAudit(req, Decision{Approved: false,
			Reason: msg,
			Stages: []StageResult{{Stage: "quantity_check", Status: "reject", Reason: "Quantity not a whole lot", RuleTriggered: "fractional_quantity"}}})
	}

	// The kill switch is the one control that applies to BOTH directions --
	// it means "stop everything", including getting out.
	if blocked, reason := CheckKillSwitch(req.RiskSettings); blocked {
		stages = append(stages, StageResult{Stage: "kill_switch", Status: "reject", Reason: reason, RuleTriggered: "kill_switch"})
		return manualAudit(req, Decision{Approved: false, Reason: reason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "kill_switch", Status: "pass", Reason: "Kill switch is not active"})

	held := 0.0
	if pos, ok := req.CurrentPositions[req.Symbol]; ok {
		held = pos.Qty
	}

	// Sells reduce risk. Only the kill switch above applies; the rest of the
	// gauntlet is increase-only by design (see pipeline.go's doc comment).
	if req.Side == "sell" {
		if held < req.Qty {
			stages = append(stages, StageResult{Stage: "position_check", Status: "reject",
				Reason:        fmt.Sprintf("You hold %.0f share(s) of %s, so %0.f cannot be sold -- FlowTrade does not permit short positions", held, req.Symbol, req.Qty),
				RuleTriggered: "insufficient_position"})
			return manualAudit(req, Decision{Approved: false, Reason: stages[len(stages)-1].Reason, Stages: stages})
		}
		stages = append(stages, StageResult{Stage: "position_check", Status: "pass",
			Reason: fmt.Sprintf("Reducing exposure to %s by %.0f share(s)", req.Symbol, req.Qty)})
		return manualAudit(req, Decision{
			Approved: true, FinalSide: "sell", FinalQty: req.Qty,
			Reason:       "Approved (reducing exposure)",
			SizingReason: "Manual order: quantity as submitted. Reductions are not subject to exposure/correlation/volatility/budget gates",
			Stages:       stages,
		})
	}
	if req.Price <= 0 {
		return manualAudit(req, Decision{Approved: false,
			Reason: "No market price available for " + req.Symbol,
			Stages: []StageResult{{Stage: "price_check", Status: "reject", Reason: "No price available"}}})
	}

	// ---- Buys: the full account-level gauntlet. ----
	notional := req.Qty * req.Price

	// Account-level circuit breaker (Section 4.6). Same check the engine runs;
	// a manual order after the daily loss limit has tripped is exactly the
	// revenge trade the breaker exists to prevent.
	portfolioValue := req.Portfolio.TotalValue()
	if halted, reason := CheckAccountCircuitBreaker(req.UserID, req.Mode, portfolioValue, req.RiskSettings); halted {
		stages = append(stages, StageResult{Stage: "account_circuit_breaker", Status: "reject", Reason: reason, RuleTriggered: "loss_limit_circuit_breaker"})
		return manualAudit(req, Decision{Approved: false, Reason: reason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "account_circuit_breaker", Status: "pass", Reason: "Daily/weekly/monthly drawdown within limits"})

	// Cash / leverage. Reuses the same EvalRequest shape the automated
	// pipeline's exposure stage takes, so the two cannot drift apart.
	evalReq := EvalRequest{
		Automation:       models.Automation{UserID: req.UserID, Mode: req.Mode, Capital: portfolioValue},
		RiskSettings:     req.RiskSettings,
		Portfolio:        req.Portfolio,
		CurrentPositions: req.CurrentPositions,
		UniverseCandles:  req.UniverseCandles,
		Signal:           Signal{Symbol: req.Symbol},
	}

	approved, headroom, reason := CheckExposure(evalReq, universe)
	if !approved {
		stages = append(stages, StageResult{Stage: "exposure", Status: "reject", Reason: reason, RuleTriggered: "exposure_limit"})
		return manualAudit(req, Decision{Approved: false, Reason: reason, Stages: stages})
	}
	if notional > headroom.MaxAdditionalNotional {
		maxShares := AffordableLotQty(headroom.MaxAdditionalNotional, req.Price, lot)
		detail := fmt.Sprintf(
			"This order (Rs.%.0f) exceeds the Rs.%.0f of headroom left under your position, sector, allocation and cash-reserve limits.",
			notional, headroom.MaxAdditionalNotional)
		if maxShares > 0 {
			detail += fmt.Sprintf(" The largest order that fits right now is %.0f share(s).", maxShares)
		} else {
			detail += " There is no room for any additional exposure to this symbol right now."
		}
		stages = append(stages, StageResult{Stage: "exposure", Status: "reject", Reason: detail, RuleTriggered: "exposure_limit"})
		return manualAudit(req, Decision{Approved: false, Reason: detail, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "exposure", Status: "pass", Reason: reason})

	// Volatility ceiling. A manual buy in a name too volatile for the
	// automated path should meet the same bar.
	if volOK, vol, volReason := CheckVolatility(evalReq); !volOK {
		stages = append(stages, StageResult{Stage: "volatility", Status: "reject", Reason: volReason, RuleTriggered: "volatility_ceiling"})
		return manualAudit(req, Decision{Approved: false, Reason: volReason, Stages: stages})
	} else if volReason != "" {
		stages = append(stages, StageResult{Stage: "volatility", Status: "pass",
			Reason: fmt.Sprintf("%s (%.0f%% annualized)", volReason, vol)})
	}

	// Minimum order size, the same floor the automated path applies.
	if notional < MinTradableNotional {
		detail := fmt.Sprintf("Order value of Rs.%.2f is below the Rs.%.0f minimum", notional, MinTradableNotional)
		stages = append(stages, StageResult{Stage: "trade_validation", Status: "reject", Reason: detail, RuleTriggered: "below_minimum_order"})
		return manualAudit(req, Decision{Approved: false, Reason: detail, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "trade_validation", Status: "pass",
		Reason: fmt.Sprintf("Order validated: %.0f share(s) at Rs.%.2f (Rs.%.0f)", req.Qty, req.Price, notional)})

	return manualAudit(req, Decision{
		Approved: true, FinalSide: "buy", FinalQty: req.Qty,
		Reason:       "Approved",
		SizingReason: "Manual order: quantity as submitted, checked against your risk limits",
		Stages:       stages,
	})
}

// manualAudit mirrors auditAndReturn for the manual path. It writes the same
// RiskEvent audit row -- a manual rejection is exactly as worth explaining as
// an automated one -- but with a nil AutomationID, since no automation is
// involved. Unlike the automated path there is no per-day notification
// dedupe: a manual rejection is a response to something the user just did, so
// they should always hear about it.
func manualAudit(req ManualRequest, d Decision) Decision {
	writeRiskEvent(riskEventInput{
		UserID:       req.UserID,
		AutomationID: nil,
		Kind:         "ManualRiskDecision",
		Symbol:       req.Symbol,
		Decision:     d,
	})
	return d
}
