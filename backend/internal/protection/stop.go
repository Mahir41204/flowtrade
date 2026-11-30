// Package protection manages broker-side protective stops for live entries.
package protection

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OrderPlacer is the narrow broker capability needed to place a stop.
type OrderPlacer interface {
	PlaceOrder(context.Context, broker.Session, broker.OrderRequest) (broker.OrderResult, error)
}

type StopBroker interface {
	OrderPlacer
	ModifyOrder(context.Context, broker.Session, string, broker.OrderRequest) (broker.OrderResult, error)
	OrderBook(context.Context, broker.Session) ([]broker.OrderResult, error)
}

// Ensure creates one protective stop for a confirmed entry fill. The local
// intent is persisted before contacting the broker so concurrent/restarted
// reconciliation cannot blindly submit a duplicate after an uncertain
// acknowledgement. An unresolved intent is an explicit error requiring
// order-book/manual resolution; it is never retried automatically.
func Ensure(ctx context.Context, placer StopBroker, session broker.Session, conn models.BrokerConnection,
	entry models.Order, filledQty float64) (models.Order, bool, error) {
	if database.DB == nil {
		return models.Order{}, false, fmt.Errorf("protective stop: database unavailable")
	}
	if entry.ID == uuid.Nil || entry.AutomationID == nil || entry.BrokerOrderID == "" || entry.Side != "buy" || entry.Mode != "live" {
		return models.Order{}, false, fmt.Errorf("protective stop: entry identity is incomplete")
	}
	if entry.StopPrice == nil || *entry.StopPrice <= 0 || math.IsNaN(*entry.StopPrice) || math.IsInf(*entry.StopPrice, 0) {
		return models.Order{}, false, fmt.Errorf("protective stop: entry has no valid stop price")
	}
	if filledQty <= 0 || math.IsNaN(filledQty) || math.IsInf(filledQty, 0) || filledQty > entry.Qty {
		return models.Order{}, false, fmt.Errorf("protective stop: broker fill quantity %.4f is invalid for submitted quantity %.4f", filledQty, entry.Qty)
	}
	if placer == nil {
		return models.Order{}, false, fmt.Errorf("protective stop: broker does not support order placement")
	}

	var existing models.Order
	err := database.DB.Where("protects_order_id = ? AND purpose = ?", entry.ID, "protective_stop").First(&existing).Error
	if err == nil {
		if existing.Status == "protection_submission_unknown" || existing.Status == "protection_submitting" || existing.BrokerOrderID == "" {
			return existing, false, fmt.Errorf("protective stop submission for entry %s is unresolved; refusing to send a duplicate", entry.ID)
		}
		if existing.Status == "protection_resize_preflight" {
			return resizeStop(ctx, placer, session, existing, filledQty)
		}
		if isResizePending(existing.Status) {
			return resolvePendingResize(ctx, placer, session, existing, filledQty)
		}
		if math.Abs(existing.Qty-filledQty) > 1e-8 {
			return resizeStop(ctx, placer, session, existing, filledQty)
		}
		return existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return models.Order{}, false, fmt.Errorf("protective stop: load existing stop: %w", err)
	}

	key := "protective-stop-entry-" + entry.ID.String()
	entryID := entry.ID
	stop := models.Order{
		ID: uuid.New(), UserID: entry.UserID, AutomationID: entry.AutomationID, Mode: "live",
		Symbol: entry.Symbol, Side: "sell", OrderType: "stop", Qty: filledQty,
		StopPrice: entry.StopPrice, AlgoID: entry.AlgoID, Status: "protection_submitting",
		BrokerConnectionID: &conn.ID, IdempotencyKey: key, Purpose: "protective_stop", ProtectsOrderID: &entryID,
	}
	created := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&stop)
	if created.Error != nil {
		return models.Order{}, false, fmt.Errorf("protective stop: persist submission intent: %w", created.Error)
	}
	if created.RowsAffected == 0 {
		// A concurrent caller owns the single attempt. Do not race it to the
		// broker even if its outcome hasn't been written locally yet.
		return models.Order{}, false, fmt.Errorf("protective stop submission for entry %s is already in progress or unresolved", entry.ID)
	}

	result, err := placer.PlaceOrder(ctx, session, broker.OrderRequest{
		Symbol: marketdata.ResolveFeedSymbol(entry.Symbol), Side: "sell", Qty: filledQty,
		OrderType: "stop", TriggerPrice: *entry.StopPrice, Product: "DELIVERY", AlgoID: entry.AlgoID,
	})
	broker.RecordOrderPlaced(conn.Broker, err == nil)
	if err != nil {
		stop.Status = "protection_submission_unknown"
		stop.Reason = err.Error()
		if saveErr := database.DB.Save(&stop).Error; saveErr != nil {
			return stop, true, fmt.Errorf("protective stop outcome uncertain and local intent update failed: %v (broker error: %w)", saveErr, err)
		}
		return stop, true, fmt.Errorf("protective stop submission outcome is uncertain for entry %s: %w", entry.ID, err)
	}
	if result.BrokerOrderID == "" {
		stop.Status = "protection_submission_unknown"
		stop.Reason = "broker accepted stop request without returning an order ID"
		if saveErr := database.DB.Save(&stop).Error; saveErr != nil {
			return stop, true, fmt.Errorf("protective stop response omitted ID and local intent update failed: %v", saveErr)
		}
		return stop, true, fmt.Errorf("protective stop response omitted broker order ID for entry %s", entry.ID)
	}
	stop.BrokerOrderID = result.BrokerOrderID
	stop.Status = result.Status
	stop.Reason = result.Reason
	if err := database.DB.Save(&stop).Error; err != nil {
		return stop, true, fmt.Errorf("protective stop accepted by broker but local result could not be saved: %w", err)
	}
	return stop, true, nil
}

