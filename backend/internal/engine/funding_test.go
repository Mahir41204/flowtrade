package engine

import (
	"testing"

	"ruleforge/internal/models"
)

// TestCheckEntryFunding covers the account-cash half of the gate. The
// capital-slice half delegates to risk.CheckRiskBudget, which reads the
// trades table, so the fixtures below leave Automation.Capital at zero to
// skip it -- setting it here would need a live database, and the slice
// branch is exercised in the integration suite instead.
func TestCheckEntryFunding(t *testing.T) {
	tests := []struct {
		name        string
		cash        float64
		equity      float64
		reservePct  float64
		wantAllowed bool
	}{
		{
			name:        "plenty of cash allows entries",
			cash:        100000,
			equity:      50000,
			reservePct:  5,
			wantAllowed: true,
		},
		{
			// The exact case the user hit: an account spread across too many
			// names, every further candidate rejected for want of cash.
			name:        "no cash at all halts entries",
			cash:        0,
			equity:      150000,
			reservePct:  5,
			wantAllowed: false,
		},
		{
			// Cash exists but the reserve floor claims all of it -- the Risk
			// Engine would reject every entry, so the engine must not generate
			// any.
			name:        "cash entirely inside the reserve floor halts entries",
			cash:        5000,
			equity:      95000,
			reservePct:  5,
			wantAllowed: false,
		},
		{
			// Above the floor but not by enough to place the smallest legal
			// order -- proposing one would only produce a rejection.
			name:        "investable cash below the minimum order size halts entries",
			cash:        5050,
			equity:      95000,
			reservePct:  5,
			wantAllowed: false,
		},
		{
			// 5% of the 100,200 portfolio value is reserved (5,010), leaving
			// 190 of the 5,200 cash investable -- just over the minimum.
			name:        "investable cash just above the minimum allows entries",
			cash:        5200,
			equity:      95000,
			reservePct:  5,
			wantAllowed: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			portfolio := models.Portfolio{Cash: tt.cash, EquityValue: tt.equity}
			rs := models.RiskSetting{CashReservePct: tt.reservePct}

			allowed, reason := checkEntryFunding(models.Automation{}, portfolio, rs)
			if allowed != tt.wantAllowed {
				t.Fatalf("checkEntryFunding() allowed = %v, want %v (reason: %q)", allowed, tt.wantAllowed, reason)
			}
			// A halted automation must always carry an explanation -- see
			// CLAUDE.md's explainability rule.
			if !allowed && reason == "" {
				t.Error("checkEntryFunding() halted entries without a reason")
			}
			if allowed && reason != "" {
				t.Errorf("checkEntryFunding() allowed entries but gave reason %q", reason)
			}
		})
	}
}

func TestSplitTargetsPutsExitsFirst(t *testing.T) {
	held := map[string]models.Position{
		"INFY": {Symbol: "INFY", Qty: 10, AvgCost: 1500},
		"TCS":  {Symbol: "TCS", Qty: 5, AvgCost: 3900},
	}
	targets := []TargetPosition{
		{Symbol: "RELIANCE", TargetWeight: 0.2}, // new entry
		{Symbol: "INFY", TargetWeight: 0},       // exit a held name
		{Symbol: "TCS", TargetWeight: 0.1},      // add to a held name
		{Symbol: "WIPRO", TargetWeight: 0},      // zero weight, not held
	}

	exits, entries := splitTargets(targets, held)

	if len(exits) != 1 || exits[0].Symbol != "INFY" {
		t.Fatalf("exits = %+v, want just INFY", exits)
	}
	// WIPRO must be dropped entirely: it is neither an exit (nothing to
	// exit) nor an entry, and letting it through would burn an entry slot
	// and a journal row on a guaranteed no-op.
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want RELIANCE and TCS only", entries)
	}
	for _, e := range entries {
		if e.Symbol == "WIPRO" {
			t.Error("zero-weight target for an unheld symbol was treated as an entry")
		}
	}
}

func TestInvestableCashSubtractsReserve(t *testing.T) {
	p := models.Portfolio{Cash: 30000, EquityValue: 70000}
	rs := models.RiskSetting{CashReservePct: 10}

	// 10% of the 100,000 portfolio value is reserved, leaving 20,000 of the
	// 30,000 cash actually deployable.
	if got := investableCash(p, rs); got != 20000 {
		t.Fatalf("investableCash() = %.2f, want 20000", got)
	}
}
