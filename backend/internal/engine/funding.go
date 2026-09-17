package engine

import (
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// investableCash is how much of a portfolio's cash a NEW position could
// actually consume: cash above the configured reserve floor. This is the
// same quantity internal/risk/exposure.go computes as availableAboveFloor,
// recomputed here for a different purpose -- there it decides one signal,
// here it decides whether the automation should generate entry signals at
// all this evaluation.
func investableCash(p models.Portfolio, rs models.RiskSetting) float64 {
	value := p.Cash + p.EquityValue
	floor := value * (rs.CashReservePct / 100)
	return p.Cash - floor
}

// checkEntryFunding decides whether this automation may open or add to
// positions right now, and returns the reason when it may not.
//
// The behaviour this implements: once the automation can no longer fund even
// the smallest permissible order, the engine stops *trying*. Previously each
// evaluation still pushed every candidate through the Risk Engine, which
// dutifully rejected each one and wrote an order row, a risk event, and a
// notification per symbol per evaluation -- so an automation that had simply
// run out of money generated far more visible activity than one that was
// trading normally. On this database that was 5,279 rejected orders against
// 190 fills, essentially all of them the capital-slice case below.
//
// Two independent ways to be out of money, both checked because they fail
// differently:
//
//   - The automation's own capital slice (risk.CheckRiskBudget). Each
//     automation is allocated a fixed amount at deploy time; once its net
//     buys reach that, it is done adding regardless of how much cash the
//     account has, because other automations share that same balance.
//   - The account's actual cash, above the configured reserve floor. This is
//     the harder limit -- no amount of unused allocation can be spent if the
//     money isn't there.
//
// Exits are deliberately NOT gated by either. Selling is how a starved
// automation gets its balance back, and a stop-loss that can't fire because
// the account is out of cash would turn a funding problem into an unbounded
// loss. So the halt is on new risk only, and it lifts by itself on the next
// evaluation once a sale (or more capital) restores the balance.
func checkEntryFunding(auto models.Automation, portfolio models.Portfolio, rs models.RiskSetting) (allowed bool, reason string) {
	if auto.Capital > 0 {
		_, remainingBudget, _ := risk.CheckRiskBudget(risk.EvalRequest{Automation: auto})
		if remainingBudget < risk.MinTradableNotional {
			return false, fmt.Sprintf(
				"This automation has deployed its full allocated capital of Rs.%.2f (Rs.%.2f left, below the Rs.%.0f minimum order size). No new positions until it frees capital by exiting, or you raise its allocation; existing positions can still be exited.",
				auto.Capital, remainingBudget, risk.MinTradableNotional)
		}
	}

	available := investableCash(portfolio, rs)
	if available >= risk.MinTradableNotional {
		return true, ""
	}
	if portfolio.Cash <= 0 {
		return false, fmt.Sprintf(
			"Account balance is exhausted (Rs.%.2f cash). No new positions will be opened until a sale or deposit restores the balance; existing positions can still be exited.",
			portfolio.Cash)
	}
	return false, fmt.Sprintf(
		"Only Rs.%.2f of the Rs.%.2f cash balance is investable after the %.1f%% cash reserve, which is below the Rs.%.0f minimum order size. No new positions will be opened until the balance recovers; existing positions can still be exited.",
		available, portfolio.Cash, rs.CashReservePct, risk.MinTradableNotional)
}

// applyEntryHalt records a transition into or out of the funding halt.
//
// Writes only on a CHANGE of state, which is what makes this safe to call on
// every evaluation: a halt that persists for a week produces one order-book
// note, one risk event, and one notification, not one per evaluation. The
// stored reason on the automation is what the UI reads to explain the paused
// badge, satisfying CLAUDE.md's rule that a stopped automation always has a
// queryable reason attached.
func applyEntryHalt(auto *models.Automation, halted bool, reason string, now time.Time) {
	wasHalted := auto.EntriesHaltedAt != nil

	switch {
	case halted && !wasHalted:
		auto.EntriesHaltedReason = reason
		auto.EntriesHaltedAt = &now
		database.DB.Model(auto).Updates(map[string]interface{}{
			"entries_halted_reason": reason,
			"entries_halted_at":     now,
		})
		recordFundingEvent(*auto, "warn", "halted", reason)
		notify.Create(auto.UserID, "automation_paused",
			fmt.Sprintf("%s: new trades paused -- insufficient balance", auto.Strategy.Name), reason, "")
		zap.L().Warn("engine: entries halted for automation, insufficient balance",
			zap.String("automation_id", auto.ID.String()), zap.String("reason", reason))

	case !halted && wasHalted:
		resumed := fmt.Sprintf("Balance recovered -- %s can open new positions again.", auto.Strategy.Name)
		auto.EntriesHaltedReason = ""
		auto.EntriesHaltedAt = nil
		database.DB.Model(auto).Updates(map[string]interface{}{
			"entries_halted_reason": "",
			"entries_halted_at":     nil,
		})
		recordFundingEvent(*auto, "info", "resumed", resumed)
		notify.Create(auto.UserID, "automation_resumed",
			fmt.Sprintf("%s: new trades resumed", auto.Strategy.Name), resumed, "")

	case halted && wasHalted && reason != auto.EntriesHaltedReason:
		// Still halted, but for a materially different reason (e.g. "below the
		// minimum order size" became "balance exhausted"). Update the stored
		// text so the UI isn't showing a stale explanation, without
		// re-notifying -- the user already knows entries are paused.
		auto.EntriesHaltedReason = reason
		database.DB.Model(auto).Update("entries_halted_reason", reason)
	}
}

// recordFundingEvent writes the halt/resume transition to the same
// risk_events table every other engine decision lands in, so "why did this
// automation stop trading" is answerable from one place.
func recordFundingEvent(auto models.Automation, severity, decision, reason string) {
	database.DB.Create(&models.RiskEvent{
		ID:            uuid.New(),
		UserID:        auto.UserID,
		AutomationID:  &auto.ID,
		Kind:          "FundingGate",
		Severity:      severity,
		RuleTriggered: "insufficient_balance",
		Decision:      decision,
		Reason:        reason,
		Payload:       "{}",
	})
}

// splitTargets separates a strategy's targets into the ones that reduce or
// close a position and the ones that open or add to one.
//
// Exits are executed first (see the call sites in engine.go/live.go) for two
// reasons: cash freed by a sale becomes available to the entries in the same
// evaluation, and an exit must never be starved by an entry cap or a funding
// halt that precedes it in the target list.
func splitTargets(targets []TargetPosition, positions map[string]models.Position) (exits, entries []TargetPosition) {
	for _, t := range targets {
		// A signal-only reference series can never become an order, whatever
		// a strategy asks for. These are real US index bars collected purely
		// as a rule INPUT (see marketdata.ReferenceSeriesList) and are not
		// instruments this platform can buy at all -- the manual-order path
		// already rejects them via marketdata.SymbolMap, and this is the
		// matching guard on the automated path. Enforced centrally rather
		// than trusted to each strategy, because the cost of one strategy
		// getting it wrong is an order for something that doesn't trade here.
		if marketdata.IsReferenceSeries(t.Symbol) {
			zap.L().Error("engine: strategy emitted a target for a signal-only reference series, refusing it",
				zap.String("symbol", t.Symbol), zap.String("rule", t.TriggeredRule))
			continue
		}

		_, held := positions[t.Symbol]
		if t.TargetWeight <= 0 && held {
			exits = append(exits, t)
			continue
		}
		if t.TargetWeight <= 0 {
			// Weight 0 for something not held is a no-op the Risk Engine would
			// classify as "already at target" -- dropped here so it doesn't
			// consume an entry slot or a journal row.
			continue
		}
		entries = append(entries, t)
	}
	return exits, entries
}

// orderTargets assembles the final ordered list of targets a tick should
// actually act on: every exit first, always, then entries -- but only when
// entries are currently allowed at all. Pulled out of engine.go's and
// live.go's tick loops (which had built this inline, identically, in two
// places) so the gating logic can't drift between them the way the two
// loops' rebalance-gating logic once did (see
// flowtrade_backtest_rebalance_gating_bugfix memory for that history) --
// and so it's a plain function testable without either loop's DB/broker/
// strategy-registry dependencies. cooling is the caller's own
// symbolsInCooldown(...) result, passed in rather than computed here, to
// keep this function free of any database access.
//
// !suspended is the load-bearing addition (2026-09-17): a suspended
// automation's strategy still runs in full every tick (its exits must keep
// working -- "existing positions can still be exited" is the whole point
// of suspension over a hard stop), so without this check every entry it
// still proposed was individually submitted to risk.Validate just to be
// told "strategy_suspended" one symbol at a time. That rejection
// notification dedupes per (automation, symbol, rule) per DAY, not per
// automation, so a suspended automation whose strategy ranges across many
// symbols could generate a fresh notification for every new symbol it
// tried, all day, every day it stayed suspended. Traced 619 of one day's
// ~870 trade_rejected notifications to exactly this, across 5 suspended
// automations proposing entries across 50 symbols between them. Skipping
// entries here is strictly more correct than generating and then rejecting
// them: the risk engine's own strategy_suspended gate was never actually
// protecting anything this check couldn't already prevent for free.
func orderTargets(targets []TargetPosition, positions map[string]models.Position, entriesAllowed, suspended bool, cooling map[string]bool, entryCap int) (ordered []TargetPosition, entryStart int) {
	exits, entries := splitTargets(targets, positions)
	ordered = exits
	entryStart = len(exits)
	if !entriesAllowed || suspended {
		return ordered, entryStart
	}
	opened := 0
	for _, e := range entries {
		if _, held := positions[e.Symbol]; !held {
			if cooling[e.Symbol] {
				continue // traded too recently -- see defaultSymbolCooldownMinutes
			}
			if entryCap > 0 && opened >= entryCap {
				break // build into the rest on later evaluations
			}
			opened++
		}
		ordered = append(ordered, e)
	}
	return ordered, entryStart
}

// targetsSymbol reports whether the strategy already produced its own
// target for symbol this tick -- used by the forced-lot-stop-loss merge in
// engine.go's tick loop so it never overrides or duplicates an opinion the
// strategy already has about that symbol, forced or not.
func targetsSymbol(targets []TargetPosition, symbol string) bool {
	for _, t := range targets {
		if t.Symbol == symbol {
			return true
		}
	}
	return false
}
