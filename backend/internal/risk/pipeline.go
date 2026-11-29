package risk

import (
	"encoding/json"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// reduceEpsilonFraction is how close a proposed target weight must be to the
// currently-held weight before Validate treats it as "no action needed"
// rather than either a buy or a sell -- avoids generating a stream of
// trivial rebalancing orders from float rounding noise.
const reduceEpsilonFraction = 0.01

// Validate implements Section 12.2 Steps 4-12 -- the per-signal pipeline
// that runs after engine.go has already cleared the tick-level market gate
// (Steps 1-2, CheckMarketGate, run ONCE per tick before any strategy
// generates a signal) and computed this automation's suspension state once
// (Step 5's trigger, CheckAndUpdateSuspension, also run once per automation
// per tick -- its result is carried on req.Suspended/req.SuspendReason).
//
// One deliberate, documented departure from a literal reading of the
// diagram: a signal that REDUCES or closes an existing position is routed
// through a minimal path (kill switch only) rather than the full
// exposure/correlation/volatility/budget/sizing gauntlet. A real risk
// engine's job is to stop risk from growing recklessly -- it should never
// block a strategy from getting OUT of a position, and Section 4.6's own
// language ("no NEW entries") and 4.8's suspension framing both point the
// same way: these controls exist to prevent adding risk, not to trap a
// user in a position they're trying to exit. Only the kill switch (Section
// 4.9, a true "stop everything" control) applies uniformly to both
// directions; every other stage in this file is increase-only.
func Validate(req EvalRequest, universe []marketdata.Symbol) Decision {
	price := PriceFor(req)
	if price <= 0 {
		return auditAndReturn(req, Decision{Approved: false, Reason: "No price available for " + req.Signal.Symbol,
			Stages: []StageResult{{Stage: "price_check", Status: "reject", Reason: "No price available"}}})
	}
	lots, err := HeldLotsChecked(req.Automation.ID)
	if err != nil {
		reason := "Unable to verify this automation's current positions; new orders are blocked until risk checks recover"
		return auditAndReturn(req, Decision{Approved: false, Reason: reason,
			Stages: []StageResult{{Stage: "risk_state", Status: "reject", Reason: reason, RuleTriggered: "risk_state_unavailable"}}})
	}
	req.heldLots = lots
	req.heldLotsLoaded = true

	// The buy-vs-sell direction decision compares this automation's own
	// target weight against what IT holds (automationNotional), not the
	// blended position -- see that function's doc comment. validateIncrease
	// below still gets the blended figure, because its own exposure/
	// correlation/volatility/budget checks are correctly account-wide.
	ownHeld := automationNotional(req)
	blendedHeld := currentNotional(req)
	proposedTotal := req.Signal.PreliminaryWeight * req.Automation.Capital
	delta := proposedTotal - ownHeld
	epsilon := req.Automation.Capital * reduceEpsilonFraction

	if delta < -epsilon {
		return validateReduce(req, price, ownHeld, proposedTotal)
	}
	if delta <= epsilon {
		// Already at target -- a legitimate no-op, not a rejection.
		stages := []StageResult{{Stage: "no_action", Status: "pass", Reason: "Already at target weight"}}
		return auditAndReturn(req, Decision{Approved: true, FinalSide: "", FinalQty: 0, Reason: "No change needed", Stages: stages})
	}
	return validateIncrease(req, universe, price, blendedHeld, epsilon)
}

// validateReduce handles sell/exit signals: only the kill switch (a true
// stop-everything control) can block reducing risk. Suspension, exposure,
// correlation, volatility, and risk-budget checks are skipped entirely --
// they exist to stop risk from growing, not to trap a user in a position.
//
// currentHeld here is this automation's OWN notional (automationNotional),
// not the symbol's blended position -- see Validate. The qty cap below
// mirrors that: it's bounded by this automation's own reconstructed lot
// (HeldLots), never by the shared Position row, so an exit can never sell
// shares a different automation bought into the same symbol.
func validateReduce(req EvalRequest, price, currentHeld, proposedTotal float64) Decision {
	var stages []StageResult
	if blocked, reason := CheckKillSwitch(req.RiskSettings); blocked {
		stages = append(stages, StageResult{Stage: "kill_switch", Status: "reject", Reason: reason, RuleTriggered: "kill_switch"})
		return auditAndReturn(req, Decision{Approved: false, Reason: reason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "kill_switch", Status: "pass", Reason: "Kill switch is not active"})

	reduceNotional := currentHeld - proposedTotal
	held := 0.0
	if lot, ok := req.heldLots[req.Signal.Symbol]; ok {
		held = lot.Qty
	}
	// Whole shares (equity) or whole lots (futures), capped at the holding --
	// see RoundSellToLot, which also handles a full exit of a legacy fractional
	// / sub-lot position exactly rather than flooring dust into a permanently
	// un-exitable remainder. lotSizeFor is 1 for cash equity.
	qty := RoundSellToLot(reduceNotional/price, held, lotSizeFor(req))
	if qty <= 0 {
		stages = append(stages, StageResult{Stage: "no_action", Status: "pass",
			Reason: "Reduction rounds to less than one share"})
		return auditAndReturn(req, Decision{Approved: true, FinalSide: "", FinalQty: 0,
			Reason: "No whole share to sell", Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "position_sizing", Status: "pass",
		Reason: fmt.Sprintf("Reducing/exiting position by %.0f share(s) (Rs.%.0f)", qty, qty*price)})

	return auditAndReturn(req, Decision{
		Approved:     true,
		FinalSide:    "sell",
		FinalQty:     qty,
		Reason:       "Approved (reducing exposure): " + req.Signal.Reason,
		SizingReason: "Position reduction is not subject to exposure/correlation/volatility/budget gates",
		AlgoID:       GenerateAlgoID(req.Automation.Strategy.EngineKey, req.Automation.ID),
		Stages:       stages,
	})
}

// validateIncrease handles buy/new-exposure signals: the full Steps 5-12
// pipeline, in exact research-doc order.
func validateIncrease(req EvalRequest, universe []marketdata.Symbol, price, currentHeld, epsilon float64) Decision {
	var stages []StageResult

	// Step 4 -- Kill switch (re-checked here even though the market gate
	// doesn't check it, so a switch flipped mid-tick still blocks new risk).
	if blocked, reason := CheckKillSwitch(req.RiskSettings); blocked {
		stages = append(stages, StageResult{Stage: "kill_switch", Status: "reject", Reason: reason, RuleTriggered: "kill_switch"})
		return auditAndReturn(req, Decision{Approved: false, Reason: reason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "kill_switch", Status: "pass", Reason: "Kill switch is not active"})

	// Step 5 -- Strategy suspension (computed once per automation per tick
	// by engine.go; only blocks NEW exposure, per this file's doc comment).
	if req.Suspended {
		stages = append(stages, StageResult{Stage: "strategy_suspension", Status: "reject", Reason: req.SuspendReason, RuleTriggered: "strategy_suspended"})
		return auditAndReturn(req, Decision{Approved: false, Reason: req.SuspendReason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "strategy_suspension", Status: "pass", Reason: "Automation is active"})

	// Account-level circuit breaker (Section 4.6) -- "no new entries" only,
	// checked alongside the kill switch since both are account-wide stops.
	portfolioValue := req.Portfolio.Cash + req.Portfolio.EquityValue
	if halted, reason := CheckAccountCircuitBreaker(req.Automation.UserID, req.Automation.Mode, portfolioValue, req.RiskSettings); halted {
		stages = append(stages, StageResult{Stage: "account_circuit_breaker", Status: "reject", Reason: reason, RuleTriggered: "loss_limit_circuit_breaker"})
		return auditAndReturn(req, Decision{Approved: false, Reason: reason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "account_circuit_breaker", Status: "pass", Reason: "Daily/weekly/monthly drawdown within limits"})

	// Steps 6-7 -- Portfolio, position, and sector exposure.
	expApproved, headroom, expReason := CheckExposure(req, universe)
	if !expApproved {
		stages = append(stages, StageResult{Stage: "exposure", Status: "reject", Reason: expReason, RuleTriggered: "exposure_limit"})
		return auditAndReturn(req, Decision{Approved: false, Reason: expReason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "exposure", Status: "pass", Reason: expReason})

	// Step 8 -- Correlation.
	if corrApproved, corrReason := CheckCorrelation(req); !corrApproved {
		threshold := req.RiskSettings.CorrelationThreshold
		stages = append(stages, StageResult{Stage: "correlation", Status: "reject", Reason: corrReason, RuleTriggered: "correlation_limit", Threshold: &threshold})
		return auditAndReturn(req, Decision{Approved: false, Reason: corrReason, Stages: stages})
	} else if corrReason != "" {
		stages = append(stages, StageResult{Stage: "correlation", Status: "pass", Reason: corrReason})
	}

	// Step 9 -- Volatility.
	volApproved, vol, volReason := CheckVolatility(req)
	if !volApproved {
		threshold := MaxAnnualizedVolatilityPct
		stages = append(stages, StageResult{Stage: "volatility", Status: "reject", Reason: volReason, RuleTriggered: "volatility_ceiling", Threshold: &threshold})
		return auditAndReturn(req, Decision{Approved: false, Reason: volReason, Stages: stages})
	}
	if volReason != "" {
		stages = append(stages, StageResult{Stage: "volatility", Status: "pass", Reason: fmt.Sprintf("%s (%.0f%% annualized)", volReason, vol)})
	}

	// Step 10 -- Risk budget.
	budgetApproved, remainingBudget, budgetReason := CheckRiskBudget(req)
	if !budgetApproved {
		stages = append(stages, StageResult{Stage: "risk_budget", Status: "reject", Reason: budgetReason, RuleTriggered: "risk_budget_exhausted"})
		return auditAndReturn(req, Decision{Approved: false, Reason: budgetReason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "risk_budget", Status: "pass", Reason: budgetReason})

	maxAdditional := headroom.MaxAdditionalNotional
	if remainingBudget < maxAdditional {
		maxAdditional = remainingBudget
	}

	// Step 11 -- Position sizing (computes the desired TOTAL, then this
	// pipeline -- not ComputeSize itself -- derives and caps the
	// INCREMENTAL delta against the headroom established in Steps 6-10).
	totalTarget, sizingReason, model := ComputeSize(req)
	incremental := totalTarget - currentHeld
	if incremental > maxAdditional {
		incremental = maxAdditional
		sizingReason += fmt.Sprintf(" (capped to an additional Rs.%.0f by available exposure/budget headroom)", maxAdditional)
	}
	stages = append(stages, StageResult{Stage: "position_sizing", Status: "pass", Reason: sizingReason})

	if incremental <= epsilon {
		stages = append(stages, StageResult{Stage: "no_action", Status: "pass", Reason: "Sized increment is below the minimum meaningful order size"})
		return auditAndReturn(req, Decision{Approved: true, FinalSide: "", FinalQty: 0, Reason: "No meaningful increment to execute", Stages: stages, SizingModel: string(model)})
	}

	// Whole shares (equity) or whole lots (futures), floored -- flooring (never
	// rounding up) keeps the order inside the headroom Steps 6-10 just
	// established. Done BEFORE Step 12 so the backstop validates the notional
	// that will actually be sent, not the pre-rounding intent. lotSizeFor is 1
	// for cash equity, so this is AffordableQty unchanged there.
	lot := lotSizeFor(req)
	finalQty := AffordableLotQty(incremental, price, lot)
	if finalQty <= 0 {
		unit := "a single share"
		if lot > 1 {
			unit = fmt.Sprintf("one %.0f-unit lot", lot)
		}
		stages = append(stages, StageResult{Stage: "no_action", Status: "pass",
			Reason: fmt.Sprintf("Sized increment of Rs.%.0f cannot afford %s at Rs.%.2f", incremental, unit, price)})
		return auditAndReturn(req, Decision{Approved: true, FinalSide: "", FinalQty: 0,
			Reason: "Sized increment is smaller than one tradable unit", Stages: stages, SizingModel: string(model)})
	}
	incremental = finalQty * price

	// Step 12 -- Final trade validation (post-sizing backstop).
	validApproved, validReason := ValidateTrade(req, incremental, model)
	if !validApproved {
		stages = append(stages, StageResult{Stage: "trade_validation", Status: "reject", Reason: validReason, RuleTriggered: "trade_validation_failed"})
		return auditAndReturn(req, Decision{Approved: false, Reason: validReason, Stages: stages})
	}
	stages = append(stages, StageResult{Stage: "trade_validation", Status: "pass", Reason: validReason})

	return auditAndReturn(req, Decision{
		Approved:     true,
		FinalSide:    "buy",
		FinalQty:     finalQty,
		Reason:       "Approved: " + req.Signal.Reason,
		SizingReason: sizingReason,
		SizingModel:  string(model),
		AlgoID:       GenerateAlgoID(req.Automation.Strategy.EngineKey, req.Automation.ID),
		Stages:       stages,
	})
}

// auditAndReturn implements the research doc's audit-logging requirement:
// every decision, approved or rejected, is written as a RiskEvent -- "no
// silent failures" -- and a user-facing notification is generated for
// rejections, matching the doc's example notification copy ("Trade rejected
// because maximum daily loss was exceeded", etc.).
func auditAndReturn(req EvalRequest, d Decision) Decision {
	automationID := req.Automation.ID
	writeRiskEvent(riskEventInput{
		UserID:       req.Automation.UserID,
		AutomationID: &automationID,
		Kind:         "RiskDecision",
		Symbol:       req.Signal.Symbol,
		Decision:     d,
		// One notification per automation/symbol/rule per day. The risk_events
		// row is still written every single time -- the audit trail stays
		// complete, this only throttles the notification feed. A rejection
		// cause is usually a standing condition (a sector at its cap, a cash
		// floor that hasn't moved), so re-telling the user on every evaluation
		// buries the one-off rejections that actually warrant reading.
		DedupeNotificationsPerDay: true,
	})
	return d
}

// riskEventInput is the shared shape behind both the automated
// (auditAndReturn) and manual (manualAudit) audit paths, so the two cannot
// drift apart in what they record.
type riskEventInput struct {
	UserID                    uuid.UUID
	AutomationID              *uuid.UUID
	Kind                      string
	Symbol                    string
	Decision                  Decision
	DedupeNotificationsPerDay bool
}

// writeRiskEvent implements the research doc's audit-logging requirement:
// every decision, approved or rejected, is written as a RiskEvent -- "no
// silent failures" -- and a user-facing notification is generated for
// rejections.
func writeRiskEvent(in riskEventInput) {
	d := in.Decision
	if database.DB == nil {
		zap.L().Error("risk: cannot persist risk decision because the database is unavailable",
			zap.String("kind", in.Kind), zap.String("symbol", in.Symbol))
		return
	}
	stagesJSON, _ := json.Marshal(d.Stages)

	decisionStr := "approved"
	severity := "info"
	if !d.Approved {
		decisionStr = "rejected"
		severity = "warn"
	}

	var ruleTriggered string
	var threshold *float64
	for i := len(d.Stages) - 1; i >= 0; i-- {
		if d.Stages[i].Status == "reject" {
			ruleTriggered = d.Stages[i].RuleTriggered
			threshold = d.Stages[i].Threshold
			break
		}
	}

	// Checked BEFORE the event below is written, so the event this call is
	// about doesn't count as its own prior occurrence.
	alreadyReported := false
	if !d.Approved && in.DedupeNotificationsPerDay && in.AutomationID != nil {
		alreadyReported = rejectionAlreadyNotifiedToday(*in.AutomationID, in.Symbol, ruleTriggered)
	}

	if err := database.DB.Create(&models.RiskEvent{
		ID:            uuid.New(),
		UserID:        in.UserID,
		AutomationID:  in.AutomationID,
		Kind:          in.Kind,
		Severity:      severity,
		Symbol:        in.Symbol,
		RuleTriggered: ruleTriggered,
		Threshold:     threshold,
		Decision:      decisionStr,
		Reason:        d.Reason,
		Payload:       string(stagesJSON),
	}).Error; err != nil {
		zap.L().Error("risk: failed to persist risk decision", zap.String("kind", in.Kind), zap.String("symbol", in.Symbol), zap.Error(err))
		return
	}

	if !d.Approved && !alreadyReported {
		notify.Create(in.UserID, "trade_rejected",
			fmt.Sprintf("Trade rejected: %s", in.Symbol), d.Reason, "")
	}
}

// rejectionAlreadyNotifiedToday reports whether this automation has already
// recorded a rejection for the same symbol and rule today -- IST calendar
// today, matching every other period boundary in this package (see
// drawdown.go). It previously used time.Now().Truncate(24h), which is UTC
// midnight, i.e. 05:30 IST.
func rejectionAlreadyNotifiedToday(automationID uuid.UUID, symbol, ruleTriggered string) bool {
	if database.DB == nil {
		return false
	}
	var count int64
	err := database.DB.Model(&models.RiskEvent{}).
		Where("automation_id = ? AND symbol = ? AND rule_triggered = ? AND decision = ? AND created_at >= ?",
			automationID, symbol, ruleTriggered, "rejected", StartOfTradingDay(time.Now())).
		Limit(1).Count(&count).Error
	if err != nil {
		// Fail open: a failed dedupe read must not swallow a notification
		// the user might genuinely need to see.
		return false
	}
	return count > 0
}
