package risk

import (
	"encoding/json"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"go.uber.org/zap"

	"github.com/google/uuid"
)

// CheckKillSwitch implements Section 12.2 Step 4 (Emergency Stop / Kill
// Switch Check, Section 4.9). It is deliberately also consulted as part of
// the market gate's spirit at Step 1 and re-checked here at Step 4 -- the
// research doc calls this redundancy intentional (Section 12.3, point 3):
// the kill switch must override a pipeline that was already mid-evaluation
// when it was triggered, so it is never checked only once.
func CheckKillSwitch(rs models.RiskSetting) (blocked bool, reason string) {
	if rs.KillSwitch {
		return true, "Emergency stop is active for this account -- all new orders are blocked until the kill switch is disabled"
	}
	return false, ""
}

// automationDrawdownPct computes a per-automation equity curve and returns
// its current drawdown from its own running peak, as a percentage.
//
// Equity = allocated capital + realized P&L + UNREALIZED P&L on whatever the
// automation still holds. That last term is the important one: this used to
// sum Trade.PnL alone, which is only populated on a closing sell, so an
// automation sitting on a 40% loss in open positions showed a drawdown of
// 0.0% and never auto-suspended. A drawdown control that only counts losses
// you have already crystallised cannot do its job.
//
// Positions are shared per (portfolio, symbol) rather than segregated per
// automation, so the automation's own open book is reconstructed from its own
// trades (see HeldLots) and marked against the tick's candles. Symbols with
// no price available are held at cost -- unknown, not assumed worthless.
//
// The peak is still walked over realized P&L only, because there is no stored
// history of what the unrealized leg was worth at each past point; the CURRENT
// equity carries the full picture, which is what the threshold compares.
func automationDrawdownPct(automationID uuid.UUID, capital float64, priceOf func(string) float64) (drawdownPct float64, currentEquity float64, err error) {
	if capital <= 0 {
		return 0, 0, nil
	}
	if database.DB == nil {
		return 0, 0, fmt.Errorf("risk: database unavailable while calculating automation drawdown")
	}

	// Column is "pn_l", not "pnl": GORM's default namer splits models.Trade's
	// PnL field on the lowercase-to-uppercase transition inside the word
	// (Pn|L), same as it would for any other embedded-capital acronym. This
	// silently broke automatic drawdown suspension entirely -- Select on a
	// nonexistent "pnl" column makes the query error, and this call site
	// never checked it, so `trades` was always empty and dd was always 0,
	// with no automation ever auto-suspending regardless of real losses.
	// Confirmed against the actual schema: `\d trades` shows `pn_l`.
	var trades []models.Trade
	if err := database.DB.Select("pn_l", "executed_at").
		Where("automation_id = ?", automationID).
		Order("executed_at asc").Find(&trades).Error; err != nil {
		return 0, 0, fmt.Errorf("risk: load trades for automation drawdown %s: %w", automationID, err)
	}
	lots, err := HeldLotsChecked(automationID)
	if err != nil {
		return 0, 0, err
	}

	peak := capital
	equity := capital
	for _, t := range trades {
		equity += t.PnL
		if equity > peak {
			peak = equity
		}
	}

	// Mark the still-open book to market and fold the difference in.
	if priceOf != nil {
		for symbol, lot := range lots {
			price := priceOf(symbol)
			if price <= 0 {
				continue // no usable price: hold at cost rather than guess
			}
			equity += (price - lot.AvgBuyPrice) * lot.Qty
		}
	}

	if peak <= 0 {
		return 0, equity, nil
	}
	dd := (peak - equity) / peak * 100
	if dd < 0 {
		dd = 0
	}
	return dd, equity, nil
}

