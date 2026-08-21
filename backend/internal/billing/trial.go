// Package billing owns the trial-window/usage-cap logic that gates
// continued paper-trading access once a new account's free trial runs out
// -- SPEC.md's own words: "Paper trading is the trial hook, but capped...
// a 7-day window, a reduced strategy count, and a capped number of trades
// (exact numbers TBD)... specifically so the trial doesn't expose enough
// of a strategy's signal for someone to copy it into manual trades on
// their own broker and never come back."
//
// Deliberately reads only data this app already records (models.Profile.
// CreatedAt as the trial start, models.Automation/models.Trade counts) --
// no new tracking added just to feed this, the same restraint
// internal/surveillance and internal/recommend's own doc comments describe.
//
// Every check here is a no-op unless featureflags.FlagPaidTrial is on --
// unlike requirePhase2Gate's "admin always bypasses" shape, THIS flag
// deliberately has no admin exemption: the whole point of an admin being
// able to flip it on is to test the caps actually trigger (on their own
// account or a second test account), not to be exempt from them. Toggle it
// back off once satisfied; every real (non-admin) account is unaffected
// either way until an admin turns it on for real.
package billing

import (
	"flowtrade/internal/database"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/models"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	// TrialWindowDays is SPEC.md's "7-day window".
	TrialWindowDays = 7
	// MaxTrialStrategies is SPEC.md's "reduced strategy count" -- how many
	// DISTINCT strategies a trial account may have automations deployed
	// for at once (paper mode only). Chosen to comfortably cover trying
	// out more than one family (SPEC's own six marketplace families)
	// without giving away a full portfolio's worth of signal for free.
	MaxTrialStrategies = 2
	// MaxTrialTrades is SPEC.md's "capped number of trades" -- total
	// PAPER trades (buy side only, see below) an account may execute
	// during the trial window before needing a subscription to continue.
	MaxTrialTrades = 20
)

// HasActiveSubscription reports whether userID currently has a Razorpay
// subscription in an active-equivalent state. "active" and "authenticated"
// (Razorpay's own states -- authenticated means the customer approved the
// mandate but the first charge hasn't landed yet) both count: a customer
// who just completed checkout shouldn't be capped again before their first
// webhook-confirmed charge arrives.
func HasActiveSubscription(userID uuid.UUID) bool {
	var count int64
	database.DB.Model(&models.Subscription{}).
		Where("user_id = ? AND status IN ?", userID, []string{"active", "authenticated"}).
		Count(&count)
	return count > 0
}

// trialExpired reports whether userID's 7-day window has run out. Trial
// start is models.Profile.CreatedAt -- no separate "trial started at"
// field needed, since a profile is created at registration and nothing
// ever resets it.
func trialExpired(userID uuid.UUID) bool {
	var profile models.Profile
	if err := database.DB.Select("created_at").Where("id = ?", userID).First(&profile).Error; err != nil {
		// Unable to look up the profile at all -- fail open (not expired)
		// rather than locking someone out of their own account over a
		// transient DB read failure on a check that isn't even active
		// unless an admin has deliberately turned the flag on to test it.
		return false
	}
	return time.Since(profile.CreatedAt) > TrialWindowDays*24*time.Hour
}

// CheckAutomationLimit gates deploying a NEW paper automation -- refused
// once the trial window has expired, or once MaxTrialStrategies distinct
// strategies are already running, unless a subscription is active. Live
// automations are never checked here: KYC/broker/SEBI gates already cover
// that path, and live deployment was never the free trial's product.
func CheckAutomationLimit(userID uuid.UUID, strategyID uuid.UUID, mode string) (blocked bool, reason string) {
	if !featureflags.Enabled(featureflags.FlagPaidTrial) || mode != "paper" {
		return false, ""
	}
	if HasActiveSubscription(userID) {
		return false, ""
	}
	if trialExpired(userID) {
		return true, fmt.Sprintf("Your %d-day free trial has ended -- subscribe to keep deploying automations.", TrialWindowDays)
	}

	var distinctStrategies int64
	database.DB.Model(&models.Automation{}).
		Where("user_id = ? AND mode = ? AND strategy_id != ?", userID, "paper", strategyID).
		Distinct("strategy_id").Count(&distinctStrategies)
	if distinctStrategies >= MaxTrialStrategies {
		return true, fmt.Sprintf("Your free trial is limited to %d strategies at once -- subscribe to deploy more.", MaxTrialStrategies)
	}
	return false, ""
}

// CheckTradeLimit gates placing a NEW MANUAL paper buy trade -- refused
// once MaxTrialTrades paper trades already exist for this account, or the
// trial window has expired, unless a subscription is active. The count
// itself includes automation fills as well as manual trades (both reveal
// the same signal, so both count against the ceiling), but the ENFORCEMENT
// point is manual trade placement only -- an already-running automation is
// never interrupted mid-tick by this check; CheckAutomationLimit's
// strategy-count cap is what bounds automated signal exposure instead.
// Deliberately not enforced inside the live engine tick loop: rejecting a
// scheduled fill asynchronously, after a strategy's own entry/exit signal
// already fired, would leave that strategy in a state its own logic never
// accounted for -- a synchronous 403 on a direct user action doesn't have
// that problem. Sell-side is never checked -- see phoneNotVerified/
// activeRestriction's shared "reducing risk is never blocked" posture in
// api/handlers: hitting this cap must never trap an existing paper
// position open.
func CheckTradeLimit(userID uuid.UUID) (blocked bool, reason string) {
	if !featureflags.Enabled(featureflags.FlagPaidTrial) {
		return false, ""
	}
	if HasActiveSubscription(userID) {
		return false, ""
	}
	if trialExpired(userID) {
		return true, fmt.Sprintf("Your %d-day free trial has ended -- subscribe to keep trading.", TrialWindowDays)
	}

	var tradeCount int64
	database.DB.Model(&models.Trade{}).Where("user_id = ? AND mode = ?", userID, "paper").Count(&tradeCount)
	if tradeCount >= MaxTrialTrades {
		return true, fmt.Sprintf("Your free trial is limited to %d paper trades -- subscribe to keep trading.", MaxTrialTrades)
	}
	return false, ""
}
