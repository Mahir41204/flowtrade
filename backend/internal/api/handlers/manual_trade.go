package handlers

import (
	"errors"
	"net/http"
	"ruleforge/internal/broker"
	"ruleforge/internal/database"
	"ruleforge/internal/marketdata"
	"ruleforge/internal/marketfeed"
	"ruleforge/internal/models"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// currentPrice returns the price a manual paper order should fill at: the
// most recent real close (see internal/marketfeed), falling back to the
// synthetic series only when nothing real has been collected yet for the
// symbol. Mirrors engine.referencePrice -- this is the same fill-price
// problem as the automated engine's, just on the manual-order path.
func currentPrice(symbol string, now time.Time) float64 {
	if bars, err := marketfeed.LoadBars(symbol, "1day", 1); err == nil && len(bars) > 0 {
		if close := bars[len(bars)-1].Close; close > 0 {
			return close
		}
	}
	return marketdata.PriceAtAny(symbol, now.UnixMilli())
}

// ManualTradeHandler handles user-initiated (not automation-driven) orders
// placed from the "Manual trade" screen. By default it executes at market
// price against the user's paper portfolio, same as this codebase's
// existing "simulated broker" behavior. If BrokerConnectionID is supplied,
// the order routes through that connection's real broker.Broker adapter
// instead (see placeViaBroker below) -- a genuinely different code path,
// not a variation on the paper fill: real orders never touch the paper
// Portfolio/Position/Trade tables, since that ledger's balances would
// otherwise be corrupted by real cash movements it never priced in.
type ManualTradeHandler struct{}

func NewManualTradeHandler() *ManualTradeHandler { return &ManualTradeHandler{} }

type PlaceManualTradeRequest struct {
	Symbol             string   `json:"symbol" binding:"required"`
	Side               string   `json:"side" binding:"required,oneof=buy sell"`
	Qty                float64  `json:"qty" binding:"required,gt=0"`
	OrderType          string   `json:"order_type" binding:"required,oneof=market limit stop"`
	LimitPrice         *float64 `json:"limit_price"`
	BrokerConnectionID *string  `json:"broker_connection_id"`
}

func (h *ManualTradeHandler) Place(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req PlaceManualTradeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if _, ok := marketdata.SymbolMap[req.Symbol]; !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol"})
		return
	}

	if req.BrokerConnectionID != nil && *req.BrokerConnectionID != "" {
		placeViaBroker(c, userID, req)
		return
	}

	now := time.Now()
	price := currentPrice(req.Symbol, now)
	if price <= 0 {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "no market price available for this symbol"})
		return
	}

	var portfolio models.Portfolio
	if err := database.DB.Where("user_id = ? AND mode = ?", userID, "paper").First(&portfolio).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "paper portfolio not found"})
		return
	}

	var pos models.Position
	hasPosition := database.DB.Where("portfolio_id = ? AND symbol = ?", portfolio.ID, req.Symbol).First(&pos).Error == nil

	order := models.Order{
		ID:         uuid.New(),
		UserID:     userID,
		Mode:       "paper",
		Symbol:     req.Symbol,
		Side:       req.Side,
		OrderType:  req.OrderType,
		Qty:        req.Qty,
		LimitPrice: req.LimitPrice,
		Status:     "pending",
		// RiskEval is a jsonb column with no DB default -- Go's zero-value
		// empty string isn't valid JSON, so Create() 500s with "invalid
		// input syntax for type json" if this is left unset. No risk
		// evaluation runs on a manual order, hence the empty object rather
		// than an actual decision payload (contrast engine.go, which always
		// marshals a real risk.Decision here).
		RiskEval: "{}",
	}

	if req.Side == "sell" && (!hasPosition || pos.Qty < req.Qty) {
		order.Status = "rejected"
		order.Reason = "insufficient position to sell"
		database.DB.Create(&order)
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": order.Reason, "order": order})
		return
	}

	if req.Side == "buy" {
		cost := req.Qty * price
		if cost > portfolio.Cash {
			order.Status = "rejected"
			order.Reason = "insufficient cash"
			database.DB.Create(&order)
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": order.Reason, "order": order})
			return
		}
	}

	order.Status = "filled"
	if err := database.DB.Create(&order).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create order"})
		return
	}

	var pnl float64
	if req.Side == "buy" {
		if hasPosition {
			newQty := pos.Qty + req.Qty
			newAvg := (pos.Qty*pos.AvgCost + req.Qty*price) / newQty
			pos.Qty, pos.AvgCost = newQty, newAvg
			database.DB.Save(&pos)
		} else {
			pos = models.Position{
				ID: uuid.New(), PortfolioID: portfolio.ID, UserID: userID,
				Symbol: req.Symbol, Qty: req.Qty, AvgCost: price,
			}
			database.DB.Create(&pos)
		}
		portfolio.Cash -= req.Qty * price
		portfolio.EquityValue += req.Qty * price
	} else {
		pnl = (price - pos.AvgCost) * req.Qty
		newQty := pos.Qty - req.Qty
		if newQty <= 0.0001 {
			database.DB.Delete(&pos)
		} else {
			pos.Qty = newQty
			database.DB.Save(&pos)
		}
		portfolio.Cash += req.Qty * price
		if portfolio.EquityValue-req.Qty*pos.AvgCost > 0 {
			portfolio.EquityValue -= req.Qty * pos.AvgCost
		} else {
			portfolio.EquityValue = 0
		}
	}
	database.DB.Save(&portfolio)

	trade := models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "paper",
		Symbol: req.Symbol, Side: req.Side, Qty: req.Qty, Price: price, PnL: pnl,
		Explanation: `{"source":"manual","reason":"Manual trade"}`,
	}
	database.DB.Create(&trade)

	title := "Bought"
	if req.Side == "sell" {
		title = "Sold"
	}
	database.DB.Create(&models.Notification{
		ID: uuid.New(), UserID: userID, Kind: "trade_executed",
		Title: title + " " + req.Symbol + " (manual order)",
		Body:  "Manual order",
		Meta:  "{}", // same jsonb/empty-string pitfall as Order.RiskEval above
	})

	c.JSON(http.StatusCreated, gin.H{"order": order, "trade": trade, "portfolio": portfolio})
}

