package risk

import (
	"testing"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// seedAutomation creates a minimal Automation row (and the Strategy row its
// foreign key requires) with the given capital, owned by a fresh random
// user -- enough for CreditAutomationCapital to have a row to update.
func seedAutomation(t *testing.T, capital float64) models.Automation {
	t.Helper()
	db := requireTestDB(t)

	strat := models.Strategy{
		ID: uuid.New(), Name: "Test Strategy", EngineKey: "test_engine",
		Category: "Test", Description: "test", RiskLevel: "medium",
		HoldingPeriod: "swing", MinCapital: 5000, IsPublic: true,
	}
	if err := db.Create(&strat).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Strategy{}, "id = ?", strat.ID) })

	auto := models.Automation{
		ID: uuid.New(), UserID: uuid.New(), StrategyID: strat.ID,
		Mode: "paper", Capital: capital, Status: models.AutomationRunning,
	}
	if err := db.Create(&auto).Error; err != nil {
		t.Fatalf("failed to seed automation: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Automation{}, "id = ?", auto.ID) })
	return auto
}

// TestCreditAutomationCapitalProfitGrowsAllocation is the regression test for
// this feature's core ask: a profitable sell must grow the automation's own
// Capital, not just the shared portfolio cash pool.
func TestCreditAutomationCapitalProfitGrowsAllocation(t *testing.T) {
	auto := seedAutomation(t, 100000)
	db := requireTestDB(t)

	if err := CreditAutomationCapital(auto.ID, 5000); err != nil {
		t.Fatalf("CreditAutomationCapital returned an error: %v", err)
	}

	var got models.Automation
	db.First(&got, "id = ?", auto.ID)
	if want := 105000.0; got.Capital != want {
		t.Errorf("Capital after a 5000 profit = %v, want %v", got.Capital, want)
	}
}

// TestCreditAutomationCapitalLossShrinksAllocation is the mirror case: a
// loss must shrink the allocation by the same amount.
func TestCreditAutomationCapitalLossShrinksAllocation(t *testing.T) {
	auto := seedAutomation(t, 100000)
	db := requireTestDB(t)

	if err := CreditAutomationCapital(auto.ID, -30000); err != nil {
		t.Fatalf("CreditAutomationCapital returned an error: %v", err)
	}

	var got models.Automation
	db.First(&got, "id = ?", auto.ID)
	if want := 70000.0; got.Capital != want {
		t.Errorf("Capital after a 30000 loss = %v, want %v", got.Capital, want)
	}
}

// TestCreditAutomationCapitalFloorsAtZero confirms a loss larger than the
// remaining allocation clamps at zero rather than going negative -- a
// negative allocation has no sensible meaning to size future entries
// against or display to the user.
func TestCreditAutomationCapitalFloorsAtZero(t *testing.T) {
	auto := seedAutomation(t, 10000)
	db := requireTestDB(t)

	if err := CreditAutomationCapital(auto.ID, -50000); err != nil {
		t.Fatalf("CreditAutomationCapital returned an error: %v", err)
	}

	var got models.Automation
	db.First(&got, "id = ?", auto.ID)
	if got.Capital != 0 {
		t.Errorf("Capital after a loss exceeding the allocation = %v, want 0 (floored, not negative)", got.Capital)
	}
}

// TestCreditAutomationCapitalNoopOnZeroPnL confirms a breakeven sell doesn't
// even issue a write -- not load-bearing for correctness (capital+0==capital
// either way) but documents the intended fast path.
func TestCreditAutomationCapitalNoopOnZeroPnL(t *testing.T) {
	auto := seedAutomation(t, 42000)
	db := requireTestDB(t)

	if err := CreditAutomationCapital(auto.ID, 0); err != nil {
		t.Fatalf("CreditAutomationCapital returned an error: %v", err)
	}

	var got models.Automation
	db.First(&got, "id = ?", auto.ID)
	if got.Capital != 42000 {
		t.Errorf("Capital after a zero-PnL call = %v, want unchanged 42000", got.Capital)
	}
}

// TestCreditAutomationCapitalDoesNotTouchDeployedCapital guards against
// reintroducing the exact bug CheckRiskBudget's own doc comment describes:
// conflating the allocation CEILING (Capital, what this feature adjusts)
// with DEPLOYED capital (the cost basis of what's still held, which must
// stay P&L-neutral). Crediting Capital must never, by itself, change what
// DeployedCapital reports for the same automation.
func TestCreditAutomationCapitalDoesNotTouchDeployedCapital(t *testing.T) {
	auto := seedAutomation(t, 100000)

	before := DeployedCapital(auto.ID)
	if err := CreditAutomationCapital(auto.ID, -25000); err != nil {
		t.Fatalf("CreditAutomationCapital returned an error: %v", err)
	}
	after := DeployedCapital(auto.ID)

	if before != after {
		t.Errorf("DeployedCapital moved from %v to %v after a Capital-only credit -- "+
			"it must stay derived purely from held quantity, never from realized P&L", before, after)
	}
}
