// Package protection manages broker-side protective stops for live entries.
package protection

import (
	"context"
	"errors"
	"fmt"
	"math"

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

// Ensure creates one protective stop for a confirmed entry fill. The local
// intent is persisted before contacting the broker so concurrent/restarted
// reconciliation cannot blindly submit a duplicate after an uncertain
// acknowledgement. An unresolved intent is an explicit error requiring
// order-book/manual resolution; it is never retried automatically.
func Ensure(ctx context.Context, placer OrderPlacer, session broker.Session, conn models.BrokerConnection,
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
		if math.Abs(existing.Qty-filledQty) > 1e-8 {
			return existing, false, fmt.Errorf("protective stop %s covers %.4f shares, current confirmed entry fill is %.4f; automatic resize requires broker verification", existing.ID, existing.Qty, filledQty)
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
