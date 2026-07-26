// Package reconcile cross-checks this app's local record of a broker
// connection's real orders against what the broker itself reports --
// closing the gap CLAUDE.md's "portfolio state is broker-derived, never
// assumed" rule cares about. It matters specifically for the real-broker
// path (manual_trade.go's placeViaBroker): a placed order gets its status
// frozen at whatever the broker's synchronous PlaceOrder response said
// (for Motilal Oswal, always "submitted" -- see
// internal/broker/motilaloswal/trading.go), and nothing else ever polls
// the broker again to learn it later filled, partially filled, or was
// rejected. Automations never place real orders at all yet (every
// "live_sim" fill is simulated), so this package only ever has anything to
// check for connections a user has placed manual live orders through.
package reconcile

import (
	"context"
	"encoding/json"
	"fmt"
	"ruleforge/internal/broker"
	"ruleforge/internal/brokersession"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"ruleforge/internal/notify"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// discrepancy is one finding from a run -- serialized into
// ReconciliationRun.Discrepancies.
type discrepancy struct {
	Type    string `json:"type"` // status_mismatch|order_missing_from_broker|untracked_position
	OrderID string `json:"order_id,omitempty"`
	Symbol  string `json:"symbol"`
	Detail  string `json:"detail"`
}

// Run reconciles one broker connection: refreshes local order status from
// the broker's order book, then flags any broker-reported position with no
// matching local order trail. Always returns a ReconciliationRun (even on
// failure, with Status "error") -- the run itself is the audit record, so a
// failed attempt still needs to be visible, not just logged.
func Run(ctx context.Context, conn models.BrokerConnection) models.ReconciliationRun {
	run := models.ReconciliationRun{
		ID:                 uuid.New(),
		UserID:             conn.UserID,
		BrokerConnectionID: conn.ID,
		Status:             "ok",
	}

	fail := func(err error) models.ReconciliationRun {
		run.Status = "error"
		run.ErrorMessage = err.Error()
		run.Discrepancies = "[]"
		database.DB.Create(&run)
		return run
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		return fail(fmt.Errorf("no adapter registered for broker %q", conn.Broker))
	}

	session, err := brokersession.Resolve(ctx, conn)
	if err != nil {
		return fail(err)
	}

	brokerOrders, err := b.OrderBook(ctx, session)
	if err != nil {
		return fail(fmt.Errorf("fetching order book: %w", err))
	}
	brokerByID := make(map[string]broker.OrderResult, len(brokerOrders))
	for _, o := range brokerOrders {
		brokerByID[o.BrokerOrderID] = o
	}

	var localOrders []models.Order
	database.DB.Where("broker_connection_id = ? AND broker_order_id <> ''", conn.ID).Find(&localOrders)

	var found []discrepancy
	updated := 0
	for _, lo := range localOrders {
		bo, ok := brokerByID[lo.BrokerOrderID]
		if !ok {
			found = append(found, discrepancy{
				Type: "order_missing_from_broker", OrderID: lo.ID.String(), Symbol: lo.Symbol,
				Detail: "local order has a broker_order_id the broker's current order book doesn't contain (may just have aged out of it)",
			})
			continue
		}
		if bo.Status != "" && bo.Status != lo.Status {
			found = append(found, discrepancy{
				Type: "status_mismatch", OrderID: lo.ID.String(), Symbol: lo.Symbol,
				Detail: fmt.Sprintf("local status %q, broker now reports %q", lo.Status, bo.Status),
			})
			database.DB.Model(&models.Order{}).Where("id = ?", lo.ID).Updates(map[string]any{
				"status": bo.Status,
				"reason": bo.Reason,
			})
			updated++
		}
	}

	// Positions/holdings the broker reports but this app never placed an
	// order for -- e.g. activity done directly in the broker's own app,
	// bypassing RuleForge entirely. Best-effort: a broker adapter without
	// a real Positions/Holdings implementation just contributes nothing
	// here rather than failing the whole run.
	tracked := trackedSymbols(conn.ID)
	if positions, err := b.Positions(ctx, session); err == nil {
		for _, p := range positions {
			if p.Qty != 0 && !tracked[p.Symbol] {
				found = append(found, discrepancy{
					Type: "untracked_position", Symbol: p.Symbol,
					Detail: fmt.Sprintf("broker reports a %.2f qty position with no matching local order for this connection", p.Qty),
				})
			}
		}
	}
	if holdings, err := b.Holdings(ctx, session); err == nil {
		for _, h := range holdings {
			if h.Qty != 0 && !tracked[h.Symbol] {
				found = append(found, discrepancy{
					Type: "untracked_position", Symbol: h.Symbol,
					Detail: fmt.Sprintf("broker reports a %.2f qty holding with no matching local order for this connection", h.Qty),
				})
			}
		}
	}

	discJSON, _ := json.Marshal(found)
	run.Discrepancies = string(discJSON)
	run.OrdersChecked = len(localOrders)
	run.OrdersUpdated = updated
	if len(found) > 0 {
		run.Status = "discrepancies_found"
	}

	if err := database.DB.Create(&run).Error; err != nil {
		zap.L().Error("reconcile: failed to save run", zap.String("connection_id", conn.ID.String()), zap.Error(err))
	}

	if len(found) > 0 {
		notify.Create(conn.UserID, "reconciliation_drift",
			fmt.Sprintf("Reconciliation found %d discrepancy(ies)", len(found)),
			fmt.Sprintf("Broker connection review flagged %d issue(s) -- %d order(s) updated. Check the Reconciliation tab for details.", len(found), updated),
			"")
	}

	return run
}

// trackedSymbols returns every symbol this app has ever placed a filled/
// submitted order for through this connection -- the baseline
// "untracked_position" compares broker-reported holdings against.
func trackedSymbols(connectionID uuid.UUID) map[string]bool {
	var symbols []string
	database.DB.Model(&models.Order{}).
		Where("broker_connection_id = ?", connectionID).
		Distinct().Pluck("symbol", &symbols)

	out := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		out[s] = true
	}
	return out
}
