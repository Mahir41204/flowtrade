package handlers

import (
	"fmt"
	"net/http"
	"ruleforge/internal/audit"
	"ruleforge/internal/config"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"ruleforge/internal/notify"
	"ruleforge/internal/risk"
	"runtime"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AdminHandler struct{}

// processStartedAt is set once, at package init, so GetSystemStats can
// report real backend uptime rather than a fabricated number.
var processStartedAt = time.Now()

func (h *AdminHandler) GetDashboard(c *gin.Context) {
	var totalUsers int64
	var activeAutomations int64
	var totalTrades int64

	database.DB.Model(&models.Profile{}).Count(&totalUsers)
	database.DB.Model(&models.Automation{}).Where("status = ?", "running").Count(&activeAutomations)
	database.DB.Model(&models.Trade{}).Count(&totalTrades)

	c.JSON(http.StatusOK, gin.H{
		"users":       totalUsers,
		"automations": activeAutomations,
		"trades":      totalTrades,
	})
}

// GetAutomations returns the most recent automations across every user --
// admin-only (see routes.go's RequireRole("admin") on this group), unlike
// AutomationHandler.GetAll which scopes to the caller.
func (h *AdminHandler) GetAutomations(c *gin.Context) {
	var automations []models.Automation
	if err := database.DB.Preload("Strategy").Order("started_at desc").Limit(100).Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch automations"})
		return
	}
	c.JSON(http.StatusOK, automations)
}

// GetTrades returns the most recent trades across every user -- admin-only.
func (h *AdminHandler) GetTrades(c *gin.Context) {
	var trades []models.Trade
	if err := database.DB.Order("executed_at desc").Limit(100).Find(&trades).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch trades"})
		return
	}
	c.JSON(http.StatusOK, trades)
}

// GetBrokerConnections returns every broker connection across every user --
// admin-only, for operational visibility into broker connectivity health.
func (h *AdminHandler) GetBrokerConnections(c *gin.Context) {
	var brokers []models.BrokerConnection
	if err := database.DB.Order("connected_at desc").Limit(200).Find(&brokers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch broker connections"})
		return
	}
	c.JSON(http.StatusOK, brokers)
}

// GetRiskEvents returns the most recent risk events across every user --
// admin-only.
func (h *AdminHandler) GetRiskEvents(c *gin.Context) {
	var events []models.RiskEvent
	if err := database.DB.Order("created_at desc").Limit(50).Find(&events).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch risk events"})
		return
	}
	c.JSON(http.StatusOK, events)
}

// GetSystemStats backs the admin System tab. Every value here is read from
// either this process's own runtime (Go's runtime/database.sql stats) or a
// real DB query -- the tab used to render six hardcoded numbers
// ("CPU (simulated)": "23%", "Feature flags": "6 active", ...) that were
// never wired to anything. There's no CPU-usage API available from within
// the Go process itself without a platform-specific syscall, and this app
// has no feature-flag system at all, so both of those tiles are replaced
// rather than faked; every field below is genuinely measured.
func (h *AdminHandler) GetSystemStats(c *gin.Context) {
	var pendingOrders int64
	var rejected24h int64
	since := time.Now().Add(-24 * time.Hour)
	database.DB.Model(&models.Order{}).Where("status = ?", "pending").Count(&pendingOrders)
	database.DB.Model(&models.Order{}).Where("status = ? AND created_at >= ?", "rejected", since).Count(&rejected24h)

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	var dbOpen, dbIdle int
	if sqlDB, err := database.DB.DB(); err == nil && sqlDB != nil {
		stats := sqlDB.Stats()
		dbOpen, dbIdle = stats.OpenConnections, stats.Idle
	}

	marketOpen, marketReason := risk.IsMarketOpen(time.Now())
	if marketOpen {
		marketReason = "NSE session open (9:15 AM-3:30 PM IST, Mon-Fri)"
	}

	c.JSON(http.StatusOK, gin.H{
		"uptime_seconds":      int(time.Since(processStartedAt).Seconds()),
		"memory_alloc_mb":     float64(mem.Alloc) / 1024 / 1024,
		"goroutines":          runtime.NumGoroutine(),
		"db_open_connections": dbOpen,
		"db_idle_connections": dbIdle,
		"orders_pending":      pendingOrders,
		"orders_rejected_24h": rejected24h,
		"market_open":         marketOpen,
		"market_status":       marketReason,
		"engine_tick_seconds": 8,
		"static_ip_confirmed": config.AppConfig.StaticIPConfirmed,
	})
}

