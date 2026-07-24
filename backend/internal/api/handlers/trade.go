package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"strconv"

	"github.com/gin-gonic/gin"
)

type TradeHandler struct{}

func (h *TradeHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	query := database.DB.Where("user_id = ?", userID)
	if mode := c.Query("mode"); mode != "" {
		query = query.Where("mode = ?", mode)
	}

	limit := 200
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 500 {
			limit = parsed
		}
	}

	var trades []models.Trade
	if err := query.Order("executed_at desc").Limit(limit).Find(&trades).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch trades"})
		return
	}

	c.JSON(http.StatusOK, trades)
}
