package handlers

import (
	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// (imports above are shared with the resting-order cancel path below)

type OrderHandler struct{}

func (h *OrderHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	query := database.DB.Where("user_id = ?", userID)
	if mode := c.Query("mode"); mode != "" {
		query = query.Where("mode = ?", mode)
	}
	if symbol := c.Query("symbol"); symbol != "" {
		query = query.Where("symbol = ?", strings.ToUpper(symbol))
	}
	if c.Query("open") == "true" {
		// Anything still working: a real broker order that hasn't reached a
		// terminal state, OR a resting simulated limit/stop awaiting its
		// trigger. The live-only clause predated resting paper orders, so the
		// Manual Trade page's "Open orders" panel could never show one --
		// a user's own pending limit order was invisible on the page that
		// placed it.
		query = query.Where(
			"(mode = 'live' AND broker_order_id <> '' AND lower(status) NOT IN ?) OR (broker_order_id = '' AND status = 'pending')",
			terminalStatuses)
	}

	limit := 200
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 500 {
			limit = parsed
		}
	}

	var orders []models.Order
	if err := query.Order("created_at desc").Limit(limit).Find(&orders).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch orders"})
		return
	}

	c.JSON(http.StatusOK, orders)
}

// terminalStatuses are MO order-book states past which modify/cancel no
// longer applies. Status is "the broker's own vocabulary" (see
// broker.OrderResult's doc comment) and isn't fully documented -- this list
// is deliberately conservative (block the ones we're confident are
// terminal) rather than exhaustive; anything not on it is treated as still
// resting, and a genuinely-terminal order MO doesn't recognize this way
// simply surfaces its own rejection when the modify/cancel call is tried,
// same as every other under-specified MO response shape in this codebase.
var terminalStatuses = []string{"rejected", "cancelled", "canceled", "filled", "complete", "completed", "executed", "expired"}

// CancelPaperOrder cancels a RESTING paper/live-sim order -- a limit or stop
// that hasn't been triggered yet (see engine.workRestingOrders).
//
// Separate from CancelOrder below, which talks to a broker: these orders have
// no broker counterpart to call, they just stop being worked. Before resting
// orders existed there was nothing on the simulated side to cancel, because
// every paper order filled the instant it was placed regardless of its type.
func (h *OrderHandler) CancelPaperOrder(c *gin.Context, userID uuid.UUID, order models.Order) {
	res := database.DB.Model(&models.Order{}).
		Where("id = ? AND user_id = ? AND status = ?", order.ID, userID, "pending").
		Updates(map[string]any{"status": "cancelled", "reason": "Cancelled by user"})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to cancel order"})
		return
	}
	if res.RowsAffected == 0 {
		// It filled or expired between the page loading and this request.
		c.JSON(http.StatusConflict, gin.H{"error": "this order is no longer resting -- reload to see its current state"})
		return
	}

	order.Status = "cancelled"
	order.Reason = "Cancelled by user"
	notify.Create(userID, "order_cancelled",
		fmt.Sprintf("Order cancelled: %s %.0f %s", order.Side, order.Qty, order.Symbol), "", "")
	c.JSON(http.StatusOK, order)
}

func isTerminalStatus(status string) bool {
	s := strings.ToLower(status)
	for _, t := range terminalStatuses {
		if s == t {
			return true
		}
	}
	return false
}

// loadModifiableOrder is the shared precondition for both ModifyOrder and
// CancelOrder: only a real broker order (mode "live", has a
// BrokerOrderID -- paper/live-sim orders fill instantly and have nothing
// resting to change) that isn't already in a terminal state can be acted
// on. Also resolves the broker session, since both callers need one next.
func loadModifiableOrder(c *gin.Context, userID uuid.UUID, id string) (models.Order, models.BrokerConnection, broker.Broker, broker.Session, bool) {
	var order models.Order
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&order).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "order not found"})
		return models.Order{}, models.BrokerConnection{}, nil, broker.Session{}, false
	}
	if order.Mode != "live" || order.BrokerConnectionID == nil || order.BrokerOrderID == "" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "only a real broker order can be modified or cancelled -- paper/live-sim orders fill instantly and have nothing resting"})
		return models.Order{}, models.BrokerConnection{}, nil, broker.Session{}, false
	}
	if isTerminalStatus(order.Status) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": fmt.Sprintf("order is %q and can no longer be changed", order.Status)})
		return models.Order{}, models.BrokerConnection{}, nil, broker.Session{}, false
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", *order.BrokerConnectionID, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return models.Order{}, models.BrokerConnection{}, nil, broker.Session{}, false
	}
	b, ok := broker.Get(conn.Broker)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return models.Order{}, models.BrokerConnection{}, nil, broker.Session{}, false
	}
	session, err := resolveSession(c, conn)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return models.Order{}, models.BrokerConnection{}, nil, broker.Session{}, false
	}

	return order, conn, b, session, true
}

type ModifyOrderRequest struct {
	// All optional -- an omitted field keeps the order's current value.
	// The typical case this exists for: qty changed because a separate
	// order changed the position this stop protects, price/trigger
	// unchanged.
	Qty        *float64 `json:"qty"`
	StopPrice  *float64 `json:"stop_price"`
	LimitPrice *float64 `json:"limit_price"`
}

