package risk

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"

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

	deployed, err := DeployedCapitalChecked(auto.ID)
	if err != nil {
		return false, 0, "Unable to verify this automation's deployed capital; new positions are blocked until the risk budget is available"
	}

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
// "what does THIS automation still hold" -- used throughout the risk/engine
// package (drawdown, the per-lot stop-loss/take-profit gates,
// attributedRealizedPnL, the manual Sell handler) and by the P&L handlers in
// api/handlers, everywhere the answer needs to be "what did I pay, on
// average, for the shares I am STILL holding."
//
// AvgBuyPrice is a proper weighted-average cost basis, computed by replaying
// this automation's trades in chronological order: each buy blends into the
// running average, each sell reduces quantity WITHOUT changing the average
// cost of what remains (standard weighted-average-cost accounting, the same
// convention a real brokerage statement uses). This replaced a
// lifetime-buy-notional / lifetime-buy-quantity formula that silently
// included the cost of shares already sold -- found 2026-09-21: buy 100@100,
// sell 50@150, buy 50 more@200 leaves 100 shares actually held at a true
// cost of 150/share, but the old formula reported (100*100+50*200)/150 =
// 133.33/share, materially overstating unrealized P&L, understating a
// stop-loss's real loss%, and (via attributedRealizedPnL) stamping the wrong
// realized P&L onto every sell after a symbol had been partially traded --
// which also silently corrupted CreditAutomationCapital and drawdown
// tracking, since both are driven by that same Trade.PnL.
//
// Deliberately NOT used by DeployedCapital/CheckRiskBudget below, which
// needs the OPPOSITE property (P&L-neutral regardless of interim round
// trips) for a different reason entirely -- see that function's own doc
// comment. DeployedCapital runs its own separate, intentionally-different
// aggregate query rather than calling this.
func HeldLots(automationID uuid.UUID) map[string]HeldLot {
	lots, err := HeldLotsChecked(automationID)
	if err != nil {
		return map[string]HeldLot{}
	}
	return lots
}

// HeldLotsChecked reconstructs the automation's open lots and preserves
// database errors for risk gates. An empty book and an unreadable book must
// not be treated as the same state when deciding whether an order is safe.
func HeldLotsChecked(automationID uuid.UUID) (map[string]HeldLot, error) {
	out := map[string]HeldLot{}
	if database.DB == nil {
		return nil, fmt.Errorf("risk: database unavailable while loading held lots")
	}

	var trades []models.Trade
	err := database.DB.
		Select("symbol", "side", "qty", "price").
		Where("automation_id = ?", automationID).
		Order("executed_at asc, id asc").
		Find(&trades).Error
	if err != nil {
		return nil, fmt.Errorf("risk: load held lots for automation %s: %w", automationID, err)
	}

	type lot struct {
		qty     float64
		avgCost float64
	}
	book := map[string]*lot{}
	for _, t := range trades {
		l, ok := book[t.Symbol]
		if !ok {
			l = &lot{}
			book[t.Symbol] = l
		}
		if t.Side == "buy" {
			totalCost := l.qty*l.avgCost + t.Qty*t.Price
			l.qty += t.Qty
			if l.qty > 0 {
				l.avgCost = totalCost / l.qty
			}
			continue
		}
		// A sell reduces quantity only -- the average cost of whatever
		// shares remain is unchanged by selling some of them.
		l.qty -= t.Qty
		if l.qty <= 0 {
			l.qty, l.avgCost = 0, 0 // fully flat: the next buy starts a fresh lot
		}
	}

	for symbol, l := range book {
		if l.qty <= 0 {
			continue // flat or net short (shouldn't happen; leverage is 0x)
		}
		out[symbol] = HeldLot{Qty: l.qty, AvgBuyPrice: l.avgCost}
	}
	return out, nil
}

// DeployedCapital is the cost basis of the positions this automation
// currently holds, derived from its own trade history. Exported because the
// engine's funding gate and the live runtime both need the same figure
// without re-running the whole budget check.
func DeployedCapital(automationID uuid.UUID) float64 {
	deployed, _ := DeployedCapitalChecked(automationID)
	return deployed
}

// DeployedCapitalChecked returns an error instead of reporting zero when
// the trade history cannot be read. Risk gates must not grant a full capital
// allocation based on an unknown book.
func DeployedCapitalChecked(automationID uuid.UUID) (float64, error) {
	if database.DB == nil {
		return 0, fmt.Errorf("risk: database unavailable while loading deployed capital")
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
		return 0, fmt.Errorf("risk: load deployed capital for automation %s: %w", automationID, err)
	}

	var deployed float64
	for _, r := range rows {
		if r.NetQty <= 0 || r.BuyQty <= 0 {
			continue // flat or net short (shouldn't happen; leverage is 0x)
		}
		avgBuyPrice := r.BuyNotional / r.BuyQty
		deployed += r.NetQty * avgBuyPrice
	}
	return deployed, nil
}

// CreditAutomationCapital moves an automation's own realized P&L into its
// allocation: a loss shrinks Automation.Capital by the same amount, a profit
// grows it. This is deliberately NOT what DeployedCapital does above --
// DeployedCapital stays P&L-neutral (quantity-based cost basis of what is
// STILL HELD) precisely because conflating it with realized P&L was the bug
// that made a losing automation's budget permanently shrink against an empty
// book (see CheckRiskBudget's doc comment). Capital is a different number:
// the allocation CEILING itself, which this feature intentionally makes move
// with performance -- a profitable automation earns more room to compound,
// a losing one is throttled toward smaller size, same as a trader who's
// actually managing their own capital would experience. Every attributed
// sell (an automation's own strategy exit, a manual Sell, or a stop-and-sell)
// calls this with that sell's own attributed PnL (see engine.go's
// attributedRealizedPnL).
//
// A single atomic UPDATE rather than read-modify-write: Automation has no
// optimistic-lock version column, and letting Postgres compute
// GREATEST(capital + pnl, 0) server-side is race-safe against concurrent
// sells (the engine tick and a manual Sell) without needing one. Floored at
// zero -- a negative allocation has no sensible meaning to display or size
// future entries against, and UpdateCapitalRequest's own validation already
// treats "capital > 0" as the only valid state for a user-set value.
func CreditAutomationCapital(automationID uuid.UUID, pnl float64) error {
	if pnl == 0 || database.DB == nil {
		return nil
	}
	return database.DB.Exec(
		`UPDATE automations SET capital = GREATEST(capital + ?, 0) WHERE id = ?`,
		pnl, automationID,
	).Error
}
