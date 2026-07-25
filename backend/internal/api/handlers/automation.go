package handlers

import (
	"fmt"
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

// validAutomationModes mirrors the two modes engine.go's tick() and
// loadOrCreatePortfolio actually understand -- anything else would still
// get stored and ticked, just against a portfolio row under whatever
// arbitrary mode string was submitted (see models.Portfolio's
// (user_id, mode) unique index), silently fragmenting a user's real
// portfolio state rather than failing loudly.
var validAutomationModes = map[string]bool{"paper": true, "live_sim": true}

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

	if !validAutomationModes[req.Mode] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be \"paper\" or \"live_sim\""})
		return
	}

	// Looked up before creating anything: the min-capital check below needs
	// it, and there's no point writing a row for a strategy that doesn't
	// exist. This used to run AFTER Create(), purely to get a display name
	// for the notification -- capital was never actually checked against it.
	var strategy models.Strategy
	if err := database.DB.First(&strategy, "id = ?", strategyUUID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	if req.Capital <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "capital must be greater than zero"})
		return
	}
	if req.Capital < strategy.MinCapital {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("%s requires at least Rs.%.0f -- got Rs.%.0f", strategy.Name, strategy.MinCapital, req.Capital),
		})
		return
	}

	var brokerConnID *uuid.UUID
	if req.BrokerConnectionID != nil && *req.BrokerConnectionID != "" {
		id, err := uuid.Parse(*req.BrokerConnectionID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid broker_connection_id"})
			return
		}
		// Ownership check: without this, any authenticated user could pass
		// another user's broker_connection_id and have their automation
		// route orders through it -- the id alone carries no proof it's
		// theirs.
		var conn models.BrokerConnection
		if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": "broker connection not found for this account"})
			return
		}
		brokerConnID = &id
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

	strategyName := strategy.Name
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
		// Meta is jsonb with no DB default -- Go's zero-value "" isn't
		// valid JSON, so Create() silently 500s (unchecked here) without
		// this. Same pitfall as models.Order.RiskEval; see manual_trade.go.
		Meta: "{}",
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
