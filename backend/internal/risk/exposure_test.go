package risk

import (
	"testing"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// flatCandles builds a price series with no volatility, so exposure tests
// aren't perturbed by the volatility gate.
func flatCandles(price float64, n int) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, n)
	ts := int64(1_700_000_000_000)
	for i := 0; i < n; i++ {
		out = append(out, marketdata.Candle{
			Ts: ts + int64(i)*86_400_000, Open: price, High: price, Low: price, Close: price,
		})
	}
	return out
}

func baseSettings() models.RiskSetting {
	return models.RiskSetting{
		MaxPositionPct: 15, MaxSectorPct: 25, CashReservePct: 10,
		MaxOpenPositions: 8, RiskPerTradePct: 1,
		CorrelationThreshold: 0.7, MaxCorrelatedPositions: 3,
		MaxDailyLossPct: 3, MaxWeeklyLossPct: 6, MaxMonthlyLossPct: 13.5,
		AccountAutoSuspendDrawdownPct: 15,
	}
}

func TestCheckExposureBlocksNegativeCash(t *testing.T) {
	req := EvalRequest{
		RiskSettings: baseSettings(),
		Portfolio:    models.Portfolio{Cash: -1, EquityValue: 100000},
		Signal:       Signal{Symbol: "RELIANCE"},
	}
	approved, _, reason := CheckExposure(req, marketdata.NSESymbols)
	if approved {
		t.Fatal("negative cash is implied leverage and must be blocked outright")
	}
	if reason == "" {
		t.Error("a rejection must carry a reason")
	}
}

func TestCheckExposureRespectsCashReserveFloor(t *testing.T) {
	// 100k portfolio, 10% reserve, only 5k in cash: nothing is investable.
	req := EvalRequest{
		RiskSettings: baseSettings(),
		Portfolio:    models.Portfolio{Cash: 5000, EquityValue: 95000},
		Signal:       Signal{Symbol: "RELIANCE"},
	}
	if approved, _, _ := CheckExposure(req, marketdata.NSESymbols); approved {
		t.Error("a cash balance below the reserve floor leaves nothing to invest")
	}
}

func TestCheckExposureCapsHeadroomAtSinglePositionLimit(t *testing.T) {
	// 100k portfolio, 15% single-position cap, already holding 10k of the
	// symbol: only 5k more may go in, even though 50k of cash is free.
	req := EvalRequest{
		RiskSettings:    baseSettings(),
		Portfolio:       models.Portfolio{Cash: 50000, EquityValue: 50000},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		CurrentPositions: map[string]models.Position{
			"RELIANCE": {Symbol: "RELIANCE", Qty: 100, AvgCost: 100},
		},
		Signal: Signal{Symbol: "RELIANCE"},
	}
	approved, headroom, _ := CheckExposure(req, marketdata.NSESymbols)
	if !approved {
		t.Fatal("there is still room under the position cap; this should be approved")
	}
	if headroom.MaxAdditionalNotional > 5000.01 {
		t.Errorf("headroom of %.2f exceeds the 15%% single-position cap on a 100k portfolio holding 10k",
			headroom.MaxAdditionalNotional)
	}
}

// TestCheckExposureCapsHeadroomAtPerAutomationPositionLimit is the
// regression test for the live Breakout Rider finding (2026-09-12): a user
// whose whole account is much larger than one automation's own capital
// slice could size a position past that automation's own stated
// risk_config percentage, because the (deliberately account-wide, for
// cross-automation concentration) MaxPositionPct check alone has no way to
// bound any ONE automation's own worst case. MaxPositionPctOfCapital adds
// that missing per-automation ceiling.
func TestCheckExposureCapsHeadroomAtPerAutomationPositionLimit(t *testing.T) {
	rs := baseSettings()
	rs.MaxPositionPctOfCapital = 15 // this automation's own configured cap

	req := EvalRequest{
		RiskSettings: rs,
		// This automation's own slice is Rs.1L; the whole account is
		// ~19x bigger (matches the live BOSCHLTD/CONCORDBIO/GRSE case,
		// where automation capital was ~19.3L against a much smaller per-
		// automation intent).
		Automation:      models.Automation{Capital: 100000},
		Portfolio:       models.Portfolio{Cash: 1000000, EquityValue: 900000},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Signal:          Signal{Symbol: "RELIANCE"},
	}

	approved, headroom, _ := CheckExposure(req, marketdata.NSESymbols)
	if !approved {
		t.Fatal("headroom should still be available under the per-automation cap; this should be approved")
	}
	// Whole-account 15% of Rs.19L would allow up to ~2.85L of headroom;
	// the per-automation cap (15% of Rs.1L = Rs.15,000) must be the one
	// that actually binds.
	if headroom.MaxAdditionalNotional > 15000.01 {
		t.Errorf("headroom of %.2f exceeds the per-automation cap (Rs.15,000 = 15%% of Rs.1L automation capital) -- "+
			"the whole-account cap alone is binding instead, reproducing the live Breakout Rider bug", headroom.MaxAdditionalNotional)
	}
}

