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

// validAutomationModes mirrors the three modes engine.go's tick()/live.go's
// LiveRuntime actually understand -- anything else would still get stored
// and ticked, just against state under whatever arbitrary mode string was
// submitted (see models.Portfolio's (user_id, mode) unique index for
// paper/live_sim), silently fragmenting a user's real state rather than
// failing loudly. "live" is real money via a connected broker -- see the
// dedicated gate below, well beyond just being an allowed string here.
var validAutomationModes = map[string]bool{"paper": true, "live_sim": true, "live": true}

// shadowModeMinDays is the probation period a (user, strategy) pair must
// spend in paper mode before that user can deploy the same strategy in
// live_sim OR live -- previously nothing stopped a strategy going straight
// to live_sim with zero track record. The probation belongs to the
// user+strategy combination, not to a single automation's lifetime: once
// ANY paper automation for that pair has existed this long (running,
// paused, or stopped -- calendar time, not "time spent running"), every
// subsequent live_sim/live deploy of that strategy for that user is
// allowed, including a brand new automation instance. live and live_sim
// share this same bar rather than live requiring its own separate live_sim
// track record first -- both are "has this been proven in paper," not a
// three-stage ladder the chat that specified this never asked for.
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
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be \"paper\", \"live_sim\", or \"live\""})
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
	if !strategyVisibleTo(strategy, userID.(uuid.UUID)) {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	if req.Mode == "live_sim" || req.Mode == "live" {
		age, everPaper := paperTrackRecordAge(userID.(uuid.UUID), strategyUUID)
		daysDone := int(age.Hours() / 24)
		switch {
		case !everPaper:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s needs at least %d days in paper mode before it can go %s -- deploy it in paper first", strategy.Name, shadowModeMinDays, req.Mode),
			})
			return
		case age < shadowModeMinDays*24*time.Hour:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s has been in paper mode for %d of %d required days -- %d day(s) left before it can go %s",
					strategy.Name, daysDone, shadowModeMinDays, shadowModeMinDays-daysDone, req.Mode),
			})
			return
		}
	}

	// Real money, real broker -- gated well beyond the live_sim bar above.
	// Three independent checks, each catching a different failure mode:
	// KYC (this is who's actually trading -- same bar as manual_trade.go's
	// real-order path), SEBI registration (this codebase's own explicit
	// choice, confirmed in chat: block real order flow through a strategy
	// nobody has formally registered as an algo with the exchange yet --
	// see models.Strategy.SEBIRegistrationStatus and admin.go's
	// UpdateMinCapital sibling, UpdateSEBIStatus), and a connected broker
	// (there's nowhere for a "live" order to go without one).
	if req.Mode == "live" {
		var profile models.Profile
		if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil || profile.KYCStatus != "verified" {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "KYC verification required before deploying a strategy live -- submit your details on the Settings page",
			})
			return
		}
		if strategy.SEBIRegistrationStatus != "registered" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s isn't SEBI algo-registered yet (status: %s) -- an admin must mark it \"registered\" before it can trade live", strategy.Name, strategy.SEBIRegistrationStatus),
			})
			return
		}
		if req.BrokerConnectionID == nil || *req.BrokerConnectionID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "a connected broker is required to deploy live"})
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

	// Capital assigned at deploy time isn't a real, separately-funded pot --
	// see loadOrCreatePortfolio in internal/engine/engine.go: it only seeds
	// Portfolio.Cash with this figure when NO portfolio exists yet for this
	// (user, mode) pair. Every later automation of the same mode shares
	// that same portfolio row untouched, so "capital" here can promise more
	// than is actually sitting in it. Nothing blocks that (the Risk
	// Engine's exposure/cash-floor checks already prevent an actual
	// overdraft at trade time -- see internal/risk/exposure.go), but the
	// user deploying it deserves to know up front rather than discovering
	// it later as a string of unexplained "no meaningful increment" no-ops.
	var existingPortfolio models.Portfolio
	hasExistingPortfolio := database.DB.Where("user_id = ? AND mode = ?", userID, req.Mode).
		First(&existingPortfolio).Error == nil
	capitalShortfall := hasExistingPortfolio && existingPortfolio.Cash < req.Capital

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
	switch auto.Mode {
	case "live_sim":
		modeLabel = "Live-sim"
	case "live":
		modeLabel = "Live"
	}
	notify.Create(auto.UserID, "strategy_started", strategyName+" deployed",
		modeLabel+" · engine now evaluating market data.", "")

	if capitalShortfall {
		notify.Create(auto.UserID, "capital_shortfall",
			fmt.Sprintf("%s: assigned capital exceeds available balance", strategyName),
			fmt.Sprintf("You assigned Rs.%.0f, but your %s account currently has Rs.%.0f available -- other automations or trades already using that mode's shared balance. This automation will be limited to what's actually available (RuleForge never lets a strategy overdraft) until you free up capital or lower its target.",
				req.Capital, modeLabel, existingPortfolio.Cash), "")
	}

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
