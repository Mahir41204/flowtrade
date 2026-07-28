package engine

import (
	"fmt"
	"ruleforge/internal/database"
	"ruleforge/internal/ledger"
	"ruleforge/internal/marketfeed"
	"ruleforge/internal/models"
	"ruleforge/internal/notify"
	"ruleforge/internal/risk"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ---------------------------------------------------------------------------
// RESTING PAPER ORDERS
// ---------------------------------------------------------------------------
// The paper venue accepts market, limit and stop orders, and until now
// honoured only the first: a limit or stop order was stored with its price
// and then filled immediately at the prevailing market price anyway. A paper
// limit-buy at Rs.900 with the market at Rs.1,050 filled at Rs.1,050 -- the
// precise opposite of what the order type means -- with no warning anywhere
// in the UI, which offered all three types as equals.
//
// This is the other half of the fix (see handlers.restingOrder for the
// decision to rest rather than fill): a worker that checks every unfilled
// paper order against the current price each tick and executes the ones whose
// trigger has been reached. Day-order semantics, matching NSE: anything still
// unfilled at the close expires.
// ---------------------------------------------------------------------------

// EndOfTradingDay is the expiry stamped on a resting DAY order: 15:30 IST on
// the order's own trading day.
func EndOfTradingDay(t time.Time) time.Time {
	local := t.In(marketfeed.IST)
	return time.Date(local.Year(), local.Month(), local.Day(), 15, 30, 0, 0, marketfeed.IST)
}

// workRestingOrders fills or expires every pending paper order.
//
// Runs on every tick regardless of the market gate, because expiry has to
// happen after the close (that's what expiry means) -- but only FILLS while
// the session is open, since a trigger can't be reached by a price that isn't
// moving.
func (s *SimulationRuntime) workRestingOrders(priceOf func(string) float64, now time.Time) {
	var resting []models.Order
	if err := database.DB.
		Where("status = ? AND mode IN ? AND broker_order_id = ''",
			"pending", []string{"paper", "live_sim"}).
		Order("created_at asc").Limit(500).Find(&resting).Error; err != nil {
		s.logger.Error("failed to load resting orders", zap.Error(err))
		return
	}
	if len(resting) == 0 {
		return
	}

	marketOpen, _ := risk.IsMarketOpen(now)

	for _, order := range resting {
		if order.ExpiresAt != nil && now.After(*order.ExpiresAt) {
			expireOrder(order)
			continue
		}
		if !marketOpen {
			continue
		}

		price := priceOf(order.Symbol)
		if price <= 0 {
			continue // no real price this tick; leave it resting
		}
		if !triggered(order, price) {
			continue
		}
		s.fillResting(order, price, priceOf, now)
	}
}

// triggered reports whether the market has reached this order's price.
func triggered(order models.Order, price float64) bool {
	switch order.OrderType {
	case "limit":
		if order.LimitPrice == nil {
			return false
		}
		if order.Side == "buy" {
			return price <= *order.LimitPrice
		}
		return price >= *order.LimitPrice
	case "stop":
		if order.StopPrice == nil {
			return false
		}
		if order.Side == "buy" {
			return price >= *order.StopPrice
		}
		return price <= *order.StopPrice
	default:
		// A market order should never be resting; fill it on sight rather
		// than leaving it stuck forever.
		return true
	}
}

// executionPriceFor is what a triggered order actually fills at.
//
// A limit order fills at its limit or better; modelled here as exactly the
// limit, which is the conservative assumption (never claims price
// improvement the simulation can't evidence). A triggered stop becomes a
// market order and fills at the market -- the same "stops are not guaranteed
// at their trigger" behaviour a real exchange has.
func executionPriceFor(order models.Order, price float64) float64 {
	if order.OrderType == "limit" && order.LimitPrice != nil {
		return *order.LimitPrice
	}
	return price
}

func (s *SimulationRuntime) fillResting(order models.Order, price float64, priceOf func(string) float64, now time.Time) {
	execPrice := executionPriceFor(order, price)

	fill, err := ledger.ApplyFill(ledger.Fill{
		UserID: order.UserID, Mode: order.Mode, Symbol: order.Symbol,
		Side: order.Side, Qty: order.Qty, Price: execPrice, PriceOf: priceOf,
	})
	if err != nil {
		// Cash spent elsewhere, or the position sold from under it, between
		// the order being placed and its trigger being reached. Reject rather
		// than leave it resting: the condition won't resolve on its own, and a
		// silently stuck order is exactly what the order book should not show.
		database.DB.Model(&models.Order{}).Where("id = ? AND status = ?", order.ID, "pending").
			Updates(map[string]any{"status": "rejected", "reason": err.Error()})
		notify.Create(order.UserID, "trade_rejected",
			fmt.Sprintf("Resting order could not fill: %s %s", order.Side, order.Symbol), err.Error(), "")
		return
	}

	// Guarded on status: if two ticks somehow raced this order, only the one
	// that flips it out of "pending" proceeds.
	res := database.DB.Model(&models.Order{}).Where("id = ? AND status = ?", order.ID, "pending").
		Updates(map[string]any{
			"status": "filled",
			"reason": fmt.Sprintf("Triggered at Rs.%.2f", price),
		})
	if res.RowsAffected == 0 {
		return
	}

	database.DB.Create(&models.Trade{
		ID: uuid.New(), UserID: order.UserID, OrderID: &order.ID, Mode: order.Mode,
		Symbol: order.Symbol, Side: order.Side, Qty: order.Qty,
		Price: execPrice, IntendedPrice: price, PriceSource: PriceSourceStoredBar,
		PnL:         fill.RealizedPnL,
		Explanation: `{"source":"manual","reason":"Resting order triggered"}`,
	})

	verb := "Bought"
	if order.Side == "sell" {
		verb = "Sold"
	}
	notify.Create(order.UserID, "trade_executed",
		fmt.Sprintf("%s %.0f %s @ Rs.%.2f (%s order triggered)", verb, order.Qty, order.Symbol, execPrice, order.OrderType),
		fmt.Sprintf("Your resting %s order was triggered at Rs.%.2f.", order.OrderType, price), "")

	s.logger.Info("resting order filled",
		zap.String("order_id", order.ID.String()), zap.String("symbol", order.Symbol),
		zap.String("type", order.OrderType), zap.Float64("price", execPrice))
}

func expireOrder(order models.Order) {
	res := database.DB.Model(&models.Order{}).Where("id = ? AND status = ?", order.ID, "pending").
		Updates(map[string]any{
			"status": "expired",
			"reason": "Day order expired unfilled at the market close",
		})
	if res.RowsAffected == 0 {
		return
	}
	notify.Create(order.UserID, "order_expired",
		fmt.Sprintf("Order expired: %s %.0f %s", order.Side, order.Qty, order.Symbol),
		"Your resting order wasn't triggered before the close and has expired. Place it again if you still want it.", "")
}
