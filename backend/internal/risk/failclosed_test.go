package risk

import (
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
)

func withoutRiskDatabase(t *testing.T) {
	t.Helper()
	previous := database.DB
	database.DB = nil
	t.Cleanup(func() { database.DB = previous })
}

func TestCheckRiskBudgetBlocksWhenTradeHistoryIsUnavailable(t *testing.T) {
	withoutRiskDatabase(t)
	approved, remaining, reason := CheckRiskBudget(EvalRequest{
		Automation: models.Automation{ID: uuid.New(), Capital: 100_000},
	})
	if approved || remaining != 0 || reason == "" {
		t.Fatalf("CheckRiskBudget = (%v, %.2f, %q), want fail-closed rejection", approved, remaining, reason)
	}
}

func TestAccountCircuitBreakerBlocksWhenDrawdownCannotBeRead(t *testing.T) {
	withoutRiskDatabase(t)
	halted, reason := CheckAccountCircuitBreaker(uuid.New(), "paper", 100_000, models.RiskSetting{
		MaxDailyLossPct: 5, MaxWeeklyLossPct: 10, MaxMonthlyLossPct: 20,
	})
	if !halted || reason == "" {
		t.Fatalf("CheckAccountCircuitBreaker = (%v, %q), want block with an explanation", halted, reason)
	}
}

func TestSuspensionGateBlocksNewExposureWhenDrawdownCannotBeRead(t *testing.T) {
	withoutRiskDatabase(t)
	suspended, reason := CheckAndUpdateSuspension(models.Automation{
		ID: uuid.New(), UserID: uuid.New(), Capital: 100_000, Status: models.AutomationRunning,
	}, models.RiskSetting{AccountAutoSuspendDrawdownPct: 15}, nil)
	if !suspended || reason == "" {
		t.Fatalf("CheckAndUpdateSuspension = (%v, %q), want fail-closed suspension", suspended, reason)
	}
}

func TestValidateRejectsWhenAutomationPositionsCannotBeVerified(t *testing.T) {
	withoutRiskDatabase(t)
	req := EvalRequest{
		Automation:   models.Automation{ID: uuid.New(), UserID: uuid.New(), Capital: 100_000, Mode: "paper"},
		RiskSettings: models.RiskSetting{},
		UniverseCandles: map[string][]marketdata.Candle{
			"RELIANCE": {{Ts: time.Now().UnixMilli(), Open: 100, High: 101, Low: 99, Close: 100}},
		},
		Signal: Signal{Symbol: "RELIANCE", PreliminaryWeight: 0.1, Reason: "failure injection"},
		Now:    time.Now(),
	}
	decision := Validate(req, marketdata.NSESymbols)
	if decision.Approved || len(decision.Stages) == 0 || decision.Stages[0].RuleTriggered != "risk_state_unavailable" {
		t.Fatalf("Validate decision = %+v, want risk_state_unavailable rejection", decision)
	}
}
