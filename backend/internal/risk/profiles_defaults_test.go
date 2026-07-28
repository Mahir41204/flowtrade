package risk

import (
	"testing"

	"github.com/google/uuid"
)

// Every field api/handlers.UpdateRiskSettingsRequest marks `required` must
// come back non-zero from DefaultRiskSetting.
//
// gin's `required` validator treats 0 as absent, and GET /api/risk returns
// these defaults verbatim for a user with no saved row. RiskPerTradePct was
// unset in every profile, so the Risk Controls screen's own load-edit-save
// round trip failed with a 400 for every user who had never saved before --
// the Save button simply didn't work on a fresh account.
func TestEveryProfileSetsEveryRequiredField(t *testing.T) {
	profiles := []string{
		ProfileConservative, ProfileBalanced, ProfileAggressive, ProfileInstitutional,
		ProfileGrowth, ProfileIncome, ProfileCapitalPreservation,
		ProfileSwing, ProfileMomentum, ProfileLongTermInvesting,
		"", "not-a-real-profile", // both must fall back to Balanced
	}

	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			rs := DefaultRiskSetting(uuid.New(), profile)

			// Keep this list in sync with UpdateRiskSettingsRequest's
			// `binding:"required"` tags.
			required := map[string]float64{
				"max_daily_loss_pct":                rs.MaxDailyLossPct,
				"max_weekly_loss_pct":               rs.MaxWeeklyLossPct,
				"max_monthly_loss_pct":              rs.MaxMonthlyLossPct,
				"max_position_pct":                  rs.MaxPositionPct,
				"max_sector_pct":                    rs.MaxSectorPct,
				"risk_per_trade_pct":                rs.RiskPerTradePct,
				"account_auto_suspend_drawdown_pct": rs.AccountAutoSuspendDrawdownPct,
				"max_open_positions":                float64(rs.MaxOpenPositions),
				"max_correlated_positions":          float64(rs.MaxCorrelatedPositions),
			}
			for field, value := range required {
				if value <= 0 {
					t.Errorf("%s is %v -- a required field must default to a non-zero value, "+
						"or GET /api/risk returns settings that POST /api/risk rejects", field, value)
				}
			}

			if rs.RiskProfile == "" {
				t.Error("risk_profile must always be named")
			}
			// 0x leverage is a governing rule, not a per-profile choice.
			if rs.LeverageAllowed {
				t.Errorf("profile %q enables leverage; it must never be enabled by default", profile)
			}
		})
	}
}

// The bounds UpdateRiskSettingsRequest enforces must accept the defaults it
// hands out, or the same round trip fails at the other end.
func TestDefaultsFallInsideTheAPIsAcceptedBounds(t *testing.T) {
	for _, profile := range []string{
		ProfileConservative, ProfileBalanced, ProfileAggressive, ProfileInstitutional,
		ProfileGrowth, ProfileIncome, ProfileCapitalPreservation,
		ProfileSwing, ProfileMomentum, ProfileLongTermInvesting,
	} {
		rs := DefaultRiskSetting(uuid.New(), profile)
		check := func(field string, v, min, max float64) {
			if v < min || v > max {
				t.Errorf("%s: %s = %v is outside the API's accepted range [%v, %v]", profile, field, v, min, max)
			}
		}
		check("max_daily_loss_pct", rs.MaxDailyLossPct, 0.01, 20)
		check("max_weekly_loss_pct", rs.MaxWeeklyLossPct, 0.01, 40)
		check("max_monthly_loss_pct", rs.MaxMonthlyLossPct, 0.01, 60)
		check("max_position_pct", rs.MaxPositionPct, 0.01, 100)
		check("max_sector_pct", rs.MaxSectorPct, 0.01, 100)
		check("cash_reserve_pct", rs.CashReservePct, 0, 100)
		check("risk_per_trade_pct", rs.RiskPerTradePct, 0.01, 10)
		check("correlation_threshold", rs.CorrelationThreshold, 0, 1)
		check("account_auto_suspend_drawdown_pct", rs.AccountAutoSuspendDrawdownPct, 0.01, 80)
		check("max_open_positions", float64(rs.MaxOpenPositions), 1, 50)
		check("max_correlated_positions", float64(rs.MaxCorrelatedPositions), 1, 20)
	}
}
