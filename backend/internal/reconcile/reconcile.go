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
// row the live runtime books at submission when the real outcome differs,
// and BOOKS a new Trade the first time a resting order that never had one
// (a broker-side protective stop -- see engine/live.go's protective-stop
// placement) is discovered filled -- see reconcileTrade.
package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"flowtrade/internal/broker"
	"flowtrade/internal/brokersession"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/protection"
	"flowtrade/internal/ratelimit"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

// didNotFillStatuses are broker order statuses meaning the order never
// executed. MO's own documented status vocabulary
// (docs/motilal-oswal-openapi-reference.md) is: Unknown, Sent, Confirm,
// Cancel, Partial, Traded, Rejected, Error -- note "Cancel", not
// "Cancelled"/"Canceled". This previously only matched the latter two, so a
// genuinely cancelled MO order was never detected as a non-fill and its
// provisional Trade was never reversed. The extra cancelled/canceled/expired
// entries are kept for defensiveness against a future non-MO broker adapter
// (internal/broker.Broker is a shared interface) or a differently-worded
// status this app hasn't seen yet.
var didNotFillStatuses = map[string]bool{
	"rejected":  true,
	"cancel":    true,
	"cancelled": true,
	"canceled":  true,
	"expired":   true,
	"error":     true,
}

// filledStatuses are broker order statuses meaning the order is DONE
// executing -- as opposed to "Partial", which means more fills may still
// arrive and must NOT be treated as final (see reconcileTrade). MO's
// documented terminal-fill status is "Traded"; the others are kept for the
// same cross-broker-adapter reason as didNotFillStatuses above.
var filledStatuses = map[string]bool{
	"traded":    true,
	"filled":    true,
	"complete":  true,
	"completed": true,
	"executed":  true,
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
		if database.DB == nil {
			zap.L().Error("reconcile: unable to persist failed run because database is unavailable", zap.Error(err))
		} else if saveErr := database.DB.Create(&run).Error; saveErr != nil {
			zap.L().Error("reconcile: failed to persist failed run", zap.Error(saveErr), zap.NamedError("cause", err))
		}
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

	localOrders, err := loadLocalOrders(conn.ID)
	if err != nil {
		return fail(fmt.Errorf("loading local orders: %w", err))
	}

	var found []discrepancy
	updated := 0
	for _, lo := range localOrders {
		if strings.TrimSpace(lo.BrokerOrderID) == "" {
			typ := "submission_outcome_unknown"
			detail := "local broker submission intent has no broker order ID; automatic matching is ambiguous, check the broker order book and resolve manually"
			if lo.Purpose == "protective_stop" {
				typ = "protective_stop_submission_unknown"
				detail = "protective stop submission has no broker order ID; position protection must be checked manually"
			}
			found = append(found, discrepancy{Type: typ, OrderID: lo.ID.String(), Symbol: lo.Symbol, Detail: detail})
			continue
		}
		bo, ok := brokerByID[lo.BrokerOrderID]
		if !ok {
			found = append(found, discrepancy{
				Type: "order_missing_from_broker", OrderID: lo.ID.String(), Symbol: lo.Symbol,
				Detail: "local order has a broker_order_id the broker's current order book doesn't contain (may just have aged out of it)",
			})
			continue
		}
		// Ensure may have confirmed a pending resize while processing the
		// parent entry earlier in this same sweep. Refresh every protective
		// stop before reconciliation so this stale localOrders snapshot cannot
		// overwrite an unresolved resize state.
		if lo.Purpose == "protective_stop" {
			if err := database.DB.Where("id = ?", lo.ID).First(&lo).Error; err != nil {
				found = append(found, discrepancy{Type: "protective_stop_resize_unresolved", OrderID: lo.ID.String(), Symbol: lo.Symbol, Detail: "could not refresh local resize state: " + err.Error()})
				continue
			}
		}
		// A live entry can fill after its initial PlaceOrder acknowledgement
		// and after the runtime's first fill check. Recover a stop only from a
		// broker-reported positive fill quantity; Ensure persists a single
		// submission intent before any broker call and refuses ambiguous retries.
		if lo.Mode == "live" && lo.Side == "buy" && lo.Purpose != "protective_stop" &&
			lo.StopPrice != nil && bo.FilledQty > 0 && isFillReportedStatus(bo.Status) {
			if _, _, protectErr := protection.Ensure(ctx, b, session, conn, lo, bo.FilledQty); protectErr != nil {
				found = append(found, discrepancy{
					Type: "protective_stop_unresolved", OrderID: lo.ID.String(), Symbol: lo.Symbol,
					Detail: protectErr.Error(),
				})
				zap.L().Error("reconcile: protective stop recovery failed",
					zap.String("order_id", lo.ID.String()), zap.Error(protectErr))
			}
		}
		if lo.Purpose == "protective_stop" && strings.HasPrefix(strings.ToLower(lo.Status), "protection_resize_") {
			if isFillReportedStatus(bo.Status) && bo.FilledQty > 0 {
				d, didUpdate, err := reconcileOneOrder(lo.ID, bo)
				if err != nil {
					found = append(found, discrepancy{Type: "protective_stop_resize_unresolved", OrderID: lo.ID.String(), Symbol: lo.Symbol, Detail: "resize outcome is unresolved and stop fill reconciliation failed: " + err.Error()})
					continue
				}
				if d != nil {
					found = append(found, *d)
				}
				if didUpdate {
					if err := database.DB.Model(&models.Order{}).Where("id = ?", lo.ID).Updates(map[string]any{
						"status": "protection_resize_unknown",
						"reason": "broker reported a stop fill while resize confirmation was unresolved; manual position review required",
					}).Error; err != nil {
						found = append(found, discrepancy{Type: "protective_stop_resize_unresolved", OrderID: lo.ID.String(), Symbol: lo.Symbol, Detail: "stop fill was reconciled but unresolved resize gate could not be preserved: " + err.Error()})
						continue
					}
				}
			}
			found = append(found, discrepancy{Type: "protective_stop_resize_unresolved", OrderID: lo.ID.String(), Symbol: lo.Symbol, Detail: fmt.Sprintf("resize target %.4f is not confirmed by broker order status %q and total quantity %.4f; automation remains blocked", lo.Qty, bo.Status, bo.OrderQty)})
			continue
		}
		if bo.Status == "" || bo.Status == lo.Status {
			continue
		}
		found = append(found, discrepancy{
			Type: "status_mismatch", OrderID: lo.ID.String(), Symbol: lo.Symbol,
			Detail: fmt.Sprintf("local status %q, broker now reports %q", lo.Status, bo.Status),
		})

		d, didUpdate, err := reconcileOneOrder(lo.ID, bo)
		if err != nil {
			zap.L().Error("reconcile: failed reconciling one order",
				zap.String("order_id", lo.ID.String()), zap.Error(err))
			continue
		}
		if didUpdate {
			updated++
		}
		if d != nil {
			found = append(found, *d)
		}
	}

	// Positions/holdings the broker reports but this app never placed an
	// order for -- e.g. activity done directly in the broker's own app,
	// bypassing FlowTrade entirely. Best-effort: a broker adapter without
	// a real Positions/Holdings implementation just contributes nothing
	// here rather than failing the whole run.
	// Local orders (and trackedSymbols below) store this app's internal
	// asset-class Key ("GILT"); the broker reports the real ticker it
	// actually holds ("GILT5YBEES"). Translate before comparing, or every
	// asset-class sleeve position reads as untracked forever -- see
	// marketdata.KeyForFeedSymbol's doc comment.
	tracked, err := trackedSymbols(conn.ID)
	if err != nil {
		return fail(fmt.Errorf("loading tracked symbols: %w", err))
	}
	if positions, err := b.Positions(ctx, session); err == nil {
		for _, p := range positions {
			symbol := marketdata.KeyForFeedSymbol(p.Symbol)
			if p.Qty != 0 && !tracked[symbol] {
				found = append(found, discrepancy{
					Type: "untracked_position", Symbol: symbol,
					Detail: fmt.Sprintf("broker reports a %.2f qty position with no matching local order for this connection", p.Qty),
				})
			}
		}
	} else {
		found = append(found, unavailableSnapshotDiscrepancy("positions", err))
		zap.L().Warn("reconcile: position snapshot unavailable", zap.String("connection_id", conn.ID.String()), zap.Error(err))
	}
	if holdings, err := b.Holdings(ctx, session); err == nil {
		for _, h := range holdings {
			symbol := marketdata.KeyForFeedSymbol(h.Symbol)
			if h.Qty != 0 && !tracked[symbol] {
				found = append(found, discrepancy{
					Type: "untracked_position", Symbol: symbol,
					Detail: fmt.Sprintf("broker reports a %.2f qty holding with no matching local order for this connection", h.Qty),
				})
			}
		}
	} else {
		found = append(found, unavailableSnapshotDiscrepancy("holdings", err))
		zap.L().Warn("reconcile: holdings snapshot unavailable", zap.String("connection_id", conn.ID.String()), zap.Error(err))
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
		run.Status = "error"
		run.ErrorMessage = fmt.Sprintf("persist reconciliation result: %v", err)
	}

	if len(found) > 0 {
		notify.Create(conn.UserID, "reconciliation_drift",
			fmt.Sprintf("Reconciliation found %d discrepancy(ies)", len(found)),
			fmt.Sprintf("Broker connection review flagged %d issue(s) -- %d order(s) updated. Check the Reconciliation tab for details.", len(found), updated),
			"")
		alertOnReconciliationDrift(conn, len(found))
	}

	return run
}