func isResizePending(status string) bool {
	switch status {
	case "protection_resize_preflight", "protection_resize_submitting", "protection_resize_pending", "protection_resize_unknown":
		return true
	default:
		return false
	}
}

func isModifiableStopStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "sent", "confirm", "partial", "open", "trigger pending":
		return true
	default:
		return false
	}
}

func findBrokerOrder(orders []broker.OrderResult, id string) (broker.OrderResult, bool) {
	for _, order := range orders {
		if order.BrokerOrderID == id {
			return order, true
		}
	}
	return broker.OrderResult{}, false
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func resolvePendingResize(ctx context.Context, b StopBroker, session broker.Session, stop models.Order, filledQty float64) (models.Order, bool, error) {
	orders, err := b.OrderBook(ctx, session)
	if err != nil {
		return stop, false, fmt.Errorf("protective stop resize for %s is unresolved; read broker order book: %w", stop.ID, err)
	}
	current, ok := findBrokerOrder(orders, stop.BrokerOrderID)
	if !ok {
		return stop, false, fmt.Errorf("protective stop resize for %s is unresolved; broker order %s is missing", stop.ID, stop.BrokerOrderID)
	}
	if !isModifiableStopStatus(current.Status) || current.OrderQty <= 0 || !finite(current.OrderQty) ||
		math.Abs(current.OrderQty-stop.Qty) > 1e-8 || !finite(current.FilledQty) || current.FilledQty < 0 || current.FilledQty > stop.Qty {
		return stop, false, fmt.Errorf("protective stop resize for %s is unresolved; broker reports status %q, quantity %.4f and filled quantity %.4f, expected a resting order for %.4f", stop.ID, current.Status, current.OrderQty, current.FilledQty, stop.Qty)
	}
	if math.Abs(stop.Qty-filledQty) > 1e-8 {
		// The broker confirmed the prior target, but the entry accumulated
		// another fill before this read. Keep the resize gate active and
		// immediately request the newer cumulative quantity.
		return resizeStop(ctx, b, session, stop, filledQty)
	}
	stop.Status = current.Status
	stop.Reason = ""
	if err := database.DB.Save(&stop).Error; err != nil {
		return stop, false, fmt.Errorf("protective stop resize was confirmed at broker but local status update failed: %w", err)
	}
	return stop, false, nil
}

func resizeStop(ctx context.Context, b StopBroker, session broker.Session, stop models.Order, filledQty float64) (models.Order, bool, error) {
	if filledQty <= 0 || math.IsNaN(filledQty) || math.IsInf(filledQty, 0) {
		return stop, false, fmt.Errorf("protective stop resize quantity %.4f is invalid", filledQty)
	}
	if stop.StopPrice == nil || *stop.StopPrice <= 0 || math.IsNaN(*stop.StopPrice) || math.IsInf(*stop.StopPrice, 0) {
		return stop, false, fmt.Errorf("protective stop %s has no valid trigger price for resize", stop.ID)
	}
	stop.Status = "protection_resize_preflight"
	stop.Reason = fmt.Sprintf("checking broker order before resize from %.4f to %.4f", stop.Qty, filledQty)
	if err := database.DB.Save(&stop).Error; err != nil {
		return stop, false, fmt.Errorf("protective stop resize preflight could not be persisted; no broker modification was sent: %w", err)
	}
	orders, err := b.OrderBook(ctx, session)
	if err != nil {
		return stop, false, fmt.Errorf("protective stop %s: read order book before resize: %w", stop.ID, err)
	}
	current, ok := findBrokerOrder(orders, stop.BrokerOrderID)
	if !ok {
		return stop, false, fmt.Errorf("protective stop %s: broker order %s is missing; refusing to place a replacement", stop.ID, stop.BrokerOrderID)
	}
	if !isModifiableStopStatus(current.Status) || current.OrderQty <= 0 || !finite(current.OrderQty) ||
		math.Abs(current.OrderQty-stop.Qty) > 1e-8 || !finite(current.FilledQty) || current.FilledQty < 0 || current.FilledQty > filledQty {
		return stop, false, fmt.Errorf("protective stop %s is not safely modifiable: broker status %q, quantity %.4f, filled %.4f; local quantity %.4f, confirmed entry fill %.4f", stop.ID, current.Status, current.OrderQty, current.FilledQty, stop.Qty, filledQty)
	}
	if filledQty <= current.FilledQty {
		return stop, false, fmt.Errorf("protective stop %s has already filled %.4f of %.4f confirmed entry shares; manual position reconciliation is required", stop.ID, current.FilledQty, filledQty)
	}

	oldQty := stop.Qty
	stop.Qty = filledQty
	stop.Status = "protection_resize_submitting"
	stop.Reason = fmt.Sprintf("requested resize from %.4f to %.4f", oldQty, filledQty)
	if err := database.DB.Save(&stop).Error; err != nil {
		return stop, false, fmt.Errorf("protective stop resize intent could not be persisted; no broker modification was sent: %w", err)
	}

	result, err := b.ModifyOrder(ctx, session, stop.BrokerOrderID, broker.OrderRequest{
		Symbol: marketdata.ResolveFeedSymbol(stop.Symbol), Side: "sell", Qty: filledQty,
		OrderType: "stop", TriggerPrice: *stop.StopPrice, Product: "DELIVERY", AlgoID: stop.AlgoID,
	})
	if err != nil {
		stop.Status = "protection_resize_unknown"
		stop.Reason = err.Error()
		if saveErr := database.DB.Save(&stop).Error; saveErr != nil {
			return stop, false, fmt.Errorf("protective stop resize outcome is uncertain and local update failed: %v (broker error: %w)", saveErr, err)
		}
		return stop, false, fmt.Errorf("protective stop resize outcome is uncertain for order %s: %w", stop.BrokerOrderID, err)
	}
	if result.BrokerOrderID == "" {
		stop.Status = "protection_resize_unknown"
		stop.Reason = "broker modify response omitted order ID"
		if saveErr := database.DB.Save(&stop).Error; saveErr != nil {
			return stop, false, fmt.Errorf("protective stop modify response omitted ID and local update failed: %v", saveErr)
		}
		return stop, false, fmt.Errorf("protective stop modify response omitted order ID for %s", stop.ID)
	}
	stop.BrokerOrderID = result.BrokerOrderID
	stop.Status = "protection_resize_pending"
	stop.Reason = "broker accepted resize; awaiting order-book quantity confirmation"
	if err := database.DB.Save(&stop).Error; err != nil {
		return stop, false, fmt.Errorf("broker accepted protective stop resize but local result could not be saved: %w", err)
	}
	confirmed, _, err := resolvePendingResize(ctx, b, session, stop, filledQty)
	return confirmed, true, err
}
