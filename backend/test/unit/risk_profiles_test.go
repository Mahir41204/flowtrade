package unit

import (
	"testing"

	"flowtrade/internal/models"
	"flowtrade/internal/risk"

	"github.com/google/uuid"
)

// Every named profile must produce internally consistent, sane settings:
// leverage off, all percentages positive, and the settings actually tagged
// with the profile that was asked for.
func TestDefaultRiskSettingAllProfilesAreSane(t *testing.T) {
	profiles := []string{
		risk.ProfileConservative,
		risk.ProfileBalanced,
		risk.ProfileAggressive,
		risk.ProfileInstitutional,
		risk.ProfileGrowth,
		risk.ProfileIncome,
		risk.ProfileCapitalPreservation,
		risk.ProfileSwing,
		risk.ProfileMomentum,
		risk.ProfileLongTermInvesting,
	}

	userID := uuid.New()
	seen := map[string]bool{}

	for _, p := range profiles {
		rs := risk.DefaultRiskSetting(userID, p)

		if rs.UserID != userID {
			t.Errorf("[%s] UserID = %v, want %v", p, rs.UserID, userID)
		}
		if rs.RiskProfile != p {
			t.Errorf("[%s] RiskProfile = %q, want %q", p, rs.RiskProfile, p)
		}
		// Section 13's governing rule: leverage is never silently enabled
		// by profile selection alone, not even for Institutional.
		if rs.LeverageAllowed {
			t.Errorf("[%s] LeverageAllowed = true, want false for every profile via DefaultRiskSetting", p)
		}
		if rs.MaxPositionPct <= 0 || rs.MaxPositionPct > 100 {
			t.Errorf("[%s] MaxPositionPct = %v, want in (0, 100]", p, rs.MaxPositionPct)
		}
		if rs.MaxSectorPct <= 0 || rs.MaxSectorPct > 100 {
			t.Errorf("[%s] MaxSectorPct = %v, want in (0, 100]", p, rs.MaxSectorPct)
		}
		if rs.CashReservePct < 0 || rs.CashReservePct > 100 {
			t.Errorf("[%s] CashReservePct = %v, want in [0, 100]", p, rs.CashReservePct)
		}
		if rs.MaxOpenPositions <= 0 {
			t.Errorf("[%s] MaxOpenPositions = %v, want > 0", p, rs.MaxOpenPositions)
		}
		// Loss caps should widen monotonically: daily <= weekly <= monthly.
		// A profile where the weekly cap is tighter than the daily cap
		// would make the daily cap unreachable in practice.
		if rs.MaxDailyLossPct > rs.MaxWeeklyLossPct {
			t.Errorf("[%s] MaxDailyLossPct (%v) > MaxWeeklyLossPct (%v)", p, rs.MaxDailyLossPct, rs.MaxWeeklyLossPct)
		}
		if rs.MaxWeeklyLossPct > rs.MaxMonthlyLossPct {
			t.Errorf("[%s] MaxWeeklyLossPct (%v) > MaxMonthlyLossPct (%v)", p, rs.MaxWeeklyLossPct, rs.MaxMonthlyLossPct)
		}
		if rs.AccountAutoSuspendDrawdownPct <= 0 {
			t.Errorf("[%s] AccountAutoSuspendDrawdownPct = %v, want > 0", p, rs.AccountAutoSuspendDrawdownPct)
		}
		if rs.CorrelationThreshold <= 0 || rs.CorrelationThreshold > 1 {
			t.Errorf("[%s] CorrelationThreshold = %v, want in (0, 1]", p, rs.CorrelationThreshold)
		}
		if rs.MaxCorrelatedPositions <= 0 {
			t.Errorf("[%s] MaxCorrelatedPositions = %v, want > 0", p, rs.MaxCorrelatedPositions)
		}

		seen[p] = true
	}

	if len(seen) != len(profiles) {
		t.Fatalf("expected %d distinct profiles exercised, got %d", len(profiles), len(seen))
	}
}

func TestDefaultRiskSettingUnknownProfileFallsBackToBalanced(t *testing.T) {
	userID := uuid.New()
	unknown := risk.DefaultRiskSetting(userID, "not-a-real-profile")
	balanced := risk.DefaultRiskSetting(userID, risk.ProfileBalanced)

	if unknown.RiskProfile != risk.ProfileBalanced {
		t.Errorf("RiskProfile = %q, want %q for an unrecognized profile name", unknown.RiskProfile, risk.ProfileBalanced)
	}
	if unknown != balanced {
		t.Errorf("an unknown profile should produce exactly Balanced's settings.\ngot:  %+v\nwant: %+v", unknown, balanced)
	}
}

func TestDefaultRiskSettingEmptyStringFallsBackToBalanced(t *testing.T) {
	userID := uuid.New()
	rs := risk.DefaultRiskSetting(userID, "")
	if rs.RiskProfile != risk.ProfileBalanced {
		t.Errorf("RiskProfile = %q, want %q for an empty profile name", rs.RiskProfile, risk.ProfileBalanced)
	}
}

