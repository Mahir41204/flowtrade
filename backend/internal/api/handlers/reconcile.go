package handlers

import (
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/reconcile"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

type linkUnknownSubmissionRequest struct {
	BrokerOrderID string `json:"broker_order_id" binding:"required,max=200"`
	Evidence      string `json:"evidence" binding:"required,max=1000"`
}

// LinkUnknownSubmission attaches a broker order ID that an operator found
// in the broker's order book to a durable local intent whose submission
// response was lost. It deliberately leaves the status unresolved: the next
// reconciliation must confirm broker state before the engine can proceed.
func (h *ReconciliationHandler) LinkUnknownSubmission(c *gin.Context) {
	if database.DB == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database unavailable"})
		return
	}
	// This route is mounted only under the MFA-protected admin group; unlike
	// RunNow/ListRuns, it must be able to resolve an affected customer's
	// connection rather than only a connection owned by the acting admin.
	var conn models.BrokerConnection
	if err := database.DB.Where("id = ?", c.Param("id")).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}
	var req linkUnknownSubmissionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "broker_order_id and evidence are required"})
		return
	}
	req.BrokerOrderID = strings.TrimSpace(req.BrokerOrderID)
	req.Evidence = strings.TrimSpace(req.Evidence)
	if err := validateUnknownSubmissionLink("submission_unknown", req.BrokerOrderID, req.Evidence); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	orderID, err := uuid.Parse(c.Param("orderId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid order id"})
		return
	}
	var order models.Order
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND broker_connection_id = ?", orderID, conn.UserID, conn.ID).
			First(&order).Error; err != nil {
			return err
		}
		if !isUnknownSubmissionStatus(order.Status) || strings.TrimSpace(order.BrokerOrderID) != "" {
			return errSubmissionNotLinkable
		}
		var duplicate models.Order
		if err := tx.Where("broker_connection_id = ? AND broker_order_id = ? AND broker_order_id <> ''", conn.ID, req.BrokerOrderID).
			First(&duplicate).Error; err == nil {
			return errBrokerOrderAlreadyLinked
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// Preserve the unresolved status so automation remains blocked until
		// a broker order-book reconciliation observes and processes this ID.
		reason := strings.TrimSpace(order.Reason)
		evidenceNote := fmt.Sprintf("operator linked broker order after checking broker evidence: %s", req.Evidence)
		if reason != "" {
			reason += "; "
		}
		reason += evidenceNote
		return tx.Model(&order).Updates(map[string]any{
			"broker_order_id": req.BrokerOrderID,
			"reason":          reason,
		}).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "unresolved order not found for this broker connection"})
		return
	}
	if errors.Is(err, errSubmissionNotLinkable) || errors.Is(err, errBrokerOrderAlreadyLinked) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to link broker order"})
		return
	}
	order.BrokerOrderID = req.BrokerOrderID
	audit.Record(c, audit.Entry{
		Action: audit.ActionBrokerUnknownSubmissionLinked, TargetType: "order", TargetID: order.ID.String(),
		Summary: "Operator linked an unresolved local broker submission to an observed broker order",
		Before:  map[string]any{"broker_order_id": "", "status": order.Status},
		After:   map[string]any{"broker_order_id": req.BrokerOrderID, "status": order.Status, "evidence": req.Evidence},
	})
	c.JSON(http.StatusOK, gin.H{"order_id": order.ID, "broker_order_id": req.BrokerOrderID, "status": order.Status, "reconciliation_required": true})
}

var (
	errSubmissionNotLinkable    = errors.New("order is not an unresolved broker submission")
	errBrokerOrderAlreadyLinked = errors.New("broker order ID is already linked to another local order")
)

func isUnknownSubmissionStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "submitting", "submission_unknown", "protection_submitting", "protection_submission_unknown":
		return true
	default:
		return false
	}
}

func validateUnknownSubmissionLink(status, brokerOrderID, evidence string) error {
	if !isUnknownSubmissionStatus(status) {
		return errSubmissionNotLinkable
	}
	if strings.TrimSpace(brokerOrderID) == "" {
		return errors.New("broker order ID is required")
	}
	if strings.TrimSpace(evidence) == "" {
		return errors.New("evidence from the broker order book is required")
	}
	return nil
}
