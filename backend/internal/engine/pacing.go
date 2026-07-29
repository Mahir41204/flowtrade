package engine

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Every strategy in this app makes its decisions from DAILY bars (see
// dailyBarInterval and buildUniverseCandles). Re-running one against the
// same daily series every 8 seconds cannot produce new information -- it
// only produces new orders, which is exactly the "too many trades" symptom.
// The three limits below bound trade frequency at three different scopes,
// and each is overridable per strategy through Strategy.Config so a genuinely
// faster strategy can opt out without weakening the defaults for everything
// else.
const (
	// defaultMinDecisionMinutes is how long an automation must wait between
	// two evaluations, floor-applied even to strategies that declare
	// themselves event-driven (StrategyResult.RebalanceIntervalMinutes == 0,
	// e.g. RSI2MeanReversion and DonchianBreakout). Those were previously
	// evaluated -- and allowed to act -- on every single 8s tick, ~450 times
	// per trading hour against a series that updates once a day.
	defaultMinDecisionMinutes = 15

	// defaultSymbolCooldownMinutes stops an automation re-opening a position
	// in a symbol it just traded. Guards against buy/sell/buy churn in one
	// name when a signal sits right on its threshold and flips between
	// evaluations. Applies to NEW exposure only -- an exit is never delayed
	// by it (see entriesInCooldown's call site), because trapping a position
	// to enforce a pacing rule would be a far worse failure than a churned
	// entry.
	defaultSymbolCooldownMinutes = 60

	// defaultMaxNewEntriesPerTick caps how many brand-new positions a single
	// evaluation may open. A ranking strategy that suddenly likes 20 names
	// should build into them over successive evaluations rather than fire 20
	// orders at once and have most rejected once capital runs out.
	defaultMaxNewEntriesPerTick = 5
)

// decisionInterval is the minimum gap between two evaluations of this
// automation. Config key: "minDecisionMinutes" (0 disables the floor
// entirely, for a strategy that genuinely needs every tick).
func decisionInterval(cfg StrategyConfig) time.Duration {
	m := cfg.Int("minDecisionMinutes", defaultMinDecisionMinutes)
	if m < 0 {
		m = 0
	}
	return time.Duration(m) * time.Minute
}

// symbolCooldown is how long after trading a symbol this automation must
// wait before opening new exposure to it again. Config key:
// "symbolCooldownMinutes" (0 disables).
func symbolCooldown(cfg StrategyConfig) time.Duration {
	m := cfg.Int("symbolCooldownMinutes", defaultSymbolCooldownMinutes)
	if m < 0 {
		m = 0
	}
	return time.Duration(m) * time.Minute
}

// maxNewEntries caps brand-new positions opened in one evaluation. Config
// key: "maxNewEntriesPerTick" (0 or less means uncapped).
func maxNewEntries(cfg StrategyConfig) int {
	n := cfg.Int("maxNewEntriesPerTick", defaultMaxNewEntriesPerTick)
	if n <= 0 {
		return 0
	}
	return n
}

// dueForEvaluation reports whether enough time has passed since this
// automation was last evaluated. LastTickAt is written once per evaluation
// (not once per 8s loop iteration), so it is exactly "when this automation
// last looked at the market".
func dueForEvaluation(auto models.Automation, cfg StrategyConfig, now time.Time) bool {
	interval := decisionInterval(cfg)
	if interval <= 0 || auto.LastTickAt == nil {
		return true
	}
	return now.Sub(*auto.LastTickAt) >= interval
}

// symbolsInCooldown returns the symbols this automation has traded recently
// enough that new exposure to them is still on hold.
func symbolsInCooldown(automationID uuid.UUID, window time.Duration, now time.Time) map[string]bool {
	out := map[string]bool{}
	if window <= 0 {
		return out
	}
	var symbols []string
	database.DB.Model(&models.Trade{}).
		Where("automation_id = ? AND executed_at > ?", automationID, now.Add(-window)).
		Distinct().Pluck("symbol", &symbols)
	for _, s := range symbols {
		out[s] = true
	}
	return out
}

// rejectionKey is the idempotency key for a rejected engine order.
//
// Deliberately coarser than idempotencyKey's per-nanosecond scope: it
// buckets by calendar day and by the rule that fired, so a condition that
// stays true all day (a cash floor that hasn't moved, a sector already at
// its cap) records ONE rejected order rather than a fresh row on every
// evaluation. The full per-evaluation detail is not lost -- it still lands
// in strategy_decisions (the trade journal) and risk_events, which are the
// append-only records meant to carry it. What this stops is the order book
// -- the thing the user actually reads -- filling with hundreds of copies of
// the same rejection.
func rejectionKey(automationID uuid.UUID, symbol, side, rule string, now time.Time) string {
	if rule == "" {
		rule = "unspecified"
	}
	return fmt.Sprintf("engine-reject:%s:%s:%s:%s:%s",
		automationID, symbol, side, rule, now.Format("2006-01-02"))
}