func loadLocalOrders(connectionID uuid.UUID) ([]models.Order, error) {
	if database.DB == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	var orders []models.Order
	unresolved := []string{"submitting", "submission_unknown", "protection_submitting", "protection_submission_unknown"}
	err := database.DB.Where("broker_connection_id = ?", connectionID).
		Where("broker_order_id <> '' OR LOWER(status) IN ?", unresolved).
		Find(&orders).Error
	if err != nil {
		return nil, fmt.Errorf("query broker orders: %w", err)
	}
	return orders, nil
}

func isFillReportedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "confirm", "partial", "traded", "filled", "complete", "completed", "executed", "cancel", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func unavailableSnapshotDiscrepancy(snapshot string, err error) discrepancy {
	detail := "broker " + snapshot + " snapshot is unavailable; untracked " + snapshot + " could not be checked: " + err.Error()
	if errors.Is(err, broker.ErrNotImplemented) {
		detail = "broker adapter does not implement " + snapshot + "; untracked " + snapshot + " could not be checked"
	}
	return discrepancy{Type: snapshot + "_unavailable", Detail: detail}
}

// alertOnReconciliationDrift mirrors the customer-facing notify.Create
// call just above with an admin-facing one -- before this, drift between
// this app's local records and the broker's own was visible only to the
// affected customer (an in-app notification), never to ops, even though
// reconcile.Run already does the actual work of detecting and (for a
// provisional-fill reversal) correcting it. Warning, not critical: the
// discrepancies this function found are typically already self-corrected
// by the time this fires (see reconcileOneOrder's reversal-trade
// comment), so this is "worth knowing about", not "drop everything".
//
// Deduped per CONNECTION, not globally, via
// internal/ratelimit.FixedWindowAllow (limit=1 per 15 minutes) -- the
// scheduled sweep and a user-triggered "Run Now" can both call Run for
// the same connection within a short window, but two DIFFERENT
// connections' drift are two different incidents and must not suppress
// each other.
func alertOnReconciliationDrift(conn models.BrokerConnection, discrepancyCount int) {
	allowed, _ := ratelimit.FixedWindowAllow(database.DB, "opsalert-reconciliation-drift-"+conn.ID.String(), 1, 15*time.Minute)
	if !allowed {
		return
	}
	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityWarning, Source: models.AlertSourceReconciliationDrift,
		Title:  "Broker reconciliation found discrepancies",
		Body:   fmt.Sprintf("Connection %s (%s): %d discrepancy(ies) found and corrected where possible -- see the Reconciliation tab.", conn.ID, conn.Broker, discrepancyCount),
		UserID: &conn.UserID,
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		zap.L().Error("reconcile: failed to raise reconciliation-drift OpsAlert", zap.String("connection_id", conn.ID.String()), zap.Error(err))
	}
}

