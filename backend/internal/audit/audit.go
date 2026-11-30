// Package audit is the single write path for models.AuditLog -- the
// append-only "who did what" record CLAUDE.md requires and this codebase
// previously had no table for at all.
//
// Every privileged action went unrecorded before this: an admin could halt
// every automation on the platform, mark a strategy SEBI-registered (which
// is one of the gates on real-money deployment), change a strategy's minimum
// capital, or approve a KYC submission, and nothing anywhere recorded who
// did it or when. Changes to a user's own risk limits were equally invisible,
// which matters because "the daily loss cap was raised to 20% an hour before
// the loss" is exactly the kind of question an incident review has to be able
// to answer.
//
// Writes are best-effort in the sense that a failure is logged rather than
// returned -- an audit write must never be the reason a legitimate action
// fails -- but a failure IS logged at error level, because a silently
// missing audit row is its own incident.
package audit

import (
	"encoding/json"
	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Action constants. Stable dotted verbs -- these end up in queries and
// dashboards, so they're defined once here rather than typed as literals at
// each call site.
const (
	ActionAdminHaltAutomations       = "admin.automations.halt_all"
	ActionAdminResumeAutomations     = "admin.automations.resume_all"
	ActionAdminHaltUser              = "admin.automations.halt_user"
	ActionAdminResumeUser            = "admin.automations.resume_user"
	ActionAdminSEBIFile              = "admin.strategy.sebi_registration_filed"
	ActionAdminSEBIRevoke            = "admin.strategy.sebi_registration_revoked"
	ActionAdminMinCapital            = "admin.strategy.min_capital"
	ActionAdminFuturesCapable        = "admin.strategy.futures_capable"
	ActionAdminKYCReview             = "admin.kyc.review"
	ActionAdminFlattenAll            = "admin.trading.flatten_all"
	ActionAdminRestrictionImpose     = "admin.user.restriction_imposed"
	ActionAdminRestrictionLift       = "admin.user.restriction_lifted"
	ActionAdminAlertAcknowledge      = "admin.alert.acknowledge"
	ActionAdminAlertTestRaised       = "admin.alert.test_raised"
	ActionAdminBacktestRecompute     = "admin.backtest.recompute"
	ActionAdminScopeGrant            = "admin.scope.grant"
	ActionAdminScopeRevoke           = "admin.scope.revoke"
	ActionAdminFeatureFlagSet        = "admin.feature_flag.set"
	ActionAdminRetireStrategy        = "admin.strategy.retire"
	ActionAdminStrategyReportResolve = "admin.strategy.report_resolved"
	ActionAdminAuditLogExport        = "admin.audit_log.export"
	ActionAdminEmailTest             = "admin.email.test"
	ActionBillingSubscriptionEvent   = "billing.subscription.event"
	ActionRiskSettingsUpdate         = "risk.settings.update"
	ActionAutomationCapital          = "automation.capital.update"
	ActionAutomationConfig           = "automation.config.update"
	ActionPortfolioDeposit           = "portfolio.deposit"
	ActionAutomationDelete           = "automation.delete"
	ActionAutomationStatus           = "automation.status.update"
	// ActionAutomationSell renames what used to be recorded as
	// "automation.realize" -- kept as a new string rather than editing the
	// old one so historical rows stay an honest record of what was actually
	// written at the time (CLAUDE.md's append-only rule), not a claim that
	// this name was always in use.
	ActionAutomationSell                = "automation.sell"
	ActionAutomationStopSellAll         = "automation.stop_sell_all"
	ActionBrokerDisconnect              = "broker.disconnect"
	ActionBrokerUnknownSubmissionLinked = "broker.unknown_submission.linked"
	ActionAuthLogoutAll                 = "auth.logout_all_sessions"
	ActionAuthEmailVerified             = "auth.email.verified"
	ActionAuthPasswordReset             = "auth.password.reset"
	ActionAuthMFAEnabled                = "auth.mfa.enabled"
	ActionAuthMFADisabled               = "auth.mfa.disabled"
	// ActionUserDataExport/ActionUserAccountClosed cover the two DPDP
	// self-serve endpoints (handlers.GetDataExport/CloseAccount) -- a
	// user's own data-rights action against their own account, same
	// actor-recording shape as every other audit.Record call here.
	ActionUserDataExport    = "user.data.export"
	ActionUserAccountClosed = "user.account.closed"
)

// Entry is the caller-facing shape. Before/After take arbitrary values and
// are marshalled here so call sites don't each repeat the json.Marshal +
// empty-object-fallback dance jsonb columns need.
type Entry struct {
	Action     string
	TargetType string
	TargetID   string
	Summary    string
	Before     any
	After      any
}

// Record writes an audit row, taking actor identity and request metadata
// from the gin context (both set by middleware.JWTAuth).
func Record(c *gin.Context, e Entry) {
	var actorID *uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		if id, ok := v.(uuid.UUID); ok {
			actorID = &id
		}
	}
	role, _ := c.Get("role")
	roleStr, _ := role.(string)

	write(actorID, roleStr, e, c.ClientIP(), c.Request.UserAgent())
}

// RecordSystem writes an audit row for an action taken by a background job
// rather than a request -- no actor, no IP.
func RecordSystem(e Entry) {
	write(nil, "system", e, "", "")
}

func write(actorID *uuid.UUID, actorRole string, e Entry, ip, userAgent string) {
	if database.DB == nil {
		return
	}
	row := models.AuditLog{
		ID:          uuid.New(),
		ActorUserID: actorID,
		ActorRole:   actorRole,
		Action:      e.Action,
		TargetType:  e.TargetType,
		TargetID:    e.TargetID,
		Summary:     e.Summary,
		Before:      toJSON(e.Before),
		After:       toJSON(e.After),
		IPAddress:   ip,
		UserAgent:   truncate(userAgent, 512),
	}
	if err := database.DB.Create(&row).Error; err != nil {
		zap.L().Error("audit: failed to write audit log row",
			zap.String("action", e.Action), zap.String("target_id", e.TargetID), zap.Error(err))
	}
}

// toJSON renders a value for a jsonb column. Returns "{}" rather than "" for
// nil or an unmarshallable value -- Postgres rejects an empty string as
// invalid json (SQLSTATE 22P02), the same pitfall models.Order.RiskEval
// documents.
func toJSON(v any) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 {
		return "{}"
	}
	return string(b)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
