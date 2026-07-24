package handlers

import (
	"errors"
	"net/http"
	"ruleforge/internal/broker"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// MotilalHandler exposes Motilal Oswal's own market data directly (as
// opposed to /api/market/*, which is the app-wide TwelveData/synthetic
// watchlist feed -- see internal/livemarket). Kept as its own namespace
// rather than merged into /api/market so that feed's documented
// live/synthetic source contract doesn't quietly grow a third source.
//
// Both endpoints are scoped to a specific connection (:id), not global --
// unlike a pure market-data vendor, Motilal Oswal requires a completed
// per-user login for market data too (see internal/broker/motilaloswal),
// so there's no server-wide credential path to read quotes without one.
type MotilalHandler struct{}

func (h *MotilalHandler) loadConnection(c *gin.Context) (models.BrokerConnection, broker.Broker, bool) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return conn, nil, false
	}
	b, ok := broker.Get(conn.Broker)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return conn, nil, false
	}
	return conn, b, true
}

func (h *MotilalHandler) GetQuotes(c *gin.Context) {
	conn, b, ok := h.loadConnection(c)
	if !ok {
		return
	}
	session, err := resolveSession(c, conn)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}

	symbolsParam := c.Query("symbols")
	if symbolsParam == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbols query param is required"})
		return
	}
	symbols := strings.Split(symbolsParam, ",")

	quotes, err := b.Quotes(c.Request.Context(), session, symbols)
	if err != nil {
		writeMarketDataError(c, err)
		return
	}
	c.JSON(http.StatusOK, quotes)
}

func (h *MotilalHandler) GetCandles(c *gin.Context) {
	conn, b, ok := h.loadConnection(c)
	if !ok {
		return
	}
	session, err := resolveSession(c, conn)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}

	symbol := c.Query("symbol")
	if symbol == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbol query param is required"})
		return
	}
	interval := c.DefaultQuery("interval", "1day")
	outputSize := 30
	if raw := c.Query("outputsize"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			outputSize = v
		}
	}

	candles, err := b.Candles(c.Request.Context(), session, symbol, interval, outputSize)
	if err != nil {
		writeMarketDataError(c, err)
		return
	}
	c.JSON(http.StatusOK, candles)
}

func writeMarketDataError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, broker.ErrNotConfigured):
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Motilal Oswal isn't configured yet (missing MOTILAL_APP_KEY/APP_SECRET).",
		})
	case errors.Is(err, broker.ErrNotImplemented):
		c.JSON(http.StatusNotImplemented, gin.H{"error": "This broker doesn't have a real integration yet."})
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
	}
}