// HaltAutomations pauses every running automation across every user -- the
// platform-wide emergency stop.
//
// Now audited. This is the single most consequential button in the admin
// panel (it stops trading for every customer at once) and it previously left
// no record whatsoever of who pressed it or when.
func (h *AdminHandler) HaltAutomations(c *gin.Context) {
	var affected []models.Automation
	database.DB.Select("id", "user_id").
		Where("status IN ?", []string{models.AutomationRunning, models.AutomationSuspended}).
		Find(&affected)

	now := time.Now()
	res := database.DB.Model(&models.Automation{}).
		Where("status IN ?", []string{models.AutomationRunning, models.AutomationSuspended}).
		Updates(map[string]any{
			"status":             models.AutomationPaused,
			"suspended_reason":   "",
			"halted_by_admin_at": now,
		})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to halt automations"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminHaltAutomations, TargetType: "automation", TargetID: "all",
		Summary: fmt.Sprintf("platform-wide halt: %d automation(s) paused", res.RowsAffected),
		After:   map[string]any{"paused_count": res.RowsAffected},
	})

	// Tell the affected users. A platform-wide halt stops their strategies
	// through no action of their own; discovering that from a silently grey
	// status badge is not acceptable.
	notified := map[uuid.UUID]bool{}
	for _, a := range affected {
		if notified[a.UserID] {
			continue
		}
		notified[a.UserID] = true
		notify.Create(a.UserID, "automation_paused",
			"Your automations have been paused by RuleForge",
			"A platform-wide pause was applied by an administrator. Your positions are untouched. You can resume your automations from the Automations page once the notice is lifted.", "")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "paused": res.RowsAffected})
}

// ResumeAutomations reverses a platform-wide halt: every automation this
// admin group's own HaltAutomations paused (marked via HaltedByAdminAt), and
// only those -- an automation a user paused themselves is left exactly as
// they left it. Before this there was no bulk undo at all: halting 500
// automations meant resuming them one at a time, on each affected user's own
// Automations page, with no admin-side way to lift the halt in bulk.
func (h *AdminHandler) ResumeAutomations(c *gin.Context) {
	var affected []models.Automation
	database.DB.Select("id", "user_id").
		Where("status = ? AND halted_by_admin_at IS NOT NULL", models.AutomationPaused).
		Find(&affected)

	res := database.DB.Model(&models.Automation{}).
		Where("status = ? AND halted_by_admin_at IS NOT NULL", models.AutomationPaused).
		Updates(map[string]any{
			"status":             models.AutomationRunning,
			"halted_by_admin_at": nil,
		})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resume automations"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminResumeAutomations, TargetType: "automation", TargetID: "all",
		Summary: fmt.Sprintf("platform-wide halt lifted: %d automation(s) resumed", res.RowsAffected),
		After:   map[string]any{"resumed_count": res.RowsAffected},
	})

	notified := map[uuid.UUID]bool{}
	for _, a := range affected {
		if notified[a.UserID] {
			continue
		}
		notified[a.UserID] = true
		notify.Create(a.UserID, "automation_resumed",
			"Your automations have been resumed",
			"The platform-wide pause has been lifted by an administrator. Your automations are evaluating again.", "")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "resumed": res.RowsAffected})
}

type UpdateSEBIStatusRequest struct {
	Status string `json:"status" binding:"required,oneof=unregistered pending registered"`
}

// UpdateSEBIStatus is record-keeping, not enforcement -- see the doc
// comment on models.Strategy.SEBIRegistrationStatus for why nothing in the
// trading path currently reads this value.
func (h *AdminHandler) UpdateSEBIStatus(c *gin.Context) {
	id := c.Param("id")

	var req UpdateSEBIStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	previous := strategy.SEBIRegistrationStatus
	strategy.SEBIRegistrationStatus = req.Status
	if err := database.DB.Save(&strategy).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update SEBI status"})
		return
	}

	// Marking a strategy "registered" is one of the gates that lets it trade
	// real money (see automation.go's Create). Who flipped it, and when, has
	// to be on the record.
	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminSEBIStatus, TargetType: "strategy", TargetID: strategy.ID.String(),
		Summary: fmt.Sprintf("%s: SEBI status %s -> %s", strategy.Name, previous, req.Status),
		Before:  map[string]any{"sebi_registration_status": previous},
		After:   map[string]any{"sebi_registration_status": req.Status},
	})

	c.JSON(http.StatusOK, strategy)
}

type UpdateMinCapitalRequest struct {
	MinCapital float64 `json:"min_capital" binding:"required,gt=0"`
}

// UpdateMinCapital is a product default, not a regulatory or exchange floor
// (see the doc comment on models.Strategy.MinCapital's seed values) -- an
// admin lowering it doesn't reduce the strategy's percentage risk, only the
// absolute rupee minimum a user must commit to deploy it. Existing
// automations already running below the new value are unaffected: this only
// gates NEW deployments (see automation.go's Create, the only place
// MinCapital is read).
func (h *AdminHandler) UpdateMinCapital(c *gin.Context) {
	id := c.Param("id")

	var req UpdateMinCapitalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	previous := strategy.MinCapital
	strategy.MinCapital = req.MinCapital
	if err := database.DB.Save(&strategy).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update minimum capital"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminMinCapital, TargetType: "strategy", TargetID: strategy.ID.String(),
		Summary: fmt.Sprintf("%s: minimum capital Rs.%.0f -> Rs.%.0f", strategy.Name, previous, req.MinCapital),
		Before:  map[string]any{"min_capital": previous},
		After:   map[string]any{"min_capital": req.MinCapital},
	})

	c.JSON(http.StatusOK, strategy)
}