// reconcileOneOrder does the status update AND the Trade correction for one
// order inside a single transaction, holding a row lock on the Order for its
// duration. This closes a real race: the 30-minute background sweep and a
// user-triggered "Run Now" (ReconciliationHandler.RunNow) can both call Run
// for the same connection concurrently. Before this lock existed, both could
// read the same pre-correction state, both pass reconcileTrade's idempotency
// check, and both write a reversal/adjustment Trade -- double-correcting the
// same order. Locking the Order row (not just checking-then-writing) makes
// the second transaction block until the first commits, then re-read
// up-to-date state.
func reconcileOneOrder(orderID uuid.UUID, brokerOrder broker.OrderResult) (*discrepancy, bool, error) {
	var result *discrepancy
	didUpdate := false

	err := database.DB.Transaction(func(tx *gorm.DB) error {
		var local models.Order
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", orderID).First(&local).Error; err != nil {
			return err
		}
		if brokerOrder.Status == local.Status {
			// Another transaction already applied this exact update while we
			// were waiting for the lock -- nothing left to do.
			return nil
		}

		if err := tx.Model(&models.Order{}).Where("id = ?", local.ID).Updates(map[string]any{
			"status": brokerOrder.Status,
			"reason": brokerOrder.Reason,
		}).Error; err != nil {
			return err
		}
		didUpdate = true
		local.Status = brokerOrder.Status

		d, err := reconcileTrade(tx, local, brokerOrder)
		if err != nil {
			return err
		}
		result = d
		return nil
	})

	return result, didUpdate, err
}