// ModifyOrder changes a still-resting real broker order's quantity and/or
// price -- e.g. a sell-stop placed for 1 share needs to cover 2 once a
// separate buy-stop filled and grew the position it protects, without
// placing a second, redundant stop order.
func (h *OrderHandler) ModifyOrder(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	var req ModifyOrderRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Qty == nil && req.StopPrice == nil && req.LimitPrice == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "nothing to modify -- set qty, stop_price, and/or limit_price"})
		return
	}

	order, conn, b, session, ok := loadModifiableOrder(c, userID, id)
	if !ok {
		return
	}

	newQty := order.Qty
	if req.Qty != nil {
		if *req.Qty <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "qty must be greater than zero"})
			return
		}
		newQty = *req.Qty
	}
	newStopPrice := order.StopPrice
	if req.StopPrice != nil {
		newStopPrice = req.StopPrice
	}
	newLimitPrice := order.LimitPrice
	if req.LimitPrice != nil {
		newLimitPrice = req.LimitPrice
	}
	if order.OrderType == "stop" && (newStopPrice == nil || *newStopPrice <= 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a stop order needs a stop price"})
		return
	}

	// A modified qty/price is itself a candidate order and must clear the
	// same Risk Engine gate a brand-new one would -- CLAUDE.md's "every
	// candidate order passes through the Risk Engine before it can reach a
	// broker" makes no exception for changing one already resting. Without
	// this, a 1-share stop could be PATCHed to any size at any price with
	// only the ">0" check above, bypassing the kill switch, the
	// exposure/correlation caps, and the whole-share rule in one step.
	// Mirrors placeViaBroker's pattern: broker-reported state, not the local
	// paper book, since that's what this change will actually consume.
	livePortfolio, livePositions, err := brokerRiskState(c, b, conn)
	if err != nil {
		zap.L().Warn("order: broker risk state read failed for modify", zap.String("broker", conn.Broker), zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{"error": "Couldn't read your account from " + brokerDisplayNames[conn.Broker] + " to risk-check this change"})
		return
	}

	refPrice, hasPrice := 0.0, false
	switch {
	case newLimitPrice != nil:
		refPrice, hasPrice = *newLimitPrice, true
	case newStopPrice != nil:
		refPrice, hasPrice = *newStopPrice, true
	default:
		refPrice, hasPrice = executionPrice(order.Symbol)
	}
	if !hasPrice {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "No real market price for " + order.Symbol + " right now, so this change can't be risk-checked"})
		return
	}

	riskSettings, err := loadRiskSettingsFor(userID)
	if err != nil {
		zap.L().Error("order: risk settings unavailable; rejecting modify", zap.String("user_id", userID.String()), zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Risk settings are temporarily unavailable; the order was not modified"})
		return
	}
	decision := risk.ValidateManual(risk.ManualRequest{
		UserID: userID, Mode: "live",
		RiskSettings:     riskSettings,
		Portfolio:        livePortfolio,
		CurrentPositions: livePositions,
		UniverseCandles:  candlesForRiskCheck(order.Symbol, livePositions),
		Symbol:           order.Symbol, Side: order.Side, Qty: newQty, Price: refPrice,
	}, marketdata.NSESymbols)
	if !decision.Approved {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": decision.Reason})
		return
	}

	orderReq := broker.OrderRequest{
		Symbol: order.Symbol, Side: order.Side, Qty: newQty, OrderType: order.OrderType,
		Product: "DELIVERY", AlgoID: order.AlgoID,
	}
	if newLimitPrice != nil {
		orderReq.Price = *newLimitPrice
	}
	if newStopPrice != nil {
		orderReq.TriggerPrice = *newStopPrice
	}

	result, err := b.ModifyOrder(c.Request.Context(), session, order.BrokerOrderID, orderReq)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": brokerErrorMessage(conn, err)})
		return
	}

	// Updated in place, not a new row: this is still the SAME resting
	// order at the broker (same underlying intent, not a new financial
	// fact) -- reconcile.go already updates Order.Status the same way when
	// the broker's own order book disagrees with what's stored locally.
	order.Qty = newQty
	order.StopPrice = newStopPrice
	order.LimitPrice = newLimitPrice
	order.BrokerOrderID = result.BrokerOrderID
	order.Status = result.Status
	order.Reason = ""
	order.RiskEval = riskEvalJSON(&decision)
	if err := database.DB.Save(&order).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "modified at the broker but failed to save locally -- check Reconciliation"})
		return
	}

	notify.Create(userID, "order_modified",
		fmt.Sprintf("Order updated: %s %s", order.Side, order.Symbol),
		fmt.Sprintf("Now %.2f qty -- broker order %s", newQty, order.BrokerOrderID), "")

	c.JSON(http.StatusOK, order)
}

// CancelOrder cancels a still-resting real broker order.
func (h *OrderHandler) CancelOrder(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	// A resting simulated order is cancelled locally -- there's no broker to
	// call. Checked before loadModifiableOrder, which requires a broker order
	// and would otherwise reject these outright.
	var candidate models.Order
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&candidate).Error; err == nil &&
		candidate.BrokerOrderID == "" && candidate.Status == "pending" {
		h.CancelPaperOrder(c, userID, candidate)
		return
	}

	order, conn, b, session, ok := loadModifiableOrder(c, userID, id)
	if !ok {
		return
	}

	if err := b.CancelOrder(c.Request.Context(), session, order.BrokerOrderID); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": brokerErrorMessage(conn, err)})
		return
	}

	order.Status = "cancelled"
	order.Reason = "Cancelled by user"
	if err := database.DB.Save(&order).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "cancelled at the broker but failed to save locally -- check Reconciliation"})
		return
	}

	notify.Create(userID, "order_cancelled",
		fmt.Sprintf("Order cancelled: %s %s", order.Side, order.Symbol), "", "")

	c.JSON(http.StatusOK, order)
}
