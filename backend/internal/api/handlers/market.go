package handlers

import (
	"net/http"
	"ruleforge/internal/livemarket"
	"ruleforge/internal/marketdata"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type MarketHandler struct{}

func validSymbols(raw []string) ([]string, []string) {
	var valid, invalid []string
	for _, s := range raw {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if _, ok := marketdata.SymbolMap[s]; ok {
			valid = append(valid, s)
		} else {
			invalid = append(invalid, s)
		}
	}
	return valid, invalid
}

// GetQuote handles GET /api/market/quote?symbol=RELIANCE
func (h *MarketHandler) GetQuote(c *gin.Context) {
	symbol := c.Query("symbol")
	valid, invalid := validSymbols([]string{symbol})
	if len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol", "symbol": invalid})
		return
	}

	quotes, err := livemarket.Svc.Quotes(c.Request.Context(), valid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch quote"})
		return
	}
	c.JSON(http.StatusOK, quotes[valid[0]])
}

// GetQuotes handles GET /api/market/quotes?symbols=RELIANCE,TCS,INFY
func (h *MarketHandler) GetQuotes(c *gin.Context) {
	raw := strings.Split(c.Query("symbols"), ",")
	valid, invalid := validSymbols(raw)
	if len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no valid symbols given", "invalid": invalid})
		return
	}
	if len(valid) > 30 {
		valid = valid[:30]
	}

	quotes, err := livemarket.Svc.Quotes(c.Request.Context(), valid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch quotes"})
		return
	}
	c.JSON(http.StatusOK, quotes)
}

// GetCandles handles GET /api/market/candles?symbol=RELIANCE&interval=1min&outputsize=30
func (h *MarketHandler) GetCandles(c *gin.Context) {
	valid, invalid := validSymbols([]string{c.Query("symbol")})
	if len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol", "symbol": invalid})
		return
	}

	interval := c.DefaultQuery("interval", "1min")
	allowedIntervals := map[string]bool{
		"1min": true, "5min": true, "15min": true, "30min": true, "1h": true, "1day": true,
	}
	if !allowedIntervals[interval] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported interval"})
		return
	}

	outputSize := 30
	if raw := c.Query("outputsize"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 200 {
			outputSize = parsed
		}
	}

	candles, err := livemarket.Svc.Candles(c.Request.Context(), valid[0], interval, outputSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch candles"})
		return
	}
	c.JSON(http.StatusOK, candles)
}
