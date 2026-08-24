package engine

import (
	"fmt"
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// loadTestUserCount/loadTestAutomationsPerUser stand in for "meaningfully
// more concurrent users than this app has today" -- enough to catch an
// accidental per-automation DB round trip (an N+1 query, a per-row instead
// of bulk update) turning into an 8s-tick-busting regression before it
// reaches production, not a claim about any specific real headcount.
const (
	loadTestUserCount            = 100
	loadTestAutomationsPerUser   = 3
	loadTestTotalAutomations     = loadTestUserCount * loadTestAutomationsPerUser
	loadTestSimulationTickBudget = 8 * time.Second
)

// TestSimulationTickCompletesWithinIntervalForManyUsersAndAutomations seeds
// loadTestTotalAutomations automations across loadTestUserCount distinct
// users and times one real SimulationRuntime.tick() call against them.
//
// This deliberately exercises the DATA-GATE-CLOSED path (see
// checkDataGate): a freshly created test database has no fresh
// models.MarketBar rows, so that is the ONLY path a tick can take here --
// and it is also the path every real CI run and every cold local dev
// environment hits by default, and the one a genuine market-data outage
// forces production into. That path still does real, count-scaling work
// (the Preload("Strategy") automations query, building the ids slice, one
// bulk `WHERE id IN (?)` update) -- what this test actually guards is that
// path staying O(1) queries regardless of automation count, not degrading
// into a per-automation round trip as this file gets edited over time.
// Reaching the full per-automation strategy-evaluation path additionally
// requires the data gate to be open, which needs fresh real bars across a
// majority of the entire NSE universe -- see
// TestStrategyEvaluationScalesAcrossManyAutomations below for that half of
// the budget, covered without depending on real market data or wall-clock
// freshness at all.
func TestSimulationTickCompletesWithinIntervalForManyUsersAndAutomations(t *testing.T) {
	db := requireTestDB(t)

	strategy := models.Strategy{ID: uuid.New(), Name: "Load Test Momentum", EngineKey: "momentum_12_1", Category: "momentum", Description: "test"}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}

	users := make([]models.User, loadTestUserCount)
	for i := range users {
		users[i] = models.User{ID: uuid.New(), Email: fmt.Sprintf("load-test-%d-%s@example.com", i, uuid.NewString()), PasswordHash: "x"}
	}
	if err := db.CreateInBatches(users, 100).Error; err != nil {
		t.Fatalf("failed to seed users: %v", err)
	}

	automations := make([]models.Automation, 0, loadTestTotalAutomations)
	for _, u := range users {
		for j := 0; j < loadTestAutomationsPerUser; j++ {
			automations = append(automations, models.Automation{
				ID: uuid.New(), UserID: u.ID, StrategyID: strategy.ID,
				Mode: "paper", Capital: 100000, Status: models.AutomationRunning,
			})
		}
	}
	if err := db.CreateInBatches(automations, 200).Error; err != nil {
		t.Fatalf("failed to seed automations: %v", err)
	}

	userIDs := make([]uuid.UUID, len(users))
	for i, u := range users {
		userIDs[i] = u.ID
	}
	automationIDs := make([]uuid.UUID, len(automations))
	for i, a := range automations {
		automationIDs[i] = a.ID
	}
	t.Cleanup(func() {
		db.Unscoped().Delete(&models.Automation{}, "id IN ?", automationIDs)
		db.Unscoped().Delete(&models.Strategy{}, "id = ?", strategy.ID)
		db.Unscoped().Delete(&models.User{}, "id IN ?", userIDs)
	})

	rt := &SimulationRuntime{logger: zap.NewNop()}

	start := time.Now()
	rt.tick()
	elapsed := time.Since(start)

	t.Logf("tick() over %d automations across %d users took %s (budget %s)",
		loadTestTotalAutomations, loadTestUserCount, elapsed, loadTestSimulationTickBudget)
	if elapsed >= loadTestSimulationTickBudget {
		t.Errorf("tick() took %s for %d automations, want comfortably under the %s tick interval",
			elapsed, loadTestTotalAutomations, loadTestSimulationTickBudget)
	}

	var updated int64
	db.Model(&models.Automation{}).Where("id IN ? AND last_tick_at IS NOT NULL", automationIDs).Count(&updated)
	if int(updated) != loadTestTotalAutomations {
		t.Errorf("automations with LastTickAt set after tick() = %d, want all %d -- the bulk update did not reach every seeded automation",
			updated, loadTestTotalAutomations)
	}
}

// TestStrategyEvaluationScalesAcrossManyAutomations directly measures the
// one piece of a tick's cost that genuinely scales with automation count
// AND needs the data gate open to even run: per-automation strategy
// evaluation (indicator math over each automation's candle window). Built
// entirely from synthetic-but-shaped candle data via trendingCandles
// (see sector_rotation_test.go) rather than seeded real market_bars, so
// this runs deterministically in any environment -- no database, no NSE
// trading-hours dependency, no real/fresh timestamp requirement -- and
// still exercises the real StrategyRegistry functions production runs.
func TestStrategyEvaluationScalesAcrossManyAutomations(t *testing.T) {
	universe := []marketdata.Symbol{
		{Ticker: "SYM1", Sector: "Financials"}, {Ticker: "SYM2", Sector: "IT"},
		{Ticker: "SYM3", Sector: "Energy"}, {Ticker: "SYM4", Sector: "Financials"},
		{Ticker: "SYM5", Sector: "IT"},
	}
	candles := map[string][]marketdata.Candle{
		"SYM1": trendingCandles(220, 100, 0.15),
		"SYM2": trendingCandles(220, 200, -0.10),
		"SYM3": trendingCandles(220, 300, 0.05),
		"SYM4": trendingCandles(220, 150, 0.25),
		"SYM5": trendingCandles(220, 250, -0.05),
	}
	// A handful of the registered strategies rather than all ten: enough to
	// cover the cheap (moving-average-only) and heavier (multi-indicator)
	// ends of StrategyRegistry without this test's own runtime becoming the
	// slow part of the suite.
	engineKeys := []string{"momentum_12_1", "trend_200sma", "rsi2_mean_reversion", "donchian_breakout"}

	start := time.Now()
	for i := 0; i < loadTestTotalAutomations; i++ {
		key := engineKeys[i%len(engineKeys)]
		stratFn := StrategyRegistry[key]
		sctx := StrategyContext{
			Universe: universe, Candles: candles,
			CurrentPositions: map[string]models.Position{},
			Exitable:         map[string]bool{},
			Config:           StrategyConfig{},
			Capital:          100000,
			Now:              time.Now(),
		}
		_ = stratFn(sctx)
	}
	elapsed := time.Since(start)

	t.Logf("%d strategy evaluations across %d symbols took %s (budget %s)",
		loadTestTotalAutomations, len(universe), elapsed, loadTestSimulationTickBudget)
	if elapsed >= loadTestSimulationTickBudget {
		t.Errorf("strategy evaluation for %d automations took %s, want comfortably under the %s tick interval",
			loadTestTotalAutomations, elapsed, loadTestSimulationTickBudget)
	}
}
