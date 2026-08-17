package risk

import (
	"testing"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// TestComputeSizeUsesAutomationCapitalNotWholePortfolio is the regression
// test for the real incident (see sizing.go's own doc comment on
// ComputeSize's equity variable): an automation with a modest capital slice
// inside a much larger account used to size positions off the WHOLE
// account's equity, producing positions many times bigger than the
// automation's own allocation. A ₹450,000 automation inside a ₹2,000,000
// account must size the same as an identical ₹450,000 automation in a
// ₹450,000 account -- the account's other holdings are irrelevant to what
// THIS automation can spend.
func TestComputeSizeUsesAutomationCapitalNotWholePortfolio(t *testing.T) {
	stopPrice := 90.0
	req := EvalRequest{
		Automation:   models.Automation{Capital: 450000},
		RiskSettings: models.RiskSetting{RiskPerTradePct: 1},
		// A much larger whole-account portfolio -- must NOT influence sizing.
		Portfolio: models.Portfolio{Cash: 1500000, EquityValue: 500000},
		Signal:    Signal{Symbol: "TESTSYM", StopLossPrice: &stopPrice, PreliminaryWeight: 0.15},
		UniverseCandles: map[string][]marketdata.Candle{
			"TESTSYM": flatCandles(100, 30),
		},
	}

	total, _, model := ComputeSize(req)
	if model != SizingFixedRiskPerTrade {
		t.Fatalf("model = %s, want fixed_risk_per_trade (a stop-loss price was provided)", model)
	}

	// riskBudget = 450000 * 1% = 4500; stopDistance = 100-90 = 10;
	// units = 450; raw = 450 * 100 = 45000 -- 10% of the AUTOMATION's own
	// capital, nothing to do with the ₹2,000,000 whole-account figure.
	want := 45000.0
	if total != want {
		t.Errorf("ComputeSize total = %.2f, want %.2f (sized off automation.Capital=450000, not the ~2,000,000 whole-portfolio figure)", total, want)
	}

	// The bug this guards against: sizing off whole-portfolio equity would
	// have computed riskBudget = 2,000,000 * 1% = 20,000, units = 2,000,
	// raw = 200,000 -- nearly half the automation's ENTIRE capital in one
	// trade, the exact shape of the real incident.
	buggyWholePortfolioResult := 200000.0
	if total == buggyWholePortfolioResult {
		t.Fatal("ComputeSize reproduced the whole-portfolio-equity bug")
	}
}

func TestComputeSizeFixedFractionalAlsoScopedToAutomationCapital(t *testing.T) {
	req := EvalRequest{
		Automation:   models.Automation{Capital: 100000},
		RiskSettings: models.RiskSetting{RiskPerTradePct: 1},
		Portfolio:    models.Portfolio{Cash: 900000, EquityValue: 100000}, // 1,000,000 whole account
		Signal:       Signal{Symbol: "TESTSYM", PreliminaryWeight: 0.10},  // no stop -> Fixed Fractional
		UniverseCandles: map[string][]marketdata.Candle{
			"TESTSYM": flatCandles(50, 30),
		},
	}

	total, _, model := ComputeSize(req)
	if model != SizingFixedFractional {
		t.Fatalf("model = %s, want fixed_fractional (no stop-loss price was provided)", model)
	}
	// 10% of the automation's own 100,000 capital, not 10% of the
	// 1,000,000 whole account (which would be 100,000 -- 10x too large).
	if want := 10000.0; total != want {
		t.Errorf("ComputeSize total = %.2f, want %.2f", total, want)
	}
}

func TestComputeSizeZeroCapitalAutomationSizesNothing(t *testing.T) {
	req := EvalRequest{
		Automation: models.Automation{Capital: 0},
		// A funded whole-account portfolio must not backfill a zero-capital
		// automation's sizing -- an automation with nothing allocated can't
		// spend money just because the user's account has some.
		Portfolio: models.Portfolio{Cash: 1000000, EquityValue: 0},
		Signal:    Signal{Symbol: "TESTSYM", PreliminaryWeight: 0.10},
		UniverseCandles: map[string][]marketdata.Candle{
			"TESTSYM": flatCandles(50, 30),
		},
	}
	if total, _, _ := ComputeSize(req); total != 0 {
		t.Errorf("ComputeSize total = %.2f, want 0 for a zero-capital automation", total)
	}
}