// reconcileTrade corrects or creates the Trade row behind a live order whose
// real outcome differs from (or was never recorded against) what was
// assumed. Runs inside reconcileOneOrder's transaction/lock -- tx, not
// database.DB, for every read and write here.
//
// engine.LiveRuntime books a Trade the moment the broker ACCEPTS an entry
// order, at the reference price the sizing used, because risk.CheckRiskBudget's
// per-automation capital tracking reads Trade rows and a live automation has
// to participate in that gate. The assumption is provisional by construction:
// acceptance is not execution. An order the exchange later rejected or
// cancelled would otherwise leave a Trade row asserting a fill that never
// happened -- inflating deployed capital, P&L, and win-rate statistics,
// permanently.
//
// A RESTING order (a limit, or a broker-side protective stop placed by
// engine/live.go to guard a live position) gets no Trade at placement at
// all -- nothing fills when a stop is placed, only when it triggers. When
// such an order is later discovered filled, there is no existing Trade to
// correct; one must be created from scratch so the exit isn't invisible to
// this app's own books forever.
//
// Corrections/creations are new rows, never edits: Trade is an append-only
// financial record (CLAUDE.md). A cancelled or rejected order gets an
// offsetting reversal trade; a fill at a different price than assumed gets
// an adjusting row for the difference; a resting order discovered filled
// gets a brand-new Trade.
func reconcileTrade(tx *gorm.DB, local models.Order, brokerOrder broker.OrderResult) (*discrepancy, error) {
	var trade models.Trade
	err := tx.Where("order_id = ?", local.ID).Order("executed_at asc").First(&trade).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("loading trade for order %s: %w", local.ID, err)
		}
		if local.Purpose == "protective_stop" && filledStatuses[strings.ToLower(brokerOrder.Status)] {
			return bookProtectiveStopFill(tx, local, brokerOrder)
		}
		return nil, nil // no trade booked for this order and nothing else to do about it
	}

	status := strings.ToLower(brokerOrder.Status)

	// A terminal non-fill status (cancelled/rejected/expired) can still
	// carry a nonzero FilledQty: broker.OrderResult reports Status and
	// FilledQty as independent fields, and a real order can execute PART
	// of its quantity before the rest is cancelled at the exchange (e.g.
	// a partial fill followed by a day-order's remainder expiring
	// unfilled). Treating every didNotFillStatuses order as a full
	// non-fill -- what this function used to do unconditionally -- would
	// reverse the real, executed portion right along with the genuinely
	// unfilled remainder, which is wrong in the opposite direction from
	// leaving it uncorrected: it erases a real fill from this account's
	// own P&L and deployed-capital tracking. See
	// reconcilePartialFillThenCancelled's own doc comment for the
	// correction this applies instead. Falls through to the ordinary
	// full-reversal path below when FilledQty is 0 or missing, which is
	// the existing, unchanged behavior for a genuine full non-fill.
	if didNotFillStatuses[status] && brokerOrder.FilledQty > 0 && brokerOrder.FilledQty < trade.Qty {
		return reconcilePartialFillThenCancelled(tx, local, trade, brokerOrder)
	}

	if didNotFillStatuses[status] {
		// Already reversed by an earlier run.
		var reversals int64
		if err := tx.Model(&models.Trade{}).
			Where("order_id = ? AND explanation::text LIKE ?", local.ID, `%"reconciliation_reversal"%`).
			Count(&reversals).Error; err != nil {
			return nil, err
		}
		if reversals > 0 {
			return nil, nil
		}

		reversalSide := "sell"
		if trade.Side == "sell" {
			reversalSide = "buy"
		}
		explanation, _ := json.Marshal(reversalExplanation{
			Source:       "reconciliation_reversal",
			Reason:       fmt.Sprintf("The broker reports this order as %q, so the provisional fill booked at submission is reversed.", brokerOrder.Status),
			BrokerStatus: brokerOrder.Status,
		})
		if err := tx.Create(&models.Trade{
			ID: uuid.New(), UserID: trade.UserID, OrderID: trade.OrderID, AutomationID: trade.AutomationID,
			Mode: trade.Mode, Symbol: trade.Symbol, Side: reversalSide, Qty: trade.Qty,
			Price: trade.Price, IntendedPrice: trade.IntendedPrice,
			PriceSource: "reconciliation_reversal", PnL: -trade.PnL,
			Explanation: string(explanation),
		}).Error; err != nil {
			return nil, fmt.Errorf("writing reversal trade: %w", err)
		}
		zap.L().Warn("reconcile: reversed a provisional trade for an order that never filled",
			zap.String("order_id", local.ID.String()), zap.String("broker_status", brokerOrder.Status))

		notify.Create(trade.UserID, "reconciliation_drift",
			fmt.Sprintf("Correction: %s %s did not fill", trade.Side, trade.Symbol),
			fmt.Sprintf("Your broker reports this order as %q. The provisional fill FlowTrade recorded when the order was accepted has been reversed, so your P&L and deployed capital are correct again.", brokerOrder.Status), "")

		return &discrepancy{
			Type: "provisional_fill_reversed", OrderID: local.ID.String(), Symbol: trade.Symbol,
			Detail: fmt.Sprintf("broker reports %q; reversed the provisional trade booked at submission", brokerOrder.Status),
		}, nil
	}

	// "Partial" is deliberately excluded from filledStatuses: more fills may
	// still arrive, and both the correction's amount (drift * filled qty)
	// and its idempotency guard depend on the fill being final. Applying it
	// on a partial and again on the eventual full fill would double-count.
	if !filledStatuses[status] {
		return nil, nil
	}
	if brokerOrder.AvgPrice <= 0 || trade.Qty <= 0 {
		return nil, nil
	}

	var adjustments int64
	if err := tx.Model(&models.Trade{}).
		Where("order_id = ? AND explanation::text LIKE ?", local.ID, `%"reconciliation_adjustment"%`).
		Count(&adjustments).Error; err != nil {
		return nil, err
	}
	if adjustments > 0 {
		// Already adjusted by an earlier run against this same terminal
		// status -- without this guard, an order that passes through
		// multiple non-terminal statuses before settling would get a new
		// adjustment on every transition, each computed against the
		// original trade.Price rather than the last-corrected one.
		return nil, nil
	}

	filledQty := brokerOrder.FilledQty
	if filledQty <= 0 {
		filledQty = trade.Qty // broker didn't report it; assume fully filled at the requested qty
	}
	drift := brokerOrder.AvgPrice - trade.Price
	if math.Abs(drift) <= 0.01 {
		return nil, nil
	}

	if err := tx.Create(&models.Trade{
		ID: uuid.New(), UserID: trade.UserID, OrderID: trade.OrderID, AutomationID: trade.AutomationID,
		Mode: trade.Mode, Symbol: trade.Symbol, Side: trade.Side, Qty: 0,
		Price: brokerOrder.AvgPrice, IntendedPrice: trade.Price,
		PriceSource: "reconciliation_adjustment",
		// Qty 0 so this doesn't move deployed capital -- only the price
		// difference is being recorded.
		PnL: -drift * filledQty,
		Explanation: fmt.Sprintf(
			`{"source":"reconciliation_adjustment","reason":"Real fill averaged Rs.%.2f against the Rs.%.2f assumed at submission.","slippage":%.4f,"filled_qty":%.4f}`,
			brokerOrder.AvgPrice, trade.Price, drift, filledQty),
	}).Error; err != nil {
		return nil, fmt.Errorf("writing fill-price adjustment trade: %w", err)
	}
	return &discrepancy{
		Type: "fill_price_adjusted", OrderID: local.ID.String(), Symbol: trade.Symbol,
		Detail: fmt.Sprintf("real fill Rs.%.2f vs Rs.%.2f assumed at submission", brokerOrder.AvgPrice, trade.Price),
	}, nil
}

