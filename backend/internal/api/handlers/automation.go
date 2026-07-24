package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AutomationHandler struct{}

func (h *AutomationHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var automations []models.Automation
	if err := database.DB.Preload("Strategy").Where("user_id = ?", userID).Order("started_at desc").Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch automations"})
		return
	}

	c.JSON(http.StatusOK, automations)
}

type CreateAutomationRequest struct {
	StrategyID         string  `json:"strategy_id" binding:"required"`
	BrokerConnectionID *string `json:"broker_connection_id"`
	Mode               string  `json:"mode" binding:"required"`
	Capital            float64 `json:"capital" binding:"required"`
	RiskConfig         string  `json:"risk_config"`
}

func (h *AutomationHandler) Create(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req CreateAutomationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	strategyUUID, err := uuid.Parse(req.StrategyID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	var brokerConnID *uuid.UUID
	if req.BrokerConnectionID != nil {
		id, err := uuid.Parse(*req.BrokerConnectionID)
		if err == nil {
			brokerConnID = &id
		}
	}

	auto := models.Automation{
		ID:                 uuid.New(),
		UserID:             userID.(uuid.UUID),
		StrategyID:         strategyUUID,
		BrokerConnectionID: brokerConnID,
		Mode:               req.Mode,
		Capital:            req.Capital,
		Status:             "running",
		RiskConfig:         req.RiskConfig,
	}

	if auto.RiskConfig == "" {
		auto.RiskConfig = "{}"
	}

	if err := database.DB.Create(&auto).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create automation"})
		return
	}

	var strategy models.Strategy
	strategyName := "Strategy"
	if err := database.DB.First(&strategy, "id = ?", strategyUUID).Error; err == nil {
		strategyName = strategy.Name
	}
	modeLabel := "Paper"
	if auto.Mode != "paper" {
		modeLabel = "Live-sim"
	}
	database.DB.Create(&models.Notification{
		ID:     uuid.New(),
		UserID: auto.UserID,
		Kind:   "strategy_started",
		Title:  strategyName + " deployed",
		Body:   modeLabel + " · engine now evaluating market data.",
	})

	c.JSON(http.StatusCreated, auto)
}

type UpdateStatusRequest struct {
	Status string `json:"status" binding:"required,oneof=running paused stopped"`
}

func (h *AutomationHandler) UpdateStatus(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var req UpdateStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var auto models.Automation
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&auto).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "automation not found"})
		return
	}

	auto.Status = req.Status
	if err := database.DB.Save(&auto).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update status"})
		return
	}

	c.JSON(http.StatusOK, auto)
}
