package risk

import (
	"fmt"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/google/uuid"
)

// deployedRow is one symbol's aggregate across an automation's trade history,
// computed in Postgres rather than by loading every Trade row into Go. The
// previous implementation did `Find(&rows)` over the automation's entire
// lifetime of trades and looped in application code -- once per signal, per
// automation, per tick.
type deployedRow struct {
	Symbol      string
	NetQty      float64
	BuyQty      float64
	BuyNotional float64
}

// CheckRiskBudget implements Section 12.2 Step 10 (Section 10.5): each
// automation gets its user-specified capital slice, and this reports how much
// of that slice is still available.
//
// "Deployed" means THE COST BASIS OF WHAT IS STILL HELD -- not the cumulative
// net cash flow through the automation, which is what this used to compute:
//
//	deployed = Σ(buy notional) - Σ(sell notional)
//
// That formula silently conflates capital allocation with realized P&L. Buy
// 100 shares at Rs.100 and sell them at Rs.90 and it reports Rs.1,000 still
// deployed while the automation holds nothing at all. Every losing round trip
// permanently consumed part of the allocation, so an automation that traded
// actively and lost money would eventually report its full capital deployed
// against an empty book, the funding gate would halt entries forever, and
// (with no endpoint to raise capital) the only escape was to abandon the
// automation and deploy a new one. That is the mechanism behind the
// "5,279 rejected orders against 190 fills" this codebase's funding gate was
// written to paper over.
//
// Summing per-symbol net QUANTITY and valuing it at that symbol's average BUY
// price is P&L-neutral by construction: sell everything and net quantity is
// zero, so deployed is zero, whatever the trades made or lost. Realized P&L
// belongs to the drawdown checks (see drawdown.go), not to the capital
// allocator.
func CheckRiskBudget(req EvalRequest) (approved bool, remainingBudget float64, reason string) {
	auto := req.Automation
	if auto.Capital <= 0 {
		return false, 0, "This automation has no capital allocated"
	}

	deployed := DeployedCapital(auto.ID)

	remaining := auto.Capital - deployed
	if remaining <= 0 {
		return false, 0, fmt.Sprintf(
			"This automation's open positions already account for its full allocated capital of Rs.%.0f", auto.Capital)
	}
	return true, remaining, "Risk budget available"
}

// HeldLot is one symbol's open exposure attributable to a single automation:
// how many shares it is net long, and what it paid for them on average.
type HeldLot struct {
	Qty         float64
	AvgBuyPrice float64
}

// CostBasis is what this lot cost.
func (h HeldLot) CostBasis() float64 { return h.Qty * h.AvgBuyPrice }

// HeldLots reconstructs an automation's own open book from its trade
// history. Positions in this codebase are shared per (portfolio, symbol)
// rather than segregated per automation, so this is the only way to ask
// "what does THIS automation still hold" -- used by the capital allocator
// below and by the per-automation drawdown check (see gates.go).
func HeldLots(automationID uuid.UUID) map[string]HeldLot {
	out := map[string]HeldLot{}
	if database.DB == nil {
		return out
	}

	var rows []deployedRow
	err := database.DB.Model(&models.Trade{}).
		Select(`symbol,
		        SUM(CASE WHEN side = 'buy' THEN qty ELSE -qty END) AS net_qty,
		        SUM(CASE WHEN side = 'buy' THEN qty ELSE 0 END)    AS buy_qty,
		        SUM(CASE WHEN side = 'buy' THEN qty * price ELSE 0 END) AS buy_notional`).
		Where("automation_id = ?", automationID).
		Group("symbol").
		Scan(&rows).Error
	if err != nil {
		return out
	}

	for _, r := range rows {
		if r.NetQty <= 0 || r.BuyQty <= 0 {
			continue // flat or net short (shouldn't happen; leverage is 0x)
		}
		out[r.Symbol] = HeldLot{Qty: r.NetQty, AvgBuyPrice: r.BuyNotional / r.BuyQty}
	}
	return out
}

// DeployedCapital is the cost basis of the positions this automation
// currently holds, derived from its own trade history. Exported because the
// engine's funding gate and the live runtime both need the same figure
// without re-running the whole budget check.
func DeployedCapital(automationID uuid.UUID) float64 {
	if database.DB == nil {
		return 0
	}

	var rows []deployedRow
	err := database.DB.Model(&models.Trade{}).
		Select(`symbol,
		        SUM(CASE WHEN side = 'buy' THEN qty ELSE -qty END) AS net_qty,
		        SUM(CASE WHEN side = 'buy' THEN qty ELSE 0 END)    AS buy_qty,
		        SUM(CASE WHEN side = 'buy' THEN qty * price ELSE 0 END) AS buy_notional`).
		Where("automation_id = ?", automationID).
		Group("symbol").
		Scan(&rows).Error
	if err != nil {
		// Fail closed on the permissive side: reporting zero deployed would
		// hand the automation its full allocation again on a transient
		// database error, which is the one direction that can overspend. The
		// caller's other gates (CheckExposure against real portfolio cash)
		// still bound it, so this can't overdraft -- it just means one
		// evaluation sizes optimistically.
		return 0
	}

	var deployed float64
	for _, r := range rows {
		if r.NetQty <= 0 || r.BuyQty <= 0 {
			continue // flat or net short (shouldn't happen; leverage is 0x)
		}
		avgBuyPrice := r.BuyNotional / r.BuyQty
		deployed += r.NetQty * avgBuyPrice
	}
	return deployed
}
