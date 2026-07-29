// Package reconcile cross-checks this app's local record of a broker
// connection's real orders against what the broker itself reports --
// closing the gap CLAUDE.md's "portfolio state is broker-derived, never
// assumed" rule cares about. It matters specifically for the real-broker
// path (manual_trade.go's placeViaBroker): a placed order gets its status
// frozen at whatever the broker's synchronous PlaceOrder response said
// (for Motilal Oswal, always "submitted" -- see
// internal/broker/motilaloswal/trading.go), and nothing else polls the broker
// again to learn it later filled, partially filled, or was rejected.
//
// This applies to BOTH real-order paths: manual orders (manual_trade.go's
// placeViaBroker) and automated ones (internal/engine.LiveRuntime, which
// places real broker orders for "live" mode automations). An earlier version
// of this comment said automations never place real orders; that stopped
// being true when the live runtime landed, and it is precisely the automated
// path where nobody is watching that reconciliation matters most.
//
// Beyond refreshing order status, this also CORRECTS the provisional Trade
// row the live runtime books at submission when the real outcome differs --
// see reconcileTrade.
package reconcile

import (
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"flowtrade/internal/brokersession"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"math"
	"strings"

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

// reversalExplanation is Trade.Explanation for a reconciliation reversal --
// built as a struct and marshalled, not hand-assembled with fmt.Sprintf,
// because Reason itself can contain a %q-quoted broker status ("rejected")
// and embedding that directly into a JSON string template broke the JSON
// (SQLSTATE 22P02, invalid input syntax for type json): %q's own quote
// characters closed the JSON string early. json.Marshal escapes them
// correctly instead. The Create call that used to silently swallow this
// error is exactly why it went unnoticed -- every reversal write failed
// from day one; see reconcileTrade's error handling below.
type reversalExplanation struct {
	Source       string `json:"source"`
	Reason       string `json:"reason"`
	BrokerStatus string `json:"broker_status"`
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

			if d := reconcileTrade(lo, bo); d != nil {
				found = append(found, *d)
			}
		}
	}

	// Positions/holdings the broker reports but this app never placed an
	// order for -- e.g. activity done directly in the broker's own app,
	// bypassing FlowTrade entirely. Best-effort: a broker adapter without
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

// reconcileTrade corrects the Trade row behind a live order whose real
// outcome differs from what was assumed at submission.
//
// engine.LiveRuntime books a Trade the moment the broker ACCEPTS an order,
// at the reference price the sizing used, because risk.CheckRiskBudget's
// per-automation capital tracking reads Trade rows and a live automation has
// to participate in that gate. The assumption is provisional by construction:
// acceptance is not execution. Until now nothing ever revisited it, so an
// order the exchange later rejected or cancelled left a Trade row asserting a
// fill that never happened -- inflating deployed capital, P&L, and the
// win-rate statistics, permanently.
//
// Corrections are new rows, never edits: Trade is an append-only financial
// record (CLAUDE.md). A cancelled or rejected order gets an offsetting
// reversal trade; a fill at a different price than assumed gets an adjusting
// row for the difference.
func reconcileTrade(local models.Order, brokerOrder broker.OrderResult) *discrepancy {
	var trade models.Trade
	if err := database.DB.Where("order_id = ?", local.ID).
		Order("executed_at asc").First(&trade).Error; err != nil {
		return nil // no trade booked for this order; nothing to correct
	}
	// Already reversed by an earlier run.
	var reversals int64
	database.DB.Model(&models.Trade{}).
		Where("order_id = ? AND explanation::text LIKE ?", local.ID, `%"reconciliation_reversal"%`).
		Count(&reversals)
	if reversals > 0 {
		return nil
	}

	status := strings.ToLower(brokerOrder.Status)
	didNotFill := status == "rejected" || status == "cancelled" || status == "canceled" || status == "expired"

	if didNotFill {
		reversalSide := "sell"
		if trade.Side == "sell" {
			reversalSide = "buy"
		}
		explanation, _ := json.Marshal(reversalExplanation{
			Source:       "reconciliation_reversal",
			Reason:       fmt.Sprintf("The broker reports this order as %q, so the provisional fill booked at submission is reversed.", brokerOrder.Status),
			BrokerStatus: brokerOrder.Status,
		})
		if err := database.DB.Create(&models.Trade{
			ID: uuid.New(), UserID: trade.UserID, OrderID: trade.OrderID, AutomationID: trade.AutomationID,
			Mode: trade.Mode, Symbol: trade.Symbol, Side: reversalSide, Qty: trade.Qty,
			Price: trade.Price, IntendedPrice: trade.IntendedPrice,
			PriceSource: "reconciliation_reversal", PnL: -trade.PnL,
			Explanation: string(explanation),
		}).Error; err != nil {
			zap.L().Error("reconcile: failed to write the reversal trade for an order that never filled -- "+
				"the local Trade row still asserts a fill that did not happen",
				zap.String("order_id", local.ID.String()), zap.Error(err))
			return nil
		}
		zap.L().Warn("reconcile: reversed a provisional trade for an order that never filled",
			zap.String("order_id", local.ID.String()), zap.String("broker_status", brokerOrder.Status))

		notify.Create(trade.UserID, "reconciliation_drift",
			fmt.Sprintf("Correction: %s %s did not fill", trade.Side, trade.Symbol),
			fmt.Sprintf("Your broker reports this order as %q. The provisional fill FlowTrade recorded when the order was accepted has been reversed, so your P&L and deployed capital are correct again.", brokerOrder.Status), "")

		return &discrepancy{
			Type: "provisional_fill_reversed", OrderID: local.ID.String(), Symbol: trade.Symbol,
			Detail: fmt.Sprintf("broker reports %q; reversed the provisional trade booked at submission", brokerOrder.Status),
		}
	}

	// Filled, but at a materially different price than the reference price
	// assumed. Book the difference rather than rewriting history.
	if brokerOrder.AvgPrice > 0 && trade.Qty > 0 {
		drift := brokerOrder.AvgPrice - trade.Price
		if math.Abs(drift) > 0.01 {
			if err := database.DB.Create(&models.Trade{
				ID: uuid.New(), UserID: trade.UserID, OrderID: trade.OrderID, AutomationID: trade.AutomationID,
				Mode: trade.Mode, Symbol: trade.Symbol, Side: trade.Side, Qty: 0,
				Price: brokerOrder.AvgPrice, IntendedPrice: trade.Price,
				PriceSource: "reconciliation_adjustment",
				// Qty 0 so this doesn't move deployed capital -- only the
				// price difference is being recorded.
				PnL: -drift * trade.Qty,
				Explanation: fmt.Sprintf(
					`{"source":"reconciliation_adjustment","reason":"Real fill averaged Rs.%.2f against the Rs.%.2f assumed at submission.","slippage":%.4f}`,
					brokerOrder.AvgPrice, trade.Price, drift),
			}).Error; err != nil {
				zap.L().Error("reconcile: failed to write the fill-price adjustment trade",
					zap.String("order_id", local.ID.String()), zap.Error(err))
				return nil
			}
			return &discrepancy{
				Type: "fill_price_adjusted", OrderID: local.ID.String(), Symbol: trade.Symbol,
				Detail: fmt.Sprintf("real fill Rs.%.2f vs Rs.%.2f assumed at submission", brokerOrder.AvgPrice, trade.Price),
			}
		}
	}
	return nil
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