// Aggressive should, well, be more aggressive than Conservative on every
// meaningful axis. This is a cheap but real guard against someone
// accidentally swapping two profiles' numbers during a future edit.
func TestAggressiveIsMoreAggressiveThanConservative(t *testing.T) {
	userID := uuid.New()
	conservative := risk.DefaultRiskSetting(userID, risk.ProfileConservative)
	aggressive := risk.DefaultRiskSetting(userID, risk.ProfileAggressive)

	if aggressive.MaxPositionPct <= conservative.MaxPositionPct {
		t.Errorf("Aggressive.MaxPositionPct (%v) should exceed Conservative's (%v)",
			aggressive.MaxPositionPct, conservative.MaxPositionPct)
	}
	if aggressive.MaxDailyLossPct <= conservative.MaxDailyLossPct {
		t.Errorf("Aggressive.MaxDailyLossPct (%v) should exceed Conservative's (%v)",
			aggressive.MaxDailyLossPct, conservative.MaxDailyLossPct)
	}
	if aggressive.CashReservePct >= conservative.CashReservePct {
		t.Errorf("Aggressive.CashReservePct (%v) should be lower than Conservative's (%v)",
			aggressive.CashReservePct, conservative.CashReservePct)
	}
}

func TestApplyRiskConfigOverridesEmptyIsNoOp(t *testing.T) {
	userID := uuid.New()
	base := risk.DefaultRiskSetting(userID, risk.ProfileBalanced)
	before := base

	risk.ApplyRiskConfigOverrides(&base, "")
	if base != before {
		t.Error("an empty override string should not modify the base settings")
	}

	risk.ApplyRiskConfigOverrides(&base, "{}")
	if base != before {
		t.Error("an empty JSON object override should not modify the base settings")
	}
}

func TestApplyRiskConfigOverridesInvalidJSONIsNoOp(t *testing.T) {
	userID := uuid.New()
	base := risk.DefaultRiskSetting(userID, risk.ProfileBalanced)
	before := base

	risk.ApplyRiskConfigOverrides(&base, "{not valid json")
	if base != before {
		t.Error("invalid JSON should leave the base settings untouched, not panic or partially apply")
	}
}

func TestApplyRiskConfigOverridesAppliesOnlyProvidedFields(t *testing.T) {
	userID := uuid.New()
	base := risk.DefaultRiskSetting(userID, risk.ProfileBalanced)
	originalMaxOpenPositions := base.MaxOpenPositions
	originalKillSwitch := base.KillSwitch

	risk.ApplyRiskConfigOverrides(&base, `{"max_daily_loss_pct": 2.5, "kill_switch": true}`)

	if base.MaxDailyLossPct != 2.5 {
		t.Errorf("MaxDailyLossPct = %v, want 2.5 (should be overridden)", base.MaxDailyLossPct)
	}
	if base.KillSwitch != true {
		t.Errorf("KillSwitch = %v, want true (should be overridden)", base.KillSwitch)
	}
	if base.MaxOpenPositions != originalMaxOpenPositions {
		t.Errorf("MaxOpenPositions = %v, want unchanged %v (was not part of the override)",
			base.MaxOpenPositions, originalMaxOpenPositions)
	}
	_ = originalKillSwitch
}

// This is the security-relevant boundary this type documents: overrides
// can only ever narrow the four listed fields, never touch anything
// account-wide (sector/correlation/cash-reserve/leverage). There's no
// runtime enforcement to test here (the override struct's fields ARE the
// enforcement, via what it simply doesn't expose) -- this test exists to
// fail loudly if a future edit adds a new field to automationRiskOverride
// without a deliberate decision to do so, by asserting the fields that must
// NOT move.
func TestApplyRiskConfigOverridesNeverTouchesAccountWideSettings(t *testing.T) {
	userID := uuid.New()
	base := risk.DefaultRiskSetting(userID, risk.ProfileBalanced)
	before := models.RiskSetting{
		MaxSectorPct:         base.MaxSectorPct,
		CashReservePct:       base.CashReservePct,
		LeverageAllowed:      base.LeverageAllowed,
		CorrelationThreshold: base.CorrelationThreshold,
	}

	// Attempt to smuggle account-wide fields in via the same JSON payload;
	// they have no corresponding field in automationRiskOverride, so
	// json.Unmarshal must silently ignore them (Go's default unknown-field
	// behavior), not error and not apply them.
	risk.ApplyRiskConfigOverrides(&base, `{
		"max_sector_pct": 99,
		"cash_reserve_pct": 0,
		"leverage_allowed": true,
		"correlation_threshold": 0.99
	}`)

	if base.MaxSectorPct != before.MaxSectorPct {
		t.Errorf("MaxSectorPct changed from %v to %v -- per-automation overrides must not touch account-wide settings",
			before.MaxSectorPct, base.MaxSectorPct)
	}
	if base.CashReservePct != before.CashReservePct {
		t.Errorf("CashReservePct changed from %v to %v", before.CashReservePct, base.CashReservePct)
	}
	if base.LeverageAllowed != before.LeverageAllowed {
		t.Errorf("LeverageAllowed changed from %v to %v", before.LeverageAllowed, base.LeverageAllowed)
	}
	if base.CorrelationThreshold != before.CorrelationThreshold {
		t.Errorf("CorrelationThreshold changed from %v to %v", before.CorrelationThreshold, base.CorrelationThreshold)
	}
}
