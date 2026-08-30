package integration

import (
	"encoding/json"
	"testing"

	"flowtrade/internal/backtest"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestRunAndPersistUpdatesMarketplaceOnlyWhenTold covers the gate that used
// to live inline in handlers.BacktestHandler.Run: a canonical run
// (updateMarketplace=true) must write strategy.Stats -- the public
// marketplace card every user sees -- while a personal/narrowed run
// (updateMarketplace=false) must save its own BacktestRun history and leave
// the shared Stats untouched. Also covers TriggeredBy, since a scheduled or
// admin-triggered run has no real requesting user (see
// models.BacktestRun.TriggeredBy's own doc comment on why uuid.Nil is a
// valid, NOT NULL value).
func TestRunAndPersistUpdatesMarketplaceOnlyWhenTold(t *testing.T) {
	db := testutil.RequireDB(t)

	// rsi2_mean_reversion has a short lookback, so testutil's 40 seeded days
	// are comfortably enough for Run to clear ErrNoUsableHistory (>=2
	// trading days) regardless of whether it ever actually fires a signal --
	// this test is about the persistence gate, not the strategy's own logic.
	testutil.SeedMarketBar(t, db, "RELIANCE", 2500)

	strategy := models.Strategy{
		ID: uuid.New(), Name: "Test RSI2", EngineKey: "rsi2_mean_reversion",
		Category: "test", Description: "test fixture", MinCapital: 10000, IsPublic: true,
	}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}

	// --- Personal/narrowed run: must NOT touch the shared Stats ---
	userID := uuid.New()
	run, _, err := backtest.RunAndPersist(strategy, userID, "user", nil, false, "equity")
	if err != nil {
		t.Fatalf("RunAndPersist (personal): unexpected error: %v", err)
	}
	if run.TriggeredBy != "user" {
		t.Errorf("personal run TriggeredBy = %q, want %q", run.TriggeredBy, "user")
	}
	if run.RequestedByUserID != userID {
		t.Errorf("personal run RequestedByUserID = %v, want %v", run.RequestedByUserID, userID)
	}

	var afterPersonal models.Strategy
	db.First(&afterPersonal, "id = ?", strategy.ID)
	if afterPersonal.Stats != strategy.Stats {
		t.Errorf("a non-canonical run modified the shared Strategy.Stats: got %q, want unchanged %q", afterPersonal.Stats, strategy.Stats)
	}

	// --- Canonical/scheduled run: MUST update the shared Stats ---
	run2, _, err := backtest.RunAndPersist(strategy, uuid.Nil, "scheduled", nil, true, "equity")
	if err != nil {
		t.Fatalf("RunAndPersist (canonical): unexpected error: %v", err)
	}
	if run2.TriggeredBy != "scheduled" {
		t.Errorf("canonical run TriggeredBy = %q, want %q", run2.TriggeredBy, "scheduled")
	}
	if run2.RequestedByUserID != uuid.Nil {
		t.Errorf("scheduled run RequestedByUserID = %v, want the zero UUID", run2.RequestedByUserID)
	}

	var afterCanonical models.Strategy
	db.First(&afterCanonical, "id = ?", strategy.ID)
	if afterCanonical.Stats == strategy.Stats {
		t.Error("a canonical run did not update the shared Strategy.Stats")
	}
	// Parsed rather than substring-matched: Postgres's jsonb column
	// reformats stored JSON on read-back (a space after every colon/comma),
	// so the exact byte layout GORM wrote is not what comes back.
	var statsPatch struct {
		BacktestStatus string `json:"backtest_status"`
	}
	if err := json.Unmarshal([]byte(afterCanonical.Stats), &statsPatch); err != nil {
		t.Fatalf("failed to parse canonical Stats as JSON: %v (stats: %s)", err, afterCanonical.Stats)
	}
	if statsPatch.BacktestStatus != "completed" {
		t.Errorf("canonical Stats backtest_status = %q, want completed", statsPatch.BacktestStatus)
	}
}

// TestRunAndPersistRefusesUnsupportedStrategy confirms the daily-bar
// harness's own refusal (models.BacktestUnsupported) surfaces as a failed
// BacktestRun rather than a panic or a silently-empty success -- the
// scheduler's sweep relies on this to count failures honestly.
func TestRunAndPersistRefusesUnsupportedStrategy(t *testing.T) {
	db := testutil.RequireDB(t)
	testutil.SeedMarketBar(t, db, "TCS", 3800)

	strategy := models.Strategy{
		ID: uuid.New(), Name: "Test Overnight Drift", EngineKey: "overnight_drift",
		Category: "test", Description: "test fixture", MinCapital: 10000, IsPublic: true,
	}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}

	run, _, err := backtest.RunAndPersist(strategy, uuid.Nil, "scheduled", nil, true, "equity")
	if err == nil {
		t.Fatal("expected an error for a BacktestUnsupported engine key, got nil")
	}
	if run.Status != "failed" {
		t.Errorf("run status = %q, want failed", run.Status)
	}
}