// CheckAndUpdateSuspension implements Section 12.2 Step 5 (Strategy-Level
// Suspension Check) and Section 4.8 (Automatic Strategy Suspension). It:
//  1. Returns true immediately if the automation is already suspended.
//  2. Otherwise computes this automation's own drawdown (see
//     automationDrawdownPct) and, if it breaches rs.AccountAutoSuspendDrawdownPct,
//     flips the automation to "suspended", writes the audit RiskEvent, and
//     sends a "StrategyPaused" notification -- all inside this one call,
//     since Section 4.8 treats auto-suspension as a Risk Engine
//     responsibility, not something engine.go should decide on its own.
//
// Called ONCE per automation per tick, before any of that automation's
// signals are evaluated -- not once per target/signal, since suspension
// state doesn't vary per-symbol within the same tick.
//
// priceOf resolves a symbol's current price for the unrealized leg of the
// drawdown calculation; callers pass a lookup over the tick's already-loaded
// candles so this costs no extra queries.
func CheckAndUpdateSuspension(auto models.Automation, rs models.RiskSetting, priceOf func(string) float64) (suspended bool, reason string) {
	if auto.Status == models.AutomationSuspended {
		return true, "This automation is suspended after breaching its drawdown limit -- review it and resume from the Automations page, or lower its risk settings first"
	}

	threshold := rs.AccountAutoSuspendDrawdownPct
	if threshold <= 0 {
		threshold = 15 // Balanced-profile default (Section 13.2) if settings are somehow uninitialized
	}

	dd, _, err := automationDrawdownPct(auto.ID, auto.Capital, priceOf)
	if err != nil {
		zap.L().Error("risk: automation suspension could not verify drawdown; blocking new exposure",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
		return true, "Unable to verify this automation's drawdown because trade history is unavailable; new positions are blocked until risk checks recover"
	}
	if dd < threshold {
		return false, ""
	}

	reason = fmt.Sprintf("Automatically suspended: this automation's own drawdown reached %.1f%% (realized and unrealized), breaching its %.1f%% auto-suspend threshold. Existing positions can still be exited; no new positions will be opened until you resume it.", dd, threshold)
	database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).
		Updates(map[string]any{"status": models.AutomationSuspended, "suspended_reason": reason})

	payload, _ := json.Marshal(map[string]interface{}{
		"drawdownPct":  dd,
		"thresholdPct": threshold,
	})
	event := models.RiskEvent{
		ID:            uuid.New(),
		UserID:        auto.UserID,
		AutomationID:  &auto.ID,
		Kind:          "StrategyPaused",
		Severity:      "critical",
		RuleTriggered: "auto_suspend_drawdown",
		Threshold:     &threshold,
		Decision:      "suspended",
		Reason:        reason,
		Payload:       string(payload),
	}
	database.DB.Create(&event)
	notify.Create(auto.UserID, "strategy_paused", "Automation paused automatically", reason, "")

	// Promoted to an OpsAlert -- the only current source of severity
	// "critical" -- so it surfaces on the admin Alerts tab needing
	// acknowledgment, not just buried in the high-volume risk_events log
	// every routine decision also writes to. See models.OpsAlert's own doc
	// comment for why the two are kept separate.
	database.DB.Create(&models.OpsAlert{
		ID:          uuid.New(),
		Severity:    models.AlertSeverityCritical,
		Source:      models.AlertSourceRiskEngine,
		Title:       "Automation auto-suspended on drawdown breach",
		Body:        reason,
		UserID:      &auto.UserID,
		RiskEventID: &event.ID,
	})

	return true, reason
}

// ForcedExit is one held lot that has breached LotStopLossPct or
// LotTakeProfitPct and must be closed regardless of what the strategy's own
// signal for this tick says (or whether it says anything about this symbol
// at all). MovePct is always positive -- the magnitude of the move that
// triggered this, a loss for ForcedLotStopLossExits or a gain for
// ForcedLotTakeProfitExits. Which function produced a given slice tells the
// caller which direction it is; the struct itself doesn't need a sign.
type ForcedExit struct {
	Symbol  string
	MovePct float64
}

// ForcedLotStopLossExits implements the per-position stop-loss added
// 2026-09-12 (see LotStopLossPct's doc comment on models.RiskSetting):
// unlike every other control in this package, which only ever REJECTS or
// DELAYS a signal the strategy already generated, this one can originate an
// exit the strategy never asked for -- the caller (engine.go, right after
// stratFn runs) is responsible for turning each returned ForcedExit into an
// actual TargetPosition{TargetWeight: 0} and merging it into that tick's
// targets, since this package cannot construct engine.TargetPosition itself
// without an import cycle (engine already imports risk).
//
// Scoped to THIS automation's own lot (HeldLots), same reconstruction
// automationDrawdownPct already uses -- a symbol another automation holds is
// never touched by this one's stop-loss. Returns nil (not an error) when
// LotStopLossPct is 0/disabled, or when a lot's current price isn't known
// yet -- an unpriced position is held, never guessed at, same posture as
// automationDrawdownPct's own priceOf handling.
func ForcedLotStopLossExits(automationID uuid.UUID, rs models.RiskSetting, priceOf func(string) float64) []ForcedExit {
	if rs.LotStopLossPct <= 0 || priceOf == nil {
		return nil
	}

	var out []ForcedExit
	for symbol, lot := range HeldLots(automationID) {
		if lot.Qty <= 0 || lot.AvgBuyPrice <= 0 {
			continue
		}
		price := priceOf(symbol)
		if price <= 0 {
			continue
		}
		lossPct := (lot.AvgBuyPrice - price) / lot.AvgBuyPrice * 100
		if lossPct >= rs.LotStopLossPct {
			out = append(out, ForcedExit{Symbol: symbol, MovePct: lossPct})
		}
	}
	return out
}

// ForcedLotTakeProfitExits is ForcedLotStopLossExits' profit-side mirror --
// same per-automation, per-lot, opt-in shape (see LotTakeProfitPct's doc
// comment on models.RiskSetting), except it force-exits a lot once its
// unrealized GAIN reaches the threshold rather than its loss. Two separate
// functions rather than one parameterized by direction: the two thresholds
// are independent opt-ins (an automation can enable either, both, or
// neither), and the caller (engine.go/live.go) needs to attach a different
// TriggeredRule/Reason to each anyway, so nothing is saved by merging them.
func ForcedLotTakeProfitExits(automationID uuid.UUID, rs models.RiskSetting, priceOf func(string) float64) []ForcedExit {
	if rs.LotTakeProfitPct <= 0 || priceOf == nil {
		return nil
	}

	var out []ForcedExit
	for symbol, lot := range HeldLots(automationID) {
		if lot.Qty <= 0 || lot.AvgBuyPrice <= 0 {
			continue
		}
		price := priceOf(symbol)
		if price <= 0 {
			continue
		}
		gainPct := (price - lot.AvgBuyPrice) / lot.AvgBuyPrice * 100
		if gainPct >= rs.LotTakeProfitPct {
			out = append(out, ForcedExit{Symbol: symbol, MovePct: gainPct})
		}
	}
	return out
}
