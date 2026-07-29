package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/reconcile"
	"net/http"

	"github.com/gin-gonic/gin"
)

type ReconciliationHandler struct{}

// ownedConnection loads a BrokerConnection scoped to the caller -- shared
// by both handlers below so a user can only ever reconcile (or view the
// reconciliation history of) their own broker connections.
func ownedConnection(c *gin.Context) (models.BrokerConnection, bool) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return models.BrokerConnection{}, false
	}
	return conn, true
}

// RunNow triggers an on-demand reconciliation for this connection and
// returns the resulting run synchronously -- a single broker order-book +
// positions/holdings round-trip, fast enough not to need a background job
// for the user-initiated path (see internal/reconcile.Scheduler for the
// periodic version).
func (h *ReconciliationHandler) RunNow(c *gin.Context) {
	conn, ok := ownedConnection(c)
	if !ok {
		return
	}

	run := reconcile.Run(c.Request.Context(), conn)
	c.JSON(http.StatusOK, run)
}

// ListRuns returns this connection's most recent reconciliation runs,
// newest first.
func (h *ReconciliationHandler) ListRuns(c *gin.Context) {
	conn, ok := ownedConnection(c)
	if !ok {
		return
	}

	var runs []models.ReconciliationRun
	if err := database.DB.Where("broker_connection_id = ?", conn.ID).
		Order("ran_at desc").Limit(50).Find(&runs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch reconciliation history"})
		return
	}
	c.JSON(http.StatusOK, runs)
}
