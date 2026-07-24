package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
)

type PositionHandler struct{}

func (h *PositionHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	portfolioID := c.Query("portfolio_id")

	query := database.DB.Where("user_id = ?", userID)
	if portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}

	var positions []models.Position
	if err := query.Find(&positions).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch positions"})
		return
	}

	c.JSON(http.StatusOK, positions)
}
