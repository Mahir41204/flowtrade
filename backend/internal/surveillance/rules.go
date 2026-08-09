// Package surveillance periodically scans real recorded activity -- risk
// decisions, fills, admin-visible auto-suspensions, broker connect/
// disconnect events -- for patterns worth a human looking at. Every rule
// here reads data this app was ALREADY recording (models.RiskEvent,
// models.Trade, models.AuditLog) before this package existed; nothing new
// is tracked just to feed this. Deliberately rule-based and explainable
// rather than any kind of scoring/ML model, matching this codebase's
// existing posture (see the Strategy engine, the Risk Engine itself):
// every finding names the exact rule, the exact numbers, and the exact
// window that triggered it, the same way a RiskEvent's own RuleTriggered
// field does.
package surveillance

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Finding is one rule's verdict for one user. Rule is a short, stable slug
// (used for deduplication -- see Scheduler.sweep) distinct from Title,
// which is the human-facing headline.
type Finding struct {
	Rule     string
	Title    string
	Body     string
	Severity string // "warning" | "critical" -- mirrors models.OpsAlert.Severity
}

// rapidRejectionThreshold/Window: a well-behaved automation rarely gets
// rejected at all (the Risk Engine sizes down before refusing outright --
// see risk.Validate). This many outright rejections this close together
// reads as either a misconfigured automation hammering the same blocked
// trade every tick, or someone probing the Risk Engine's limits by hand.
const (
	rapidRejectionThreshold = 8
	rapidRejectionWindow    = 1 * time.Hour
)

func checkRapidRejections(userID uuid.UUID) *Finding {
	var count int64
	since := time.Now().Add(-rapidRejectionWindow)
	database.DB.Model(&models.RiskEvent{}).
		Where("user_id = ? AND decision = ? AND created_at >= ?", userID, "rejected", since).
		Count(&count)
	if count < rapidRejectionThreshold {
		return nil
	}
	return &Finding{
		Rule:  "rapid_rejections",
		Title: "Unusually many rejected orders",
		Body: fmt.Sprintf(
			"%d orders were rejected by the Risk Engine in the last hour -- most accounts see very few rejections at all, since sizing normally adjusts before a trade is refused outright. This could mean an automation is misconfigured and repeatedly hitting the same limit, or someone is probing the account's risk limits by hand.",
			count),
		Severity: models.AlertSeverityWarning,
	}
}

// tradeVelocityThreshold/Window: a retail account running a handful of
// daily-bar strategies (this platform's entire catalog -- see
// engine.StrategyRegistry) has no legitimate reason to fill dozens of
// trades in one day. This is a volume check, not a P&L one -- it fires the
// same whether the trades are winning or losing.
const (
	tradeVelocityThreshold = 40
	tradeVelocityWindow    = 24 * time.Hour
)

func checkTradeVelocity(userID uuid.UUID) *Finding {
	var count int64
	since := time.Now().Add(-tradeVelocityWindow)
	database.DB.Model(&models.Trade{}).
		Where("user_id = ? AND executed_at >= ?", userID, since).
		Count(&count)
	if count < tradeVelocityThreshold {
		return nil
	}
	return &Finding{
		Rule:  "trade_velocity",
		Title: "Unusually high trade volume",
		Body: fmt.Sprintf(
			"%d trades filled for this account in the last 24 hours -- well above what any of this platform's daily-bar strategies (see the marketplace) would normally generate on their own. Worth checking whether an automation is misbehaving (e.g. flapping between two positions) or manual trading is unusually active.",
			count),
		Severity: models.AlertSeverityWarning,
	}
}

// repeatedSuspensionThreshold/Window: ONE drawdown auto-suspension is
// already an OpsAlert on its own (see risk.CheckAndUpdateSuspension) --
// this rule is about the PATTERN of it happening again and again, which a
// single alert per incident doesn't surface. Kind "StrategyPaused" +
// Decision "suspended" is exactly what that function records.
const (
	repeatedSuspensionThreshold = 3
	repeatedSuspensionWindow    = 7 * 24 * time.Hour
)

func checkRepeatedAutoSuspensions(userID uuid.UUID) *Finding {
	var count int64
	since := time.Now().Add(-repeatedSuspensionWindow)
	database.DB.Model(&models.RiskEvent{}).
		Where("user_id = ? AND kind = ? AND decision = ? AND created_at >= ?",
			userID, "StrategyPaused", "suspended", since).
		Count(&count)
	if count < repeatedSuspensionThreshold {
		return nil
	}
	return &Finding{
		Rule:  "repeated_auto_suspensions",
		Title: "Automations repeatedly hitting their drawdown limit",
		Body: fmt.Sprintf(
			"%d of this account's automations have been auto-suspended for breaching their drawdown limit in the past 7 days. One suspension is a risk control doing its job; this many suggests either a strategy that's a poor fit for its risk settings, or risk settings that were never tuned to the strategy.",
			count),
		Severity: models.AlertSeverityWarning,
	}
}

// brokerChurnThreshold/Window: matches the real incident this rule was
// modeled on -- a genuine user connect/disconnect/reconnect cycle within
// minutes (see the MO1001 "Invalid User Id, Api Key" investigation). Most
// accounts disconnect a broker rarely, if ever; this many disconnects
// close together is either a confused user repeatedly retrying a broken
// connection, or credential/account probing.
const (
	brokerChurnThreshold = 3
	brokerChurnWindow    = 24 * time.Hour
)

func checkBrokerChurn(userID uuid.UUID) *Finding {
	var count int64
	since := time.Now().Add(-brokerChurnWindow)
	database.DB.Model(&models.AuditLog{}).
		Where("actor_user_id = ? AND action = ? AND created_at >= ?", userID, "broker.disconnect", since).
		Count(&count)
	if count < brokerChurnThreshold {
		return nil
	}
	return &Finding{
		Rule:  "broker_churn",
		Title: "Repeated broker disconnects",
		Body: fmt.Sprintf(
			"This account has disconnected a broker connection %d times in the last 24 hours. Occasionally reconnecting after a lapsed session is normal; this much churn is worth a look -- either the user is stuck in a broken reconnect loop, or the pattern is worth confirming isn't credential probing.",
			count),
		Severity: models.AlertSeverityWarning,
	}
}

// checks is every rule this package runs, in the order findings are
// reported. Adding a new rule means writing one function with this
// signature and appending it here -- nothing else in this package changes.
var checks = []func(uuid.UUID) *Finding{
	checkRapidRejections,
	checkTradeVelocity,
	checkRepeatedAutoSuspensions,
	checkBrokerChurn,
}

// findingsFor runs every rule against one user and returns whatever fired.
func findingsFor(userID uuid.UUID) []Finding {
	var out []Finding
	for _, check := range checks {
		if f := check(userID); f != nil {
			out = append(out, *f)
		}
	}
	return out
}
