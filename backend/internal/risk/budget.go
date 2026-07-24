package risk

import (
	"fmt"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
)

// CheckRiskBudget implements Section 12.2 Step 10 (Section 10.5): "an MVP
// can start with simple capital-based budgeting (each strategy gets its
// user-specified capital slice)" -- exactly what this does, using
// Trade.AutomationID (already tagged on every trade) to compute how much of
// THIS automation's own allocated capital slice is already deployed, net of
// buys and sells, independent of what other automations on the same account
// are doing. The account-wide backstop (Section 10.1's "sum of all
// strategies' exposure never exceeds total account capital") is enforced
// separately and more strongly by CheckExposure's use of the shared,
// authoritative Portfolio.Cash figure -- this check is the finer-grained,
// per-strategy layer on top of that, not a replacement for it.
func CheckRiskBudget(req EvalRequest) (approved bool, remainingBudget float64, reason string) {
	auto := req.Automation
	if auto.Capital <= 0 {
		return false, 0, "This automation has no capital allocated"
	}

	var deployed float64
	var rows []models.Trade
	database.DB.Where("automation_id = ?", auto.ID).Find(&rows)
	for _, t := range rows {
		notional := t.Qty * t.Price
		if t.Side == "buy" {
			deployed += notional
		} else {
			deployed -= notional
		}
	}
	if deployed < 0 {
		deployed = 0
	}

	remaining := auto.Capital - deployed
	if remaining <= 0 {
		return false, 0, fmt.Sprintf("This automation has already deployed its full allocated capital of Rs.%.0f", auto.Capital)
	}
	return true, remaining, "Risk budget available"
}
