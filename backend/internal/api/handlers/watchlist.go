package handlers

import (
	"errors"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type WatchlistHandler struct{}

// GetAll returns the caller's watchlist, enriched with the static symbol
// metadata (name/sector) already known server-side -- live prices are
// fetched separately via GET /api/market/quotes so the frontend can share
// one quote-fetching code path across the watchlist, dashboard, and charts.
func (h *WatchlistHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var items []models.WatchlistItem
	if err := database.DB.Where("user_id = ?", userID).Order("created_at desc").Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch watchlist"})
		return
	}

	type enriched struct {
		models.WatchlistItem
		Name   string `json:"name"`
		Sector string `json:"sector"`
	}
	out := make([]enriched, len(items))
	for i, it := range items {
		e := enriched{WatchlistItem: it}
		// A "-FUT" symbol lives in FUTSymbolMap, never SymbolMap (see
		// marketdata.FUTUnderlyings' own doc comment on why the two are kept
		// deliberately separate) -- check both so a futures watchlist entry
		// gets its name/sector instead of silently rendering blank.
		if sym, ok := marketdata.SymbolMap[it.Symbol]; ok {
			e.Name = sym.Name
			e.Sector = sym.Sector
		} else if sym, ok := marketdata.FUTSymbolMap[it.Symbol]; ok {
			e.Name = sym.Name
			e.Sector = sym.Sector
		}
		out[i] = e
	}

	c.JSON(http.StatusOK, out)
}

type AddWatchlistItemRequest struct {
	Symbol string `json:"symbol" binding:"required"`
	Notes  string `json:"notes"`
}

func (h *WatchlistHandler) Add(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req AddWatchlistItemRequest
	if !bindJSON(c, &req) {
		return
	}

	symbol := strings.ToUpper(strings.TrimSpace(req.Symbol))
	// Same acceptance rule as every other symbol-accepting endpoint (see
	// validSymbols in market.go): a "-FUT" ticker is only valid once the
	// caller can actually see futures (admin, or the feature flag is on) --
	// this used to check SymbolMap alone, which never contains "-FUT"
	// tickers by design, so a futures symbol was rejected outright and never
	// reached the "Add a symbol" list on the frontend either.
	if valid, _ := validSymbols([]string{symbol}, futuresVisibleTo(c)); len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol"})
		return
	}

	item := models.WatchlistItem{
		ID:     uuid.New(),
		UserID: userID.(uuid.UUID),
		Symbol: symbol,
		Notes:  req.Notes,
	}
	if err := database.DB.Create(&item).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(err.Error(), "duplicate") {
			c.JSON(http.StatusConflict, gin.H{"error": "symbol already in watchlist"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to add to watchlist"})
		return
	}

	c.JSON(http.StatusCreated, item)
}

// Remove handles DELETE /api/watchlist/:symbol. Scoped to the caller's own
// rows via the WHERE clause -- same ownership pattern as every other
// delete in this codebase (see e.g. BrokerHandler.Disconnect).
func (h *WatchlistHandler) Remove(c *gin.Context) {
	userID, _ := c.Get("user_id")
	symbol := strings.ToUpper(strings.TrimSpace(c.Param("symbol")))

	if err := database.DB.
		Where("user_id = ? AND symbol = ?", userID, symbol).
		Delete(&models.WatchlistItem{}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to remove from watchlist"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true})
}
