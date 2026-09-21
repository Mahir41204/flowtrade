package risk

import (
	"encoding/json"
	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// Profile constants match Section 13's eleven named risk profiles exactly.
// "Paper Trading" is deliberately not a distinct profile here: per Section
// 13.2's governing rule, paper trading mirrors whichever real profile the
// user selected rather than running a relaxed rule set of its own -- there
// is no separate, looser configuration to define.
const (
	ProfileConservative        = "conservative"
	ProfileBalanced            = "balanced"
	ProfileAggressive          = "aggressive"
	ProfileInstitutional       = "institutional"
	ProfileGrowth              = "growth"
	ProfileIncome              = "income"
	ProfileCapitalPreservation = "capital_preservation"
	ProfileSwing               = "swing"
	ProfileMomentum            = "momentum"
	ProfileLongTermInvesting   = "long_term_investing"
)

// automationRiskOverride mirrors the subset of models.RiskSetting a user can
// customize per-automation from the deploy wizard. Any field left absent
// (nil) in the JSON falls back to the user's global RiskSetting row.
type automationRiskOverride struct {
	MaxDailyLossPct  *float64 `json:"max_daily_loss_pct"`
	MaxPositionPct   *float64 `json:"max_position_pct"`
	MaxOpenPositions *int     `json:"max_open_positions"`
	KillSwitch       *bool    `json:"kill_switch"`
	// AccountAutoSuspendDrawdownPct, MaxPositionPctOfCapital, and
	// LotStopLossPct all added 2026-09-12 -- see their doc comments on
	// models.RiskSetting for what each does and why. All three are opt-in
	// (nil/absent leaves the account-wide default or, for the two new
	// fields, disabled -- 0) so this stays backward compatible with every
	// automation's existing risk_config JSON.
	AccountAutoSuspendDrawdownPct *float64 `json:"account_auto_suspend_drawdown_pct"`
	MaxPositionPctOfCapital       *float64 `json:"max_position_pct_of_capital"`
	LotStopLossPct                *float64 `json:"lot_stop_loss_pct"`
	// LotTakeProfitPct added 2026-09-21, same opt-in shape as LotStopLossPct
	// above -- see its doc comment on models.RiskSetting.
	LotTakeProfitPct *float64 `json:"lot_take_profit_pct"`
}

// ApplyRiskConfigOverrides mutates base (the user's global risk settings)
// with any per-automation overrides found in riskConfigJSON (Automation.RiskConfig).
// Safe to call with an empty/invalid JSON string -- it leaves base untouched.
// This does not let a per-automation override loosen anything the research
// doc treats as account-wide-only (sector/correlation/cash-reserve/leverage) --
// only the narrower, per-deployment settings a user actually configures in
// the deploy wizard today.
func ApplyRiskConfigOverrides(base *models.RiskSetting, riskConfigJSON string) {
	if riskConfigJSON == "" || riskConfigJSON == "{}" {
		return
	}
	var override automationRiskOverride
	if err := json.Unmarshal([]byte(riskConfigJSON), &override); err != nil {
		return
	}
	if override.MaxDailyLossPct != nil {
		base.MaxDailyLossPct = *override.MaxDailyLossPct
	}
	if override.MaxPositionPct != nil {
		base.MaxPositionPct = *override.MaxPositionPct
	}
	if override.MaxOpenPositions != nil {
		base.MaxOpenPositions = *override.MaxOpenPositions
	}
	if override.KillSwitch != nil {
		base.KillSwitch = *override.KillSwitch
	}
	if override.AccountAutoSuspendDrawdownPct != nil {
		base.AccountAutoSuspendDrawdownPct = *override.AccountAutoSuspendDrawdownPct
	}
	if override.MaxPositionPctOfCapital != nil {
		base.MaxPositionPctOfCapital = *override.MaxPositionPctOfCapital
	}
	if override.LotStopLossPct != nil {
		base.LotStopLossPct = *override.LotStopLossPct
	}
	if override.LotTakeProfitPct != nil {
		base.LotTakeProfitPct = *override.LotTakeProfitPct
	}
}

// tables. Where the doc gives a range (e.g. "0.5-1.0%"), the midpoint is
// used as the concrete default -- still fully user-editable afterward via
// the existing GetSettings/UpdateSettings handlers. Unknown/empty profile
// names fall back to Balanced, the doc's own de facto default posture.
//
// EVERY field the UpdateSettings request marks `required` must be set to a
// non-zero value by every branch below. RiskPerTradePct was missed, so
// GET /api/risk returned a settings object that POST /api/risk then rejected
// with a validation error -- gin's `required` treats 0 as absent. The Risk
// Controls screen does exactly that round trip (load, edit one field, save),
// so its Save button returned 400 for every user who had never saved before.
// If a required field is added to UpdateRiskSettingsRequest, give it a value
// here too.
func DefaultRiskSetting(userID uuid.UUID, profile string) models.RiskSetting {
	rs := models.RiskSetting{
		UserID:          userID,
		LeverageAllowed: false, // 0x in every profile except Institutional (13's governing rule) -- never silently enabled regardless of profile chosen here
	}

	switch profile {
	case ProfileConservative:
		rs.RiskProfile = ProfileConservative
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 5, 20, 12
		rs.CashReservePct = 15
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 1.75, 4, 8
		rs.AccountAutoSuspendDrawdownPct = 9
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.6, 3
		rs.RiskPerTradePct = 0.5
	case ProfileAggressive:
		rs.RiskProfile = ProfileAggressive
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 10, 35, 25
		rs.CashReservePct = 5
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 4.5, 9, 19
		rs.AccountAutoSuspendDrawdownPct = 19
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.8, 4
		rs.RiskPerTradePct = 2.0
	case ProfileInstitutional:
		rs.RiskProfile = ProfileInstitutional
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 5, 20, 40
		rs.CashReservePct = 7.5
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 3, 6, 12
		rs.AccountAutoSuspendDrawdownPct = 15
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.6, 3
		rs.RiskPerTradePct = 0.75
		// Leverage remains false here too: Section 13's governing rule is that
		// even Institutional's configurable leverage is never silently
		// enabled -- it requires an explicit, separate Enterprise-tier opt-in
		// this Risk Engine does not implement (Section 15.5).
	case ProfileGrowth:
		rs.RiskProfile = ProfileGrowth
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 8, 30, 20
		rs.CashReservePct = 7
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 4, 8, 16.5
		rs.AccountAutoSuspendDrawdownPct = 16.5
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.75, 3
		rs.RiskPerTradePct = 1.5
	case ProfileIncome:
		rs.RiskProfile = ProfileIncome
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 6, 20, 17
		rs.CashReservePct = 12.5
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 1.75, 4, 8
		rs.AccountAutoSuspendDrawdownPct = 9
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.6, 3
		rs.RiskPerTradePct = 0.5
	case ProfileCapitalPreservation:
		rs.RiskProfile = ProfileCapitalPreservation
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 5, 20, 10
		rs.CashReservePct = 22.5
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 1.25, 3, 6
		rs.AccountAutoSuspendDrawdownPct = 7
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.5, 2
		rs.RiskPerTradePct = 0.25
	case ProfileSwing:
		rs.RiskProfile = ProfileSwing
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 6, 25, 12
		rs.CashReservePct = 10
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 2.5, 6, 11
		rs.AccountAutoSuspendDrawdownPct = 11
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.7, 3
		rs.RiskPerTradePct = 1.25
	case ProfileMomentum:
		rs.RiskProfile = ProfileMomentum
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 5, 30, 25
		rs.CashReservePct = 7.5
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 3.5, 7, 15
		rs.AccountAutoSuspendDrawdownPct = 15
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.75, 3
		rs.RiskPerTradePct = 1.5
	case ProfileLongTermInvesting:
		rs.RiskProfile = ProfileLongTermInvesting
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 5, 25, 25
		rs.CashReservePct = 7.5
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 1.5, 3.5, 7
		rs.AccountAutoSuspendDrawdownPct = 10
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.6, 3
		rs.RiskPerTradePct = 0.75
	default: // Balanced -- the doc's implicit "if in doubt" default posture
		rs.RiskProfile = ProfileBalanced
		rs.MaxPositionPct, rs.MaxSectorPct, rs.MaxOpenPositions = 7, 25, 17
		rs.CashReservePct = 10
		rs.MaxDailyLossPct, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct = 2.75, 6, 13.5
		rs.AccountAutoSuspendDrawdownPct = 13.5
		rs.CorrelationThreshold, rs.MaxCorrelatedPositions = 0.7, 3
		rs.RiskPerTradePct = 1.0
	}

	return rs
}
