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
	"flowtrade/internal/alerts"
	"flowtrade/internal/database"
	"flowtrade/internal/models"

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

	enqueueDispatch(n)
}

// ---------------------------------------------------------------------------
// BOUNDED FAN-OUT
// ---------------------------------------------------------------------------
// Dispatch used to be `go alerts.Dispatch(n)` -- one unbounded goroutine per
// notification, each doing a database read plus a webhook POST (up to 5s) and
// an SMTP round trip. That is fine at a trickle and pathological in a burst,
// and bursts are exactly this system's failure mode: a stuck risk condition
// can reject every candidate for every automation on a tick. Thousands of
// concurrent goroutines then compete for a 100-connection database pool, so
// the notification fan-out starves the engine that produced it.
//
// A fixed worker pool behind a buffered queue bounds both concurrency and
// memory. When the queue is full the notification is dropped from the FAN-OUT
// only -- the models.Notification row is already committed, so the in-app bell
// is unaffected and nothing is lost from the record; only the email/webhook
// copy of a message during a flood is skipped, which is the right thing to
// shed under load.
// ---------------------------------------------------------------------------

const (
	dispatchWorkers   = 8
	dispatchQueueSize = 512
)

var dispatchQueue = func() chan models.Notification {
	q := make(chan models.Notification, dispatchQueueSize)
	for i := 0; i < dispatchWorkers; i++ {
		go func() {
			for n := range q {
				// Recovered rather than left to crash the whole process -- an
				// unhandled panic in ANY goroutine terminates the entire Go
				// program, not just this one dispatch worker.
				func(n models.Notification) {
					defer func() {
						if r := recover(); r != nil {
							zap.L().Error("notify: dispatch panicked, recovered",
								zap.Any("panic", r), zap.String("kind", n.Kind), zap.String("user_id", n.UserID.String()))
						}
					}()
					alerts.Dispatch(n)
				}(n)
			}
		}()
	}
	return q
}()

func enqueueDispatch(n models.Notification) {
	select {
	case dispatchQueue <- n:
	default:
		zap.L().Warn("notify: alert dispatch queue is full, skipping external delivery for this notification "+
			"(the in-app notification itself was saved)",
			zap.String("kind", n.Kind), zap.String("user_id", n.UserID.String()))
	}
}
