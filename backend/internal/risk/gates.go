package risk

import (
	"encoding/json"
	"fmt"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/google/uuid"
)

// CheckKillSwitch implements Section 12.2 Step 4 (Emergency Stop / Kill
// Switch Check, Section 4.9). It is deliberately also consulted as part of
// the market gate's spirit at Step 1 and re-checked here at Step 4 -- the
// research doc calls this redundancy intentional (Section 12.3, point 3):
// the kill switch must override a pipeline that was already mid-evaluation
// when it was triggered, so it is never checked only once.
func CheckKillSwitch(rs models.RiskSetting) (blocked bool, reason string) {
	if rs.KillSwitch {
		return true, "Emergency stop is active for this account -- all new orders are blocked until the kill switch is disabled"
	}
	return false, ""
}

// automationDrawdownPct computes a per-automation equity curve from that
// automation's OWN realized trade PnL (Trade.AutomationID) and returns its
// current drawdown from its own running peak, as a percentage.
//
// Known limitation, stated plainly: this uses REALIZED PnL only. Positions
// in this codebase are shared per (portfolio, symbol) rather than segregated
// per automation (see the strategy-engine integration summary), so an
// automation's own unrealized, open-position P&L is not reflected here.
// This is the honest MVP version of Section 4.8/10.1-10.3; full per-strategy
// P&L segregation is Phase 1 work (Section 10.1) requiring a real
// position-level ledger, not something to fake with today's schema.
func automationDrawdownPct(automationID uuid.UUID, capital float64) (drawdownPct float64, currentEquity float64) {
	if capital <= 0 {
		return 0, 0
	}
	var trades []models.Trade
	database.DB.Where("automation_id = ?", automationID).Order("executed_at asc").Find(&trades)

	peak := capital
	equity := capital
	for _, t := range trades {
		equity += t.PnL
		if equity > peak {
			peak = equity
		}
	}
	if peak <= 0 {
		return 0, equity
	}
	dd := (peak - equity) / peak * 100
	if dd < 0 {
		dd = 0
	}
	return dd, equity
}

// CheckAndUpdateSuspension implements Section 12.2 Step 5 (Strategy-Level
// Suspension Check) and Section 4.8 (Automatic Strategy Suspension). It:
//  1. Returns true immediately if the automation is already suspended.
//  2. Otherwise computes this automation's own drawdown (see
//     automationDrawdownPct) and, if it breaches rs.AccountAutoSuspendDrawdownPct,
//     flips the automation to "suspended", writes the audit RiskEvent, and
//     sends a "StrategyPaused" notification -- all inside this one call,
//     since Section 4.8 treats auto-suspension as a Risk Engine
//     responsibility, not something engine.go should decide on its own.
//
// Called ONCE per automation per tick, before any of that automation's
// signals are evaluated -- not once per target/signal, since suspension
// state doesn't vary per-symbol within the same tick.
func CheckAndUpdateSuspension(auto models.Automation, rs models.RiskSetting) (suspended bool, reason string) {
	if auto.Status == "suspended" {
		return true, "This automation is suspended -- resume it manually once you've reviewed why, or adjust its risk settings"
	}

	threshold := rs.AccountAutoSuspendDrawdownPct
	if threshold <= 0 {
		threshold = 15 // Balanced-profile default (Section 13.2) if settings are somehow uninitialized
	}

	dd, _ := automationDrawdownPct(auto.ID, auto.Capital)
	if dd < threshold {
		return false, ""
	}

	reason = fmt.Sprintf("Automatically suspended: this automation's own drawdown reached %.1f%%, breaching its %.1f%% auto-suspend threshold", dd, threshold)
	database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).Update("status", "suspended")

	payload, _ := json.Marshal(map[string]interface{}{
		"drawdownPct":  dd,
		"thresholdPct": threshold,
	})
	database.DB.Create(&models.RiskEvent{
		ID:            uuid.New(),
		UserID:        auto.UserID,
		AutomationID:  &auto.ID,
		Kind:          "StrategyPaused",
		Severity:      "critical",
		RuleTriggered: "auto_suspend_drawdown",
		Threshold:     &threshold,
		Decision:      "suspended",
		Reason:        reason,
		Payload:       string(payload),
	})
	database.DB.Create(&models.Notification{
		ID:     uuid.New(),
		UserID: auto.UserID,
		Kind:   "strategy_paused",
		Title:  "Automation paused automatically",
		Body:   reason,
		Meta:   "{}", // see models.Order.RiskEval / manual_trade.go for why this can't be omitted
	})

	return true, reason
}
