package integration

import (
	"testing"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/risk"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestReduceSignalNeverSellsAnotherAutomationsShares is a regression test for
// a real bug: models.Position is shared per (portfolio, symbol) across every
// automation a user runs (see that type's own doc comment), so when two
// automations independently buy the same symbol, the shared row blends them
// into one quantity. risk.validateReduce used to size an exit against that
// FULL blended quantity -- meaning automation A deciding to exit could sell
// shares that a completely different automation, B, had bought and never
// asked to close. The fix caps a reduce at the deciding automation's own
// reconstructed lot (risk.HeldLots), which needs a real trade history to
// reconstruct -- hence an integration test rather than a risk-package unit
// test, which runs with database.DB nil.
func TestReduceSignalNeverSellsAnotherAutomationsShares(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	_, userIDStr := testutil.RegisterAndLogin(t, r, "cross-auto-sell-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		t.Fatalf("failed to parse user id: %v", err)
	}

	// Registration already seeded a "paper" portfolio -- reuse it rather than
	// creating a competing one (the (user_id, mode) index is unique).
	var portfolio models.Portfolio
	if err := db.Where("user_id = ? AND mode = ?", userID, "paper").First(&portfolio).Error; err != nil {
		t.Fatalf("failed to find user's auto-created paper portfolio: %v", err)
	}

	strategyID := seedRegisteredStrategy(t, db, "registered")

	autoA := models.Automation{ID: uuid.New(), UserID: userID, StrategyID: strategyID, Mode: "paper", Capital: 100000, Status: "running"}
	autoB := models.Automation{ID: uuid.New(), UserID: userID, StrategyID: strategyID, Mode: "paper", Capital: 100000, Status: "running"}
	if err := db.Create(&autoA).Error; err != nil {
		t.Fatalf("failed to seed automation A: %v", err)
	}
	if err := db.Create(&autoB).Error; err != nil {
		t.Fatalf("failed to seed automation B: %v", err)
	}

	const price = 2500.0
	// A bought 50 shares, B independently bought 30 of the SAME symbol at a
	// different time -- HeldLots reconstructs each automation's own share of
	// this from its own trade rows.
	trades := []models.Trade{
		{ID: uuid.New(), UserID: userID, AutomationID: &autoA.ID, Mode: "paper", Symbol: "RELIANCE", Side: "buy", Qty: 50, Price: price},
		{ID: uuid.New(), UserID: userID, AutomationID: &autoB.ID, Mode: "paper", Symbol: "RELIANCE", Side: "buy", Qty: 30, Price: price},
	}
	for i := range trades {
		if err := db.Create(&trades[i]).Error; err != nil {
			t.Fatalf("failed to seed trade: %v", err)
		}
	}

	// The one shared row both automations' buys rolled up into.
	position := models.Position{
		ID: uuid.New(), PortfolioID: portfolio.ID, UserID: userID, Mode: "paper",
		Symbol: "RELIANCE", Qty: 80, AvgCost: price,
	}
	if err := db.Create(&position).Error; err != nil {
		t.Fatalf("failed to seed shared position: %v", err)
	}

	candles := map[string][]marketdata.Candle{"RELIANCE": {{Close: price}}}
	currentPositions := map[string]models.Position{"RELIANCE": position}

	evalFullExit := func(auto models.Automation) risk.Decision {
		return risk.Validate(risk.EvalRequest{
			Automation:       auto,
			RiskSettings:     models.RiskSetting{},
			Portfolio:        portfolio,
			CurrentPositions: currentPositions,
			UniverseCandles:  candles,
			Signal:           risk.Signal{Symbol: "RELIANCE", PreliminaryWeight: 0, Reason: "test full exit"},
		}, marketdata.NSESymbols)
	}

	decisionA := evalFullExit(autoA)
	if !decisionA.Approved || decisionA.FinalSide != "sell" {
		t.Fatalf("automation A's full exit was not approved as a sell: %+v", decisionA)
	}
	if decisionA.FinalQty != 50 {
		t.Errorf("automation A's exit sold %.0f share(s), want 50 (its own holding) -- it must never reach into B's 30 shares", decisionA.FinalQty)
	}

	decisionB := evalFullExit(autoB)
	if !decisionB.Approved || decisionB.FinalSide != "sell" {
		t.Fatalf("automation B's full exit was not approved as a sell: %+v", decisionB)
	}
	if decisionB.FinalQty != 30 {
		t.Errorf("automation B's exit sold %.0f share(s), want 30 (its own holding) -- it must never reach into A's 50 shares", decisionB.FinalQty)
	}
}
