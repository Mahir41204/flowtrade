// Package notify is the single entry point for creating a
// models.Notification row. Every notification-worthy event in this app
// (trade executed, order rejected, automation paused, broker connected, ...)
// used to call database.DB.Create(&models.Notification{...}) directly from
// ~7 different call sites scattered across engine, risk, and api/handlers.
// That worked, but it meant there was no single place to hook additional
// delivery channels (email, webhook -- see internal/alerts) into: adding one
// would have meant editing all seven call sites again. Routing every one of
// them through Create here instead means alerts only needs to hook in once.
package notify

import (
	"ruleforge/internal/alerts"
	"ruleforge/internal/database"
	"ruleforge/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Create writes the in-app notification and fans out to any additional
// channels the user has enabled for this Kind (see internal/alerts.Dispatch).
// Best-effort by design, matching every call site this replaces: a
// notification failing to send must never fail the request/tick that
// triggered it, so errors are logged, not returned.
func Create(userID uuid.UUID, kind, title, body, meta string) {
	if meta == "" {
		// jsonb has no DB default -- Go's zero-value "" isn't valid JSON,
		// so Create() would 500 on this column without it (the same
		// pitfall every call site this replaces used to route around
		// individually; see models.Order.RiskEval for the same issue).
		meta = "{}"
	}

	n := models.Notification{
		ID:     uuid.New(),
		UserID: userID,
		Kind:   kind,
		Title:  title,
		Body:   body,
		Meta:   meta,
	}
	if err := database.DB.Create(&n).Error; err != nil {
		zap.L().Error("notify: failed to create notification",
			zap.String("kind", kind), zap.String("user_id", userID.String()), zap.Error(err))
		return
	}

	// Async: an unreachable SMTP relay or webhook endpoint must never make
	// the tick loop or an HTTP handler wait on it.
	go alerts.Dispatch(n)
}
