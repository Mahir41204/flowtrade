package risk

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// baseAutomation builds a minimal, valid models.Automation for Validate --
// no DB row actually needs to exist for these (RiskEvent has no enforced
// foreign key on automation_id), only for HeldLots' own Trade query, which
// each test seeds explicitly when it needs a held position.
func baseAutomation(capital float64) models.Automation {
	return models.Automation{
		ID: uuid.New(), UserID: uuid.New(), Capital: capital, Mode: "paper",
		Strategy: models.Strategy{EngineKey: "test_strategy"},
	}
}

func seedBuyTrade(t *testing.T, automationID, userID uuid.UUID, symbol string, qty, price float64) {
	t.Helper()
	db := requireTestDB(t)
	trade := models.Trade{
		ID: uuid.New(), UserID: userID, AutomationID: &automationID, Mode: "paper",
		Symbol: symbol, Side: "buy", Qty: qty, Price: price, ExecutedAt: time.Now(),
	}
	if err := db.Create(&trade).Error; err != nil {
		t.Fatalf("failed to seed buy trade: %v", err)
	}
}

// TestValidate_KillSwitchBlocksNewExposure is Section 4.9's own definition
// of the kill switch: a true stop-everything control, checked ahead of
// every other Step 5-12 gate.
func TestValidate_KillSwitchBlocksNewExposure(t *testing.T) {
	requireTestDB(t)
	rs := baseSettings()
	rs.KillSwitch = true

	req := EvalRequest{
		Automation:      baseAutomation(100_000),
		RiskSettings:    rs,
		Portfolio:       models.Portfolio{Cash: 100_000, EquityValue: 0},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Now:             time.Now(),
		Signal:          Signal{Symbol: "RELIANCE", PreliminaryWeight: 0.5, Reason: "test buy"},
	}

	d := Validate(req, marketdata.NSESymbols)
	if d.Approved {
		t.Fatal("the kill switch must block a new-exposure (buy) signal outright")
	}
	if d.Reason == "" {
		t.Error("a rejected decision must carry a reason (CLAUDE.md's explainability rule)")
	}
}

// TestValidate_KillSwitchBlocksEvenAReduce is validateReduce's own
// documented departure from every other gate in this file: unlike
// suspension/exposure/correlation/volatility/budget (which only ever stop
// risk from GROWING), the kill switch is the one true stop-everything
// control and applies to a reduce/exit signal too.
func TestValidate_KillSwitchBlocksEvenAReduce(t *testing.T) {
	requireTestDB(t)
	auto := baseAutomation(100_000)
	seedBuyTrade(t, auto.ID, auto.UserID, "RELIANCE", 100, 100) // 10,000 notional held

	rs := baseSettings()
	rs.KillSwitch = true

	req := EvalRequest{
		Automation:      auto,
		RiskSettings:    rs,
		Portfolio:       models.Portfolio{Cash: 90_000, EquityValue: 10_000},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Now:             time.Now(),
		// A far smaller target weight than what's held forces the REDUCE
		// path -- see Validate's own delta/epsilon dispatch.
		Signal: Signal{Symbol: "RELIANCE", PreliminaryWeight: 0.01, Reason: "test reduce"},
	}

	d := Validate(req, marketdata.NSESymbols)
	if d.Approved {
		t.Fatal("the kill switch must block even a position-reducing signal -- it is the one true stop-everything control, unlike every other gate in this pipeline")
	}
}

// TestValidate_SuspensionBlocksIncreaseButNotReduce is pipeline.go's own
// central design decision, stated in its package doc comment: suspension
// (and exposure/correlation/volatility/budget) exist to stop risk from
// growing, never to trap a user in a losing position.
func TestValidate_SuspensionBlocksIncreaseButNotReduce(t *testing.T) {
	requireTestDB(t)

	t.Run("blocks a new-exposure signal", func(t *testing.T) {
		req := EvalRequest{
			Automation:      baseAutomation(100_000),
			RiskSettings:    baseSettings(),
			Portfolio:       models.Portfolio{Cash: 100_000, EquityValue: 0},
			UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
			Now:             time.Now(),
			Signal:          Signal{Symbol: "RELIANCE", PreliminaryWeight: 0.5, Reason: "test buy"},
			Suspended:       true,
			SuspendReason:   "drawdown breach (test fixture)",
		}
		d := Validate(req, marketdata.NSESymbols)
		if d.Approved {
			t.Fatal("a suspended automation must not be allowed to open new exposure")
		}
	})

	t.Run("does not block a reducing signal", func(t *testing.T) {
		auto := baseAutomation(100_000)
		seedBuyTrade(t, auto.ID, auto.UserID, "RELIANCE", 100, 100)

		req := EvalRequest{
			Automation:      auto,
			RiskSettings:    baseSettings(),
			Portfolio:       models.Portfolio{Cash: 90_000, EquityValue: 10_000},
			UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
			Now:             time.Now(),
			Signal:          Signal{Symbol: "RELIANCE", PreliminaryWeight: 0.01, Reason: "test reduce"},
			Suspended:       true,
			SuspendReason:   "drawdown breach (test fixture)",
		}
		d := Validate(req, marketdata.NSESymbols)
		if !d.Approved {
			t.Fatalf("suspension must never block a position-reducing signal -- it exists to stop risk from growing, not to trap a user in a position. Reason given: %q", d.Reason)
		}
	})
}

// TestValidate_ApprovedDecisionNeverHasNegativeQty is a basic sanity
// invariant on the pipeline's OUTPUT shape: whatever stage approves a
// signal, the resulting order can never be sized negative.
func TestValidate_ApprovedDecisionNeverHasNegativeQty(t *testing.T) {
	requireTestDB(t)
	req := EvalRequest{
		Automation:      baseAutomation(100_000),
		RiskSettings:    baseSettings(),
		Portfolio:       models.Portfolio{Cash: 100_000, EquityValue: 0},
		UniverseCandles: map[string][]marketdata.Candle{"RELIANCE": flatCandles(100, 300)},
		Now:             time.Now(),
		Signal:          Signal{Symbol: "RELIANCE", PreliminaryWeight: 0.1, Reason: "test buy"},
	}
	d := Validate(req, marketdata.NSESymbols)
	if d.Approved && d.FinalQty < 0 {
		t.Fatalf("an approved decision must never carry a negative FinalQty, got %v", d.FinalQty)
	}
}
