package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"

	"github.com/gin-gonic/gin"
)

type PositionHandler struct{}

// GetAll returns the caller's open positions.
//
// Supports ?mode=paper|live_sim. Without it this returns EVERY mode's
// positions in one undifferentiated list, and Position carried no mode field,
// so the frontend had no way to tell a paper holding from a live-sim one --
// which is why the dashboard was summing both books into a single "portfolio
// value" and drawing an equity curve labelled "Paper portfolio" from
// interleaved snapshots of two different portfolios.
func (h *PositionHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	query := database.DB.Where("user_id = ?", userID)
	if portfolioID := c.Query("portfolio_id"); portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	if mode := c.Query("mode"); mode != "" {
		query = query.Where("mode = ?", mode)
	}

	var positions []models.Position
	if err := query.Order("symbol asc").Find(&positions).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch positions"})
		return
	}

	c.JSON(http.StatusOK, positions)
}