// placeViaBroker routes a manual order through a real broker.Broker adapter
// instead of the paper engine. It never touches Portfolio/Position/Trade --
// those tables are the paper ledger's state of record, and a real order's
// cash/quantity effects belong to the broker's own account, not this app's
// simulated one. The resulting models.Order is created either way so the
// order still shows up in order history, tagged with which broker executed
// it (see models.Order.BrokerConnectionID/BrokerOrderID).
func placeViaBroker(c *gin.Context, userID uuid.UUID, req PlaceManualTradeRequest) {
	connID, err := uuid.Parse(*req.BrokerConnectionID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid broker_connection_id"})
		return
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", connID, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return
	}

	session, err := resolveSession(c, conn)
	if err != nil {
		order := models.Order{
			ID: uuid.New(), UserID: userID, Mode: "live", Symbol: req.Symbol, Side: req.Side,
			OrderType: req.OrderType, Qty: req.Qty, LimitPrice: req.LimitPrice,
			BrokerConnectionID: &conn.ID, Status: "rejected", Reason: err.Error(),
			RiskEval: "{}", // see the paper-fill order literal above for why this can't be omitted
		}
		database.DB.Create(&order)
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "order": order})
		return
	}

	orderReq := broker.OrderRequest{
		Symbol:    req.Symbol,
		Side:      req.Side,
		Qty:       req.Qty,
		OrderType: req.OrderType,
		Product:   "DELIVERY",
	}
	if req.LimitPrice != nil {
		orderReq.Price = *req.LimitPrice
	}

	result, err := b.PlaceOrder(c.Request.Context(), session, orderReq)
	if err != nil {
		order := models.Order{
			ID: uuid.New(), UserID: userID, Mode: "live", Symbol: req.Symbol, Side: req.Side,
			OrderType: req.OrderType, Qty: req.Qty, LimitPrice: req.LimitPrice,
			BrokerConnectionID: &conn.ID, Status: "rejected", Reason: brokerErrorMessage(conn, err),
			RiskEval: "{}",
		}
		database.DB.Create(&order)

		status := http.StatusBadGateway
		if errors.Is(err, broker.ErrTradingNotConfigured) || errors.Is(err, broker.ErrNotImplemented) || errors.Is(err, broker.ErrNotConfigured) {
			status = http.StatusUnprocessableEntity
		}
		c.JSON(status, gin.H{"error": order.Reason, "order": order})
		return
	}

	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: req.Symbol, Side: req.Side,
		OrderType: req.OrderType, Qty: req.Qty, LimitPrice: req.LimitPrice,
		BrokerConnectionID: &conn.ID, BrokerOrderID: result.BrokerOrderID,
		Status: result.Status, Reason: result.Reason,
		RiskEval: "{}",
	}
	database.DB.Create(&order)

	database.DB.Create(&models.Notification{
		ID: uuid.New(), UserID: userID, Kind: "trade_executed",
		Title: "Order submitted to " + brokerDisplayNames[conn.Broker],
		Body:  req.Side + " " + req.Symbol + " -- broker order " + result.BrokerOrderID,
		Meta:  "{}",
	})

	c.JSON(http.StatusCreated, gin.H{"order": order, "broker_result": result})
}

func brokerErrorMessage(conn models.BrokerConnection, err error) string {
	name := brokerDisplayNames[conn.Broker]
	switch {
	case errors.Is(err, broker.ErrTradingNotConfigured):
		return name + " trading isn't fully connected yet -- add its Interactive API credentials to enable real order placement."
	case errors.Is(err, broker.ErrNotImplemented):
		return name + " doesn't have a real trading integration yet."
	case errors.Is(err, broker.ErrNotConfigured):
		return name + " isn't configured yet."
	default:
		return err.Error()
	}
}
