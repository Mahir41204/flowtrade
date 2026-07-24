package integration

import (
	"net/http"
	"testing"

	"ruleforge/test/testutil"
)

func validRiskSettingsPayload() map[string]any {
	return map[string]any{
		"risk_profile":                      "balanced",
		"max_daily_loss_pct":                3.0,
		"max_weekly_loss_pct":               6.0,
		"max_monthly_loss_pct":              13.5,
		"max_position_pct":                  15.0,
		"max_sector_pct":                    25.0,
		"cash_reserve_pct":                  10.0,
		"max_open_positions":                8,
		"leverage_allowed":                  false,
		"risk_per_trade_pct":                1.0,
		"correlation_threshold":             0.7,
		"max_correlated_positions":          3,
		"account_auto_suspend_drawdown_pct": 13.5,
		"kill_switch":                       false,
	}
}

func TestUpdateRiskSettingsAcceptsAValidPayload(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "risk-valid@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", validRiskSettingsPayload(), token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a valid payload, body: %s", w.Code, w.Body.String())
	}
}

// This is the core regression test for the mass-assignment fix: before it,
// a client could set any risk guard to any value at all, including ones
// that make the "risk engine" meaningless (e.g. a 100,000% daily loss cap).
func TestUpdateRiskSettingsRejectsOutOfBoundsValues(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "risk-oob@example.com", "correct-horse-battery-staple")

	cases := map[string]any{
		"max_daily_loss_pct too high":        100000.0,
		"max_position_pct too high":          500.0,
		"max_open_positions zero":            0,
		"correlation_threshold out of range": 5.0,
	}

	for name, badValue := range cases {
		t.Run(name, func(t *testing.T) {
			payload := validRiskSettingsPayload()
			switch name {
			case "max_daily_loss_pct too high":
				payload["max_daily_loss_pct"] = badValue
			case "max_position_pct too high":
				payload["max_position_pct"] = badValue
			case "max_open_positions zero":
				payload["max_open_positions"] = badValue
			case "correlation_threshold out of range":
				payload["correlation_threshold"] = badValue
			}

			w := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", payload, token, nil)
			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 for %s = %v, body: %s", w.Code, name, badValue, w.Body.String())
			}
		})
	}
}

func TestUpdateRiskSettingsAcceptsEveryRealProfile(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "risk-allprofiles@example.com", "correct-horse-battery-staple")

	// Every value risk.DefaultRiskSetting recognizes (see
	// internal/risk/profiles.go) must be accepted here too -- these two
	// lists drifting apart is exactly the bug this test guards against.
	profiles := []string{
		"conservative", "balanced", "aggressive", "institutional", "growth",
		"income", "capital_preservation", "swing", "momentum", "long_term_investing",
	}

	for _, profile := range profiles {
		t.Run(profile, func(t *testing.T) {
			payload := validRiskSettingsPayload()
			payload["risk_profile"] = profile
			w := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", payload, token, nil)
			if w.Code != http.StatusOK {
				t.Errorf("status = %d, want 200 for risk_profile=%q, body: %s", w.Code, profile, w.Body.String())
			}
		})
	}
}

func TestUpdateRiskSettingsRejectsInvalidRiskProfile(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "risk-badprofile@example.com", "correct-horse-battery-staple")

	payload := validRiskSettingsPayload()
	payload["risk_profile"] = "definitely-not-a-real-profile"

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", payload, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unrecognized risk_profile value", w.Code)
	}
}

func TestUpdateRiskSettingsCannotTargetAnotherUser(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenA, userA := testutil.RegisterAndLogin(t, r, "risk-a@example.com", "correct-horse-battery-staple")
	tokenB, userB := testutil.RegisterAndLogin(t, r, "risk-b@example.com", "correct-horse-battery-staple")

	// User A sets a distinctive value.
	payloadA := validRiskSettingsPayload()
	payloadA["max_daily_loss_pct"] = 4.25
	if w := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", payloadA, tokenA, nil); w.Code != http.StatusOK {
		t.Fatalf("user A update: status = %d, want 200", w.Code)
	}

	// User B updates their own settings with a different value. Even if a
	// future refactor reintroduces an `id`/`user_id` field on the request
	// DTO, User B's JWT-derived identity must be what's persisted against,
	// never a client-supplied identifier.
	payloadB := validRiskSettingsPayload()
	payloadB["max_daily_loss_pct"] = 2.0
	if w := testutil.DoJSON(t, r, http.MethodPost, "/api/risk", payloadB, tokenB, nil); w.Code != http.StatusOK {
		t.Fatalf("user B update: status = %d, want 200", w.Code)
	}

	// User A's settings must be untouched by User B's update.
	var gotA struct {
		MaxDailyLossPct float64 `json:"max_daily_loss_pct"`
	}
	wGetA := testutil.DoJSON(t, r, http.MethodGet, "/api/risk", nil, tokenA, &gotA)
	if wGetA.Code != http.StatusOK {
		t.Fatalf("get user A settings: status = %d, want 200", wGetA.Code)
	}
	if gotA.MaxDailyLossPct != 4.25 {
		t.Errorf("user A's max_daily_loss_pct = %v, want 4.25 (unaffected by user B's update)", gotA.MaxDailyLossPct)
	}

	_ = userA
	_ = userB
}
