package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type StrategyHandler struct{}

func (h *StrategyHandler) GetPublic(c *gin.Context) {
	var strategies []models.Strategy
	if err := database.DB.Where("is_public = ?", true).Find(&strategies).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch strategies"})
		return
	}
	c.JSON(http.StatusOK, strategies)
}

func (h *StrategyHandler) GetById(c *gin.Context) {
	id := c.Param("id")
	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	c.JSON(http.StatusOK, strategy)
}

func (h *StrategyHandler) GetUserFavorites(c *gin.Context) {
	userID, _ := c.Get("user_id")
	var favorites []models.UserStrategy
	if err := database.DB.Where("user_id = ? AND is_favorite = ?", userID, true).Find(&favorites).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch favorites"})
		return
	}
	c.JSON(http.StatusOK, favorites)
}

type ToggleFavoriteRequest struct {
	StrategyID string `json:"strategyId" binding:"required"`
}

func (h *StrategyHandler) ToggleFavorite(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req ToggleFavoriteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	strategyUUID, err := uuid.Parse(req.StrategyID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	var userStrategy models.UserStrategy
	result := database.DB.Where("user_id = ? AND strategy_id = ?", userID, strategyUUID).First(&userStrategy)

	if result.Error != nil {
		// Does not exist, create and set favorite to true
		userStrategy = models.UserStrategy{
			ID:         uuid.New(),
			UserID:     userID.(uuid.UUID),
			StrategyID: strategyUUID,
			IsFavorite: true,
		}
		database.DB.Create(&userStrategy)
	} else {
		// Toggle
		userStrategy.IsFavorite = !userStrategy.IsFavorite
		database.DB.Save(&userStrategy)
	}

	c.JSON(http.StatusOK, gin.H{"isFavorite": userStrategy.IsFavorite})
}
