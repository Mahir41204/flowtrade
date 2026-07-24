package handlers

import (
	"errors"
	"net/http"
	"ruleforge/internal/broker"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// MotilalHandler exposes Motilal Oswal's own market data directly (as
// opposed to /api/market/*, which is the app-wide TwelveData/synthetic
// watchlist feed -- see internal/livemarket). Kept as its own namespace
// rather than merged into /api/market so that feed's documented
// live/synthetic source contract doesn't quietly grow a third source.
type MotilalHandler struct{}

const motilalBrokerCode = "motilal_oswal"

func (h *MotilalHandler) GetQuotes(c *gin.Context) {
	b, ok := broker.Get(motilalBrokerCode)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "motilal oswal adapter not registered"})
		return
	}
	symbolsParam := c.Query("symbols")
	if symbolsParam == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbols query param is required"})
		return
	}
	symbols := strings.Split(symbolsParam, ",")

	quotes, err := b.Quotes(c.Request.Context(), symbols)
	if err != nil {
		writeMarketDataError(c, err)
		return
	}
	c.JSON(http.StatusOK, quotes)
}

func (h *MotilalHandler) GetCandles(c *gin.Context) {
	b, ok := broker.Get(motilalBrokerCode)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "motilal oswal adapter not registered"})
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

	candles, err := b.Candles(c.Request.Context(), symbol, interval, outputSize)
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
			"error": "Motilal Oswal market data isn't configured yet (missing MOTILAL_BASE_URL/APP_KEY/APP_SECRET).",
		})
	case errors.Is(err, broker.ErrNotImplemented):
		c.JSON(http.StatusNotImplemented, gin.H{"error": "This broker doesn't have a real integration yet."})
	default:
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
	}
}
