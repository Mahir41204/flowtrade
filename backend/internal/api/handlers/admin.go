package handlers

import (
	"net/http"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/gin-gonic/gin"
)

type AdminHandler struct{}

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

func (h *AdminHandler) HaltAutomations(c *gin.Context) {
	if err := database.DB.Model(&models.Automation{}).
		Where("status = ?", "running").
		Update("status", "paused").Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to halt automations"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true})
}