// TestCheckExposureIgnoresPerAutomationCapWhenDisabled confirms the new
// check is fully opt-in: MaxPositionPctOfCapital's zero value (the default
// for every existing automation) must leave behavior byte-identical to
// before this feature existed.
func TestCheckExposureIgnoresPerAutomationCapWhenDisabled(t *testing.T) {
	rs := baseSettings() // MaxPositionPctOfCapital left at its zero value

	req := EvalRequest{
		RiskSettings:    rs,
		Automation:      models.Automation{Capital: 100000},
		Portfolio:       models.Portfolio{Cash: 1000000, EquityValue: 900000},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Signal:          Signal{Symbol: "RELIANCE"},
	}

	_, headroom, _ := CheckExposure(req, marketdata.NSESymbols)
	// With the new cap disabled, only the whole-account 15% of Rs.19L binds.
	want := 1900000.0 * 0.15
	if headroom.MaxAdditionalNotional < want-0.01 || headroom.MaxAdditionalNotional > want+0.01 {
		t.Errorf("headroom = %.2f, want %.2f (whole-account cap only, per-automation cap disabled)", headroom.MaxAdditionalNotional, want)
	}
}

func TestCheckExposureBlocksAtMaxOpenPositions(t *testing.T) {
	rs := baseSettings()
	rs.MaxOpenPositions = 2
	positions := map[string]models.Position{
		"TCS":  {Symbol: "TCS", Qty: 1, AvgCost: 100},
		"INFY": {Symbol: "INFY", Qty: 1, AvgCost: 100},
	}
	req := EvalRequest{
		RiskSettings:     rs,
		Portfolio:        models.Portfolio{Cash: 100000, EquityValue: 200},
		CurrentPositions: positions,
		UniverseCandles: map[string][]marketdata.Candle{
			"TCS": flatCandles(100, 300), "INFY": flatCandles(100, 300),
			"WIPRO": flatCandles(100, 300),
		},
		Signal: Signal{Symbol: "WIPRO"}, // a NEW symbol
	}
	if approved, _, _ := CheckExposure(req, marketdata.NSESymbols); approved {
		t.Error("a brand-new symbol must be blocked once max open positions is reached")
	}

	// Adding to an EXISTING position is not a new position and stays allowed.
	req.Signal = Signal{Symbol: "TCS"}
	if approved, _, reason := CheckExposure(req, marketdata.NSESymbols); !approved {
		t.Errorf("adding to a held position should not hit the max-open-positions cap: %s", reason)
	}
}

// The volatility gate used to return approved=true on a short series, so a
// symbol whose risk was unmeasurable was the one symbol that skipped the
// ceiling entirely.
func TestCheckVolatilityFailsClosedOnInsufficientHistory(t *testing.T) {
	req := EvalRequest{
		RiskSettings:    baseSettings(),
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 5)},
		Signal:          Signal{Symbol: "RELIANCE"},
	}
	approved, _, reason := CheckVolatility(req)
	if approved {
		t.Error("too little history to measure volatility must not approve a new entry")
	}
	if reason == "" {
		t.Error("a rejection must explain itself")
	}
}

func TestCheckVolatilityExemptsAssetClassSleeves(t *testing.T) {
	req := EvalRequest{
		RiskSettings: baseSettings(),
		Signal:       Signal{Symbol: marketdata.AssetCash},
	}
	if approved, _, _ := CheckVolatility(req); !approved {
		t.Error("asset-class sleeves are not subject to the equity volatility ceiling")
	}
}

func TestValidateTradeRejectsBelowMinimum(t *testing.T) {
	req := EvalRequest{
		RiskSettings:    baseSettings(),
		Portfolio:       models.Portfolio{Cash: 100000},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Signal:          Signal{Symbol: "RELIANCE"},
	}
	if approved, _ := ValidateTrade(req, MinTradableNotional-1, SizingFixedFractional); approved {
		t.Error("an order below the minimum tradable notional must be rejected")
	}
}

func TestValidateTradeRejectsImplausibleStopDistance(t *testing.T) {
	stop := 10.0 // 90% below a price of 100
	req := EvalRequest{
		RiskSettings:    baseSettings(),
		Portfolio:       models.Portfolio{Cash: 100000},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Signal:          Signal{Symbol: "RELIANCE", StopLossPrice: &stop},
	}
	if approved, _ := ValidateTrade(req, 5000, SizingFixedRiskPerTrade); approved {
		t.Error("a 90% stop distance is a bad input, not a wide stop, and must be rejected")
	}
}