// reconcilePartialFillThenCancelled handles the case reconcileTrade's own
// doc comment describes: a terminal non-fill status (cancelled/rejected/
// expired) carrying a nonzero FilledQty, meaning part of the order
// genuinely executed before the rest was cancelled at the exchange.
//
// Unlike a full non-fill (reverse the entire provisional trade) or a full
// fill (adjust price/PnL across the whole quantity), this needs BOTH,
// scaled to the split: the unfilled remainder is reversed exactly like a
// full non-fill would be, and -- if the broker's reported average price on
// the filled portion differs from what was assumed at submission -- the
// filled portion separately gets the same kind of price/PnL adjustment a
// full fill would.
//
// Idempotent the same way as both paths it combines: a distinct source tag
// ("reconciliation_partial_reversal") in the reversal row's own
// explanation, checked before writing, so a later reconciliation run
// against the same already-corrected order is a no-op rather than a
// second reversal.
func reconcilePartialFillThenCancelled(tx *gorm.DB, local models.Order, trade models.Trade, brokerOrder broker.OrderResult) (*discrepancy, error) {
	var already int64
	if err := tx.Model(&models.Trade{}).
		Where("order_id = ? AND explanation::text LIKE ?", local.ID, `%"reconciliation_partial_reversal"%`).
		Count(&already).Error; err != nil {
		return nil, err
	}
	if already > 0 {
		return nil, nil
	}

	unfilledQty := trade.Qty - brokerOrder.FilledQty
	reversalSide := "sell"
	if trade.Side == "sell" {
		reversalSide = "buy"
	}
	// The original trade's own PnL (0 for a buy; a real realized amount
	// for a sell that closed/reduced a position) attributed proportionally
	// to the unfilled share -- the filled share's own PnL, if the price
	// also drifted, is corrected separately below rather than folded in
	// here, so each correction's Explanation stays about exactly one
	// thing.
	unfilledShare := unfilledQty / trade.Qty
	explanation, _ := json.Marshal(reversalExplanation{
		Source: "reconciliation_partial_reversal",
		Reason: fmt.Sprintf("The broker reports this order as %q with only %.4f of %.4f filled -- the unfilled remainder's provisional booking is reversed.",
			brokerOrder.Status, brokerOrder.FilledQty, trade.Qty),
		BrokerStatus: brokerOrder.Status,
	})
	if err := tx.Create(&models.Trade{
		ID: uuid.New(), UserID: trade.UserID, OrderID: trade.OrderID, AutomationID: trade.AutomationID,
		Mode: trade.Mode, Symbol: trade.Symbol, Side: reversalSide, Qty: unfilledQty,
		Price: trade.Price, IntendedPrice: trade.IntendedPrice,
		PriceSource: "reconciliation_partial_reversal", PnL: -trade.PnL * unfilledShare,
		Explanation: string(explanation),
	}).Error; err != nil {
		return nil, fmt.Errorf("writing partial-fill reversal trade: %w", err)
	}
	zap.L().Warn("reconcile: reversed the unfilled remainder of a partially-filled order",
		zap.String("order_id", local.ID.String()), zap.String("broker_status", brokerOrder.Status),
		zap.Float64("filled_qty", brokerOrder.FilledQty), zap.Float64("original_qty", trade.Qty))

	notify.Create(trade.UserID, "reconciliation_drift",
		fmt.Sprintf("Correction: %s %s partially filled", trade.Side, trade.Symbol),
		fmt.Sprintf("Your broker reports this order as %q, with %.0f of %.0f shares filled before the rest was cancelled. FlowTrade has corrected your position and P&L to reflect only what actually filled.",
			brokerOrder.Status, brokerOrder.FilledQty, trade.Qty), "")

	result := &discrepancy{
		Type: "partial_fill_then_cancelled", OrderID: local.ID.String(), Symbol: trade.Symbol,
		Detail: fmt.Sprintf("broker reports %q with %.4f of %.4f filled; reversed the unfilled remainder", brokerOrder.Status, brokerOrder.FilledQty, trade.Qty),
	}

	// The filled PORTION may also have executed at a different average
	// price than assumed at submission -- same correction full fills get
	// in reconcileTrade, scaled to the filled quantity rather than the
	// full original trade.Qty.
	if brokerOrder.AvgPrice > 0 {
		drift := brokerOrder.AvgPrice - trade.Price
		if math.Abs(drift) > 0.01 {
			if err := tx.Create(&models.Trade{
				ID: uuid.New(), UserID: trade.UserID, OrderID: trade.OrderID, AutomationID: trade.AutomationID,
				Mode: trade.Mode, Symbol: trade.Symbol, Side: trade.Side, Qty: 0,
				Price: brokerOrder.AvgPrice, IntendedPrice: trade.Price,
				PriceSource: "reconciliation_adjustment",
				PnL:         -drift * brokerOrder.FilledQty,
				Explanation: fmt.Sprintf(
					`{"source":"reconciliation_adjustment","reason":"Real fill on the %.4f-share filled portion averaged Rs.%.2f against the Rs.%.2f assumed at submission.","slippage":%.4f,"filled_qty":%.4f}`,
					brokerOrder.FilledQty, brokerOrder.AvgPrice, trade.Price, drift, brokerOrder.FilledQty),
			}).Error; err != nil {
				return nil, fmt.Errorf("writing partial-fill price adjustment trade: %w", err)
			}
			result.Detail += fmt.Sprintf("; filled portion averaged Rs.%.2f vs Rs.%.2f assumed", brokerOrder.AvgPrice, trade.Price)
		}
	}

	return result, nil
}

