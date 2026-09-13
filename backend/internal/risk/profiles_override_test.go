package risk

import (
	"testing"

	"flowtrade/internal/models"
)

// TestApplyRiskConfigOverridesAppliesNewFields is the regression test for
// the 2026-09-12 additions (AccountAutoSuspendDrawdownPct,
// MaxPositionPctOfCapital, LotStopLossPct): each must flow from an
// automation's risk_config JSON onto the merged settings when present, and
// leave the account-wide default untouched when absent -- same contract
// every existing override field already has.
func TestApplyRiskConfigOverridesAppliesNewFields(t *testing.T) {
	base := models.RiskSetting{
		AccountAutoSuspendDrawdownPct: 13.5,
		MaxPositionPctOfCapital:       0,
		LotStopLossPct:                0,
	}
	ApplyRiskConfigOverrides(&base, `{"account_auto_suspend_drawdown_pct": 30, "max_position_pct_of_capital": 15, "lot_stop_loss_pct": 20}`)

	if base.AccountAutoSuspendDrawdownPct != 30 {
		t.Errorf("AccountAutoSuspendDrawdownPct = %v, want 30", base.AccountAutoSuspendDrawdownPct)
	}
	if base.MaxPositionPctOfCapital != 15 {
		t.Errorf("MaxPositionPctOfCapital = %v, want 15", base.MaxPositionPctOfCapital)
	}
	if base.LotStopLossPct != 20 {
		t.Errorf("LotStopLossPct = %v, want 20", base.LotStopLossPct)
	}
}

// TestApplyRiskConfigOverridesLeavesNewFieldsUntouchedWhenAbsent covers
// every existing automation's risk_config, which was written before these
// three fields existed -- absence must mean "keep the account default",
// not "reset to zero", or every automation deployed before 2026-09-12
// would silently lose its account-wide drawdown threshold the next time
// its config round-trips through this function.
func TestApplyRiskConfigOverridesLeavesNewFieldsUntouchedWhenAbsent(t *testing.T) {
	base := models.RiskSetting{
		AccountAutoSuspendDrawdownPct: 13.5,
		MaxPositionPctOfCapital:       0,
		LotStopLossPct:                0,
	}
	ApplyRiskConfigOverrides(&base, `{"max_daily_loss_pct": 5}`)

	if base.AccountAutoSuspendDrawdownPct != 13.5 {
		t.Errorf("AccountAutoSuspendDrawdownPct = %v, want unchanged 13.5", base.AccountAutoSuspendDrawdownPct)
	}
	if base.MaxPositionPctOfCapital != 0 {
		t.Errorf("MaxPositionPctOfCapital = %v, want unchanged 0 (disabled)", base.MaxPositionPctOfCapital)
	}
	if base.LotStopLossPct != 0 {
		t.Errorf("LotStopLossPct = %v, want unchanged 0 (disabled)", base.LotStopLossPct)
	}
}
