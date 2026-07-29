package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"

	"github.com/gin-gonic/gin"
)

type PortfolioHandler struct{}

func (h *PortfolioHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var portfolios []models.Portfolio
	if err := database.DB.Where("user_id = ?", userID).Find(&portfolios).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch portfolios"})
		return
	}

	c.JSON(http.StatusOK, portfolios)
}

func (h *PortfolioHandler) GetPaper(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var portfolio models.Portfolio
	if err := database.DB.Where("user_id = ? AND mode = ?", userID, "paper").First(&portfolio).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "paper portfolio not found"})
		return
	}

	c.JSON(http.StatusOK, portfolio)
}

func (h *PortfolioHandler) GetHistory(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var history []models.PortfolioHistory
	if err := database.DB.Where("user_id = ?", userID).Order("ts asc").Find(&history).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch portfolio history"})
		return
	}

	c.JSON(http.StatusOK, history)
}
