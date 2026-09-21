package risk

import (
	"testing"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// TestForcedLotStopLossExitsFiresPastThreshold is the core regression test:
// a lot down MORE than LotStopLossPct from its own average cost must be
// force-exited, regardless of what the strategy's own signal says (this
// function has no idea what the strategy said -- that's the caller's job).
func TestForcedLotStopLossExitsFiresPastThreshold(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000) // avg cost 1000

	rs := models.RiskSetting{LotStopLossPct: 20}
	priceOf := func(symbol string) float64 {
		if symbol == "RELIANCE" {
			return 750 // down 25% from avg cost -- past the 20% threshold
		}
		return 0
	}

	exits := ForcedLotStopLossExits(automationID, rs, priceOf)
	if len(exits) != 1 || exits[0].Symbol != "RELIANCE" {
		t.Fatalf("expected exactly one forced exit for RELIANCE, got %+v", exits)
	}
	if want := 25.0; exits[0].MovePct < want-0.01 || exits[0].MovePct > want+0.01 {
		t.Errorf("MovePct = %.2f, want %.2f", exits[0].MovePct, want)
	}
}

// TestForcedLotStopLossExitsIgnoresShallowLoss confirms a loss short of the
// threshold does NOT force an exit -- this is a hard stop, not a trailing
// alert, so it must not fire early.
func TestForcedLotStopLossExitsIgnoresShallowLoss(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotStopLossPct: 20}
	priceOf := func(string) float64 { return 900 } // down 10%, under the 20% threshold

	if exits := ForcedLotStopLossExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no forced exit for a 10%% loss under a 20%% threshold, got %+v", exits)
	}
}

// TestForcedLotStopLossExitsDisabledWhenZero confirms this is fully opt-in:
// LotStopLossPct's zero-value default (every automation that hasn't
// configured one) must never force an exit, however deep the real loss is.
func TestForcedLotStopLossExitsDisabledWhenZero(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotStopLossPct: 0}
	priceOf := func(string) float64 { return 100 } // down 90% -- would fire if enabled

	if exits := ForcedLotStopLossExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no forced exit with LotStopLossPct disabled (0), got %+v", exits)
	}
}

// TestForcedLotStopLossExitsHoldsAtCostWithNoPrice confirms an unpriced
// symbol is held, not guessed at -- same posture as automationDrawdownPct's
// own priceOf handling.
func TestForcedLotStopLossExitsHoldsAtCostWithNoPrice(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotStopLossPct: 20}
	priceOf := func(string) float64 { return 0 } // no price available

	if exits := ForcedLotStopLossExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no forced exit when price is unknown, got %+v", exits)
	}
}

// TestForcedLotTakeProfitExitsFiresPastThreshold mirrors
// TestForcedLotStopLossExitsFiresPastThreshold on the profit side: a lot up
// MORE than LotTakeProfitPct from its own average cost must be force-exited.
func TestForcedLotTakeProfitExitsFiresPastThreshold(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000) // avg cost 1000

	rs := models.RiskSetting{LotTakeProfitPct: 15}
	priceOf := func(symbol string) float64 {
		if symbol == "RELIANCE" {
			return 1250 // up 25% from avg cost -- past the 15% threshold
		}
		return 0
	}

	exits := ForcedLotTakeProfitExits(automationID, rs, priceOf)
	if len(exits) != 1 || exits[0].Symbol != "RELIANCE" {
		t.Fatalf("expected exactly one forced exit for RELIANCE, got %+v", exits)
	}
	if want := 25.0; exits[0].MovePct < want-0.01 || exits[0].MovePct > want+0.01 {
		t.Errorf("MovePct = %.2f, want %.2f", exits[0].MovePct, want)
	}
}

// TestForcedLotTakeProfitExitsIgnoresShallowGain confirms a gain short of the
// threshold does NOT force an exit -- this locks in a target gain, not a
// trailing alert, so it must not fire early.
func TestForcedLotTakeProfitExitsIgnoresShallowGain(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotTakeProfitPct: 20}
	priceOf := func(string) float64 { return 1100 } // up 10%, under the 20% threshold

	if exits := ForcedLotTakeProfitExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no forced exit for a 10%% gain under a 20%% threshold, got %+v", exits)
	}
}

// TestForcedLotTakeProfitExitsDisabledWhenZero confirms this is fully
// opt-in: LotTakeProfitPct's zero-value default (every automation that
// hasn't configured one) must never force an exit, however large the real
// gain is.
func TestForcedLotTakeProfitExitsDisabledWhenZero(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotTakeProfitPct: 0}
	priceOf := func(string) float64 { return 5000 } // up 400% -- would fire if enabled

	if exits := ForcedLotTakeProfitExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no forced exit with LotTakeProfitPct disabled (0), got %+v", exits)
	}
}

// TestForcedLotTakeProfitExitsHoldsAtCostWithNoPrice confirms an unpriced
// symbol is held, not guessed at -- same posture as
// ForcedLotStopLossExits/automationDrawdownPct's own priceOf handling.
func TestForcedLotTakeProfitExitsHoldsAtCostWithNoPrice(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotTakeProfitPct: 20}
	priceOf := func(string) float64 { return 0 } // no price available

	if exits := ForcedLotTakeProfitExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no forced exit when price is unknown, got %+v", exits)
	}
}

// TestForcedLotTakeProfitExitsIgnoresLossSideMove confirms the direction is
// real, not just abs(): a lot that has LOST value must never trigger a
// take-profit exit no matter how large LotTakeProfitPct is set.
func TestForcedLotTakeProfitExitsIgnoresLossSideMove(t *testing.T) {
	automationID := uuid.New()
	seedBuyTrade(t, automationID, uuid.New(), "RELIANCE", 10, 1000)

	rs := models.RiskSetting{LotTakeProfitPct: 5}  // a tiny threshold
	priceOf := func(string) float64 { return 500 } // down 50%, not up

	if exits := ForcedLotTakeProfitExits(automationID, rs, priceOf); len(exits) != 0 {
		t.Errorf("expected no take-profit exit for a lot that lost value, got %+v", exits)
	}
}
