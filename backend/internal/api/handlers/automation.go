package handlers

import (
	"fmt"
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"ruleforge/internal/notify"
	"time"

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

// shadowModeMinDays is the probation period a (user, strategy) pair must
// spend in paper mode before that user can deploy the same strategy in
// live_sim -- previously nothing stopped a strategy going straight to
// live_sim with zero track record. The probation belongs to the
// user+strategy combination, not to a single automation's lifetime: once
// ANY paper automation for that pair has existed this long (running,
// paused, or stopped -- calendar time, not "time spent running"), every
// subsequent live_sim deploy of that strategy for that user is allowed,
// including a brand new automation instance.
const shadowModeMinDays = 14

// paperTrackRecordAge reports how long ago (userID, strategyID) was first
// deployed in paper mode, and whether it's ever been deployed in paper mode
// at all.
func paperTrackRecordAge(userID, strategyID uuid.UUID) (age time.Duration, everPaper bool) {
	var earliest models.Automation
	err := database.DB.
		Where("user_id = ? AND strategy_id = ? AND mode = ?", userID, strategyID, "paper").
		Order("started_at asc").
		First(&earliest).Error
	if err != nil {
		return 0, false
	}
	return time.Since(earliest.StartedAt), true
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

	if req.Mode == "live_sim" {
		age, everPaper := paperTrackRecordAge(userID.(uuid.UUID), strategyUUID)
		daysDone := int(age.Hours() / 24)
		switch {
		case !everPaper:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s needs at least %d days in paper mode before it can go live-sim -- deploy it in paper first", strategy.Name, shadowModeMinDays),
			})
			return
		case age < shadowModeMinDays*24*time.Hour:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s has been in paper mode for %d of %d required days -- %d day(s) left before it can go live-sim",
					strategy.Name, daysDone, shadowModeMinDays, shadowModeMinDays-daysDone),
			})
			return
		}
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
	notify.Create(auto.UserID, "strategy_started", strategyName+" deployed",
		modeLabel+" · engine now evaluating market data.", "")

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
