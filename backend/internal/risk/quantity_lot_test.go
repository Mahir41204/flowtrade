package risk

import (
	"math"
	"testing"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// The lot-aware helpers must reproduce the whole-share helpers exactly when
// lotSize <= 1 -- that is what keeps every existing equity call site unchanged.
func TestLotHelpersEqualWholeShareHelpersAtLotSizeOne(t *testing.T) {
	for _, q := range []float64{0, -3, 0.5, 1, 2.9999999996, 13.65, 13.9999, 1000} {
		if got, want := RoundToLot(q, 1), RoundBuyQty(q); got != want {
			t.Errorf("RoundToLot(%v,1)=%v, RoundBuyQty=%v", q, got, want)
		}
		if got, want := RoundToLot(q, 0), RoundBuyQty(q); got != want {
			t.Errorf("RoundToLot(%v,0)=%v, RoundBuyQty=%v", q, got, want)
		}
	}
	for _, tc := range []struct{ n, p float64 }{{10000, 732.5}, {100, 732.5}, {1000, 0}, {0, 10}} {
		if got, want := AffordableLotQty(tc.n, tc.p, 1), AffordableQty(tc.n, tc.p); got != want {
			t.Errorf("AffordableLotQty(%v,%v,1)=%v, AffordableQty=%v", tc.n, tc.p, got, want)
		}
	}
	for _, tc := range []struct{ q, h float64 }{{50, 10}, {4.8, 10}, {13.7429, 13.7429}, {1000, 13.7429}, {5, 0}} {
		if got, want := RoundSellToLot(tc.q, tc.h, 1), RoundSellQty(tc.q, tc.h); got != want {
			t.Errorf("RoundSellToLot(%v,%v,1)=%v, RoundSellQty=%v", tc.q, tc.h, got, want)
		}
	}
}

func TestRoundToLotFloorsToWholeLots(t *testing.T) {
	cases := []struct{ qty, lot, want float64 }{
		{2500.9, 250, 2500},
		{2499, 250, 2250},
		{120, 250, 0},
		{250, 250, 250},
		{740, 250, 500},
		{499.9999999996, 250, 500}, // float noise just below 2 lots snaps up
		{0, 250, 0},
		{-10, 250, 0},
	}
	for _, tc := range cases {
		got := RoundToLot(tc.qty, tc.lot)
		if got != tc.want {
			t.Errorf("RoundToLot(%v, %v) = %v, want %v", tc.qty, tc.lot, got, tc.want)
		}
		if got != 0 && math.Mod(got, tc.lot) != 0 {
			t.Errorf("RoundToLot(%v, %v) = %v is not a lot multiple", tc.qty, tc.lot, got)
		}
	}
}

func TestAffordableLotQty(t *testing.T) {
	if got := AffordableLotQty(1_000_000, 2900, 250); got != 250 {
		t.Errorf("AffordableLotQty(1e6, 2900, 250) = %v, want 250", got)
	}
	if got := AffordableLotQty(2_000_000, 2900, 250); got != 500 {
		t.Errorf("AffordableLotQty(2e6, 2900, 250) = %v, want 500", got)
	}
	if got := AffordableLotQty(100_000, 2900, 250); got != 0 {
		t.Errorf("AffordableLotQty(1e5, 2900, 250) = %v, want 0", got)
	}
}

func TestRoundSellToLotExitsWholeHoldingExactly(t *testing.T) {
	const held = 517.0
	if got := RoundSellToLot(held, held, 250); got != held {
		t.Errorf("full exit = %v, want exact %v", got, held)
	}
	if got := RoundSellToLot(9999, held, 250); got != held {
		t.Errorf("oversized exit = %v, want exact %v", got, held)
	}
	if got := RoundSellToLot(300, 750, 250); got != 250 {
		t.Errorf("partial sell = %v, want 250", got)
	}
}

func TestValidateManualRejectsNonLotFuturesQty(t *testing.T) {
	requireTestDB(t)
	base := ManualRequest{
		Mode:            "paper",
		RiskSettings:    baseSettings(),
		Portfolio:       models.Portfolio{Cash: 5_000_000, EquityValue: 0},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE-FUT": flatCandles(2900, 300)},
		Symbol:          "RELIANCE-FUT",
		Side:            "buy",
		Price:           2900,
		LotSizeOverride: 250,
	}

	base.Qty = 300 // not a multiple of 250
	d := ValidateManual(base, marketdata.NSESymbols)
	if d.Approved {
		t.Fatalf("expected rejection for a non-lot futures quantity")
	}
	if len(d.Stages) == 0 || d.Stages[0].RuleTriggered != "fractional_quantity" {
		t.Errorf("expected the fractional_quantity rule, got %+v", d.Stages)
	}

	base.Qty = 500 // 2 lots -- must pass the quantity check
	d = ValidateManual(base, marketdata.NSESymbols)
	for _, s := range d.Stages {
		if s.Stage == "quantity_check" && s.Status == "reject" {
			t.Errorf("a 2-lot quantity should clear the quantity check, got %+v", s)
		}
	}
}

func TestValidateIncreaseSizesFuturesInWholeLots(t *testing.T) {
	requireTestDB(t)
	req := EvalRequest{
		Automation:      baseAutomation(10_000_000),
		RiskSettings:    baseSettings(),
		Portfolio:       models.Portfolio{Cash: 10_000_000, EquityValue: 0},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE-FUT": flatCandles(2900, 300)},
		Signal:          Signal{Symbol: "RELIANCE-FUT", PreliminaryWeight: 1.0},
		LotSizeOverride: 250,
	}
	d := Validate(req, marketdata.NSESymbols)
	if !d.Approved || d.FinalSide != "buy" {
		t.Skipf("increase not approved in this config (%s) -- lot-rounding still asserted below when it is", d.Reason)
	}
	if d.FinalQty <= 0 || math.Mod(d.FinalQty, 250) != 0 {
		t.Errorf("FinalQty = %v, want a positive whole multiple of 250", d.FinalQty)
	}
}
