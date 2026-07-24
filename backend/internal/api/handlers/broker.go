package handlers

import (
	"errors"
	"net/http"
	"ruleforge/internal/broker"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type BrokerHandler struct{}

func (h *BrokerHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var brokers []models.BrokerConnection
	if err := database.DB.Where("user_id = ?", userID).Find(&brokers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch broker connections"})
		return
	}

	c.JSON(http.StatusOK, brokers)
}

type ConnectBrokerRequest struct {
	Broker       string `json:"broker" binding:"required,oneof=zerodha groww upstox angelone dhan motilal_oswal"`
	AccountLabel string `json:"accountLabel"`
}

var brokerDisplayNames = map[string]string{
	"zerodha":       "Zerodha",
	"groww":         "Groww",
	"upstox":        "Upstox",
	"angelone":      "Angel One",
	"dhan":          "Dhan",
	"motilal_oswal": "Motilal Oswal",
}

func (h *BrokerHandler) Connect(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req ConnectBrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	conn := models.BrokerConnection{
		ID:           uuid.New(),
		UserID:       userID.(uuid.UUID),
		Broker:       req.Broker,
		AccountLabel: req.AccountLabel,
		Status:       "connected",
		Permissions:  `["read","trade"]`,
	}

	// Every other broker code still gets the pre-existing instant "connected"
	// UX (see stub.go -- their adapter is a placeholder, so there's nothing
	// real to validate yet). Motilal Oswal is the one broker with a real
	// adapter: Connect() actually logs into its Market Data API here, so a
	// bad/missing app key surfaces immediately instead of a connection that
	// silently can't fetch anything later.
	if req.Broker == "motilal_oswal" {
		b, ok := broker.Get(req.Broker)
		if !ok {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "motilal oswal adapter not registered"})
			return
		}
		if err := b.Connect(c.Request.Context()); err != nil {
			conn.Status = "error"
			conn.LastError = err.Error()
		} else {
			conn.Permissions = `["read"]` // trading isn't configured until interactive keys are set
			if tc, ok := b.(interface{ TradingConfigured() bool }); ok && tc.TradingConfigured() {
				conn.Permissions = `["read","trade"]`
			}
		}
	}

	if err := database.DB.Create(&conn).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to connect broker"})
		return
	}

	if conn.Status == "connected" {
		database.DB.Create(&models.Notification{
			ID:     uuid.New(),
			UserID: conn.UserID,
			Kind:   "broker_connected",
			Title:  brokerDisplayNames[req.Broker] + " connected",
			Body:   "You can now deploy live-sim automations to this broker.",
		})
		c.JSON(http.StatusCreated, conn)
		return
	}

	// Connection attempt failed (Motilal Oswal login error) -- still record
	// it (so it shows up in "Your connections" with an honest error state
	// and can be retried/removed) but respond with the failure so the
	// frontend doesn't celebrate a broken connection.
	c.JSON(http.StatusUnprocessableEntity, gin.H{"error": conn.LastError, "connection": conn})
}

func (h *BrokerHandler) Delete(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).Delete(&models.BrokerConnection{}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete broker connection"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ToggleAutoTradingRequest is the body for PATCH /api/brokers/:id/auto-trading.
type ToggleAutoTradingRequest struct {
	Enabled bool `json:"enabled"`
}

// ToggleAutoTrading flips whether the (currently nonexistent) autonomous
// live-trading path is allowed to use this connection. Nothing reads this
// flag yet -- internal/engine never routes real orders -- this is the
// user-facing switch for that, requested ahead of automated trading being
// built, defaulting off.
func (h *BrokerHandler) ToggleAutoTrading(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var req ToggleAutoTradingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	conn.AutoTradingEnabled = req.Enabled
	if err := database.DB.Save(&conn).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update connection"})
		return
	}
	c.JSON(http.StatusOK, conn)
}

// accountResponse is the honest shape for GET /api/brokers/:id/account: it
// always reports whether trading credentials are configured, rather than
// returning an empty list that could be misread as "no positions."
type accountResponse struct {
	TradingConfigured bool              `json:"trading_configured"`
	Message           string            `json:"message,omitempty"`
	Positions         []broker.Position `json:"positions"`
	Holdings          []broker.Holding  `json:"holdings"`
	Balance           *broker.Balance   `json:"balance"`
}

// GetAccount returns real positions/holdings/balance from the connected
// broker. For Motilal Oswal today this always reports trading_configured:
// false until MOTILAL_INTERACTIVE_API_KEY/SECRET are set -- see
// internal/broker/motilaloswal/trading.go.
func (h *BrokerHandler) GetAccount(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return
	}

	ctx := c.Request.Context()
	resp := accountResponse{Positions: []broker.Position{}, Holdings: []broker.Holding{}}

	positions, err := b.Positions(ctx)
	if err != nil {
		if handleTradingNotConfigured(c, &resp, err) {
			return
		}
	} else {
		resp.Positions = positions
	}

	holdings, err := b.Holdings(ctx)
	if err == nil {
		resp.Holdings = holdings
	}

	balance, err := b.Balance(ctx)
	if err == nil {
		resp.Balance = &balance
	}

	resp.TradingConfigured = true
	c.JSON(http.StatusOK, resp)
}

// handleTradingNotConfigured writes the honest "not configured yet" response
// for ErrTradingNotConfigured/ErrNotImplemented/ErrNotConfigured and reports
// whether it did so (true = caller should return immediately).
func handleTradingNotConfigured(c *gin.Context, resp *accountResponse, err error) bool {
	switch {
	case errors.Is(err, broker.ErrTradingNotConfigured):
		resp.Message = "Trading credentials aren't configured for this broker yet -- positions, holdings, and balance will appear here once they are."
	case errors.Is(err, broker.ErrNotImplemented):
		resp.Message = "This broker doesn't have a real integration yet."
	case errors.Is(err, broker.ErrNotConfigured):
		resp.Message = "This broker isn't configured yet."
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return true
	}
	resp.TradingConfigured = false
	c.JSON(http.StatusOK, resp)
	return true
}
