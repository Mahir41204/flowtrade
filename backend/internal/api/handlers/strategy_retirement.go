package handlers

import (
	"flowtrade/internal/audit"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// StrategyRetirementItem is one strategy to pull from the marketplace,
// together with the specific message to tell its existing users. The
// message is per-strategy, not a shared template with the name substituted
// in -- RunStrategyRetirement sends exactly this wording, once, to anyone
// who ever deployed that strategy, so a user running two retired strategies
// gets two distinct notifications explaining each one on its own terms.
type StrategyRetirementItem struct {
	StrategyName string `json:"strategy_name" binding:"required"`
	Title        string `json:"title" binding:"required"`
	Body         string `json:"body" binding:"required"`
}

type RetireStrategiesRequest struct {
	Retirements []StrategyRetirementItem `json:"retirements" binding:"required,min=1,dive"`
}

// StrategyRetirementResult reports what happened to one strategy, so a bulk
// retirement is as explainable after the fact as StopSellAll's per-
// automation results are.
type StrategyRetirementResult struct {
	StrategyName       string `json:"strategy_name"`
	StrategyID         string `json:"strategy_id,omitempty"`
	AutomationsStopped int    `json:"automations_stopped"`
	PositionsClosed    int    `json:"positions_closed"`
	UsersNotified      int    `json:"users_notified"`
	Error              string `json:"error,omitempty"`
}

// RunStrategyRetirement pulls each named strategy off the marketplace
// (IsPublic false -- never a hard delete; strategyVisibleTo is what
// Create/GetById/GetPublic all gate on, so this alone both hides the
// strategy from the marketplace and blocks new deployments) and, for every
// automation that ever ran it, sells whatever it still holds via the same
// closeAutomationPositions path "Stop and close positions" and StopSellAll
// already use -- so the same live-mode and market-closed safety rules apply
// here too: a live position is never auto-liquidated, only reported to its
// owner.
//
// Every distinct user who has ever deployed the strategy -- running,
// already stopped, doesn't matter -- gets exactly one notification, in the
// caller-supplied wording for THAT strategy. Positions are attempted for
// every automation regardless of status (closeAutomationPositions itself
// no-ops when there's nothing held), so an automation a user had already
// stopped by hand but left holding paper shares still gets closed out here.
func RunStrategyRetirement(items []StrategyRetirementItem) []StrategyRetirementResult {
	results := make([]StrategyRetirementResult, 0, len(items))

	for _, item := range items {
		res := StrategyRetirementResult{StrategyName: item.StrategyName}

		var strat models.Strategy
		if err := database.DB.Where("name = ?", item.StrategyName).First(&strat).Error; err != nil {
			res.Error = "strategy not found: " + err.Error()
			results = append(results, res)
			continue
		}
		res.StrategyID = strat.ID.String()

		if err := database.DB.Model(&models.Strategy{}).Where("id = ?", strat.ID).
			Update("is_public", false).Error; err != nil {
			res.Error = "failed to unlist: " + err.Error()
			results = append(results, res)
			continue
		}

		var automations []models.Automation
		if err := database.DB.Preload("Strategy").Where("strategy_id = ?", strat.ID).Find(&automations).Error; err != nil {
			res.Error = "failed to load automations: " + err.Error()
			results = append(results, res)
			continue
		}

		notified := map[uuid.UUID]bool{}
		for _, auto := range automations {
			if auto.Status != models.AutomationStopped {
				if err := database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).
					Updates(map[string]any{"status": models.AutomationStopped, "halted_by_admin_at": nil}).Error; err != nil {
					if res.Error == "" {
						res.Error = fmt.Sprintf("failed to stop automation %s: %v", auto.ID, err)
					}
					continue
				}
				res.AutomationsStopped++
			}

			closed, closeErr := closeAutomationPositions(nil, auto)
			res.PositionsClosed += closed
			if closeErr != nil && res.Error == "" {
				res.Error = closeErr.Error()
			}

			if !notified[auto.UserID] {
				notified[auto.UserID] = true
				notify.Create(auto.UserID, "strategy_retired", item.Title, item.Body, "")
				res.UsersNotified++
			}
		}

		results = append(results, res)
	}

	return results
}

// RetireStrategies is the admin-triggered HTTP entry point for
// RunStrategyRetirement -- platform-admin only (see routes.go), audit-
// logged like every other bulk admin action in this file's neighbors
// (HaltAutomations, StopSellAll).
func (h *AdminHandler) RetireStrategies(c *gin.Context) {
	var req RetireStrategiesRequest
	if !bindJSON(c, &req) {
		return
	}

	results := RunStrategyRetirement(req.Retirements)

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminRetireStrategy, TargetType: "strategy", TargetID: "bulk",
		Summary: fmt.Sprintf("retired %d strategy(ies) from the marketplace", len(results)),
		After:   gin.H{"results": results},
	})

	c.JSON(http.StatusOK, gin.H{"results": results})
}

// ClosePendingPositionsForStrategy sells out whatever any automation on the
// named strategy still holds, regardless of automation status --
// closeAutomationPositions itself already no-ops on an automation with
// nothing held, and already sends its own accurate "N position(s) closed"
// (or "still open, market closed") notification per automation when it
// runs. This is deliberately NOT a call to RunStrategyRetirement: it
// doesn't touch Strategy.IsPublic (already set), doesn't stop an
// automation that isn't already stopped, and sends no notification of its
// own -- it exists for finishing a close that a prior RunStrategyRetirement
// call already attempted but couldn't complete (e.g. the market was closed
// at the time), without re-sending the "this strategy has been retired"
// notice a second time.
func ClosePendingPositionsForStrategy(strategyName string) (positionsClosed, automationsTouched int, err error) {
	var strat models.Strategy
	if err := database.DB.Where("name = ?", strategyName).First(&strat).Error; err != nil {
		return 0, 0, err
	}

	var automations []models.Automation
	if err := database.DB.Preload("Strategy").Where("strategy_id = ?", strat.ID).Find(&automations).Error; err != nil {
		return 0, 0, err
	}

	for _, auto := range automations {
		closed, _ := closeAutomationPositions(nil, auto)
		positionsClosed += closed
		if closed > 0 {
			automationsTouched++
		}
	}
	return positionsClosed, automationsTouched, nil
}