// bookProtectiveStopFill creates the Trade a resting protective-stop order
// never got at placement, now that it's been discovered filled. PnL is
// computed against the entry order it protects (local.ProtectsOrderID) --
// if that link or its Trade is missing (shouldn't happen for a stop this
// app placed itself, but a defensively-written function doesn't assume it
// can't), the Trade is still booked at PnL 0 rather than not booked at all,
// and the gap is surfaced as a discrepancy so it's visible, not silent.
func bookProtectiveStopFill(tx *gorm.DB, local models.Order, brokerOrder broker.OrderResult) (*discrepancy, error) {
	filledQty := brokerOrder.FilledQty
	if filledQty <= 0 {
		filledQty = local.Qty
	}
	price := brokerOrder.AvgPrice
	if price <= 0 {
		return nil, nil // no usable fill price yet; wait for the next sweep
	}

	pnl := 0.0
	pnlKnown := false
	if local.ProtectsOrderID != nil {
		var entryTrade models.Trade
		if err := tx.Where("order_id = ?", *local.ProtectsOrderID).
			Order("executed_at asc").First(&entryTrade).Error; err == nil {
			pnl = (price - entryTrade.Price) * filledQty
			pnlKnown = true
		}
	}

	explanation := fmt.Sprintf(
		`{"source":"reconciliation_backfill","reason":"Protective stop filled at the broker while nothing was watching for it; booking the exit now.","pnl_known":%t}`,
		pnlKnown)

	if err := tx.Create(&models.Trade{
		ID: uuid.New(), UserID: local.UserID, OrderID: &local.ID, AutomationID: local.AutomationID,
		Mode: local.Mode, Symbol: local.Symbol, Side: local.Side, Qty: filledQty,
		Price: price, IntendedPrice: price, PriceSource: "reconciliation_backfill",
		PnL: pnl, Explanation: explanation,
	}).Error; err != nil {
		return nil, fmt.Errorf("writing protective-stop fill trade: %w", err)
	}

	zap.L().Warn("reconcile: booked a protective stop's fill that this app never had a chance to react to",
		zap.String("order_id", local.ID.String()), zap.String("symbol", local.Symbol), zap.Bool("pnl_known", pnlKnown))

	notify.Create(local.UserID, "reconciliation_drift",
		fmt.Sprintf("Protective stop filled: %s %s", local.Side, local.Symbol),
		"Your broker-side protective stop triggered and filled. FlowTrade has recorded the exit -- check Trades for the final price.", "")

	detail := fmt.Sprintf("protective stop filled at Rs.%.2f, qty %.4f, booked as a new trade", price, filledQty)
	if !pnlKnown {
		detail += " (PnL could not be linked back to its entry trade)"
	}
	return &discrepancy{
		Type: "protective_stop_filled", OrderID: local.ID.String(), Symbol: local.Symbol,
		Detail: detail,
	}, nil
}

// trackedSymbols returns every symbol this app has ever placed a filled/
// submitted order for through this connection -- the baseline
// "untracked_position" compares broker-reported holdings against.
func trackedSymbols(connectionID uuid.UUID) (map[string]bool, error) {
	if database.DB == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	var symbols []string
	if err := database.DB.Model(&models.Order{}).
		Where("broker_connection_id = ?", connectionID).
		Distinct().Pluck("symbol", &symbols).Error; err != nil {
		return nil, err
	}

	out := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		out[s] = true
	}
	return out, nil
}
