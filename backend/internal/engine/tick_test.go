package engine

import (
	"os"
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it,
// skipping the test when that env var is unset -- same contract as
// test/testutil.RequireDB, deliberately NOT imported from here: that
// package's router.go pulls in internal/api, which imports internal/engine
// (see api/handlers/backtest.go's ResolveUniverse use) -- an internal test
// file (package engine, not engine_test) importing anything that imports
// engine back is a real import cycle, not just a style question. This
// duplicates only the handful of lines actually needed.
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set -- skipping DB-backed engine test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("failed to connect to TEST_DATABASE_URL: %v", err)
	}
	if err := models.Migrate(db); err != nil {
		t.Fatalf("failed to migrate test database: %v", err)
	}
	database.DB = db
	return db
}

// TestSimulationRuntimeSkipsLiveAutomations is the regression for the bug
// where SimulationRuntime.tick() fetched every "running" automation with no
// mode filter, so a "live" automation got a FAKE fill from this simulated
// path in addition to the REAL broker order LiveRuntime placed for it
// separately -- corrupting risk.CheckRiskBudget's deployed-capital sum
// (which reads every Trade row for the automation regardless of which
// runtime wrote it) with phantom trades, and populating a local Portfolio
// row for "live" that has nothing to do with the broker's actual account.
//
// Exercised through tick()'s "data gate closed" branch deliberately: a
// freshly truncated test database has no market_bars rows, so
// checkDataGate closes immediately and tick() updates last_tick_at for
// every automation ITS QUERY returned, then stops -- before touching
// StrategyRegistry, candles, or the risk pipeline at all. That makes
// "did the live automation's last_tick_at move" a direct, deterministic
// readout of whether the query included it, with no dependency on real
// market data or network access.
func TestSimulationRuntimeSkipsLiveAutomations(t *testing.T) {
	db := requireTestDB(t)

	user := models.User{ID: uuid.New(), Email: "tick-live-guard-" + uuid.New().String() + "@example.com", PasswordHash: "x"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("failed to seed user: %v", err)
	}
	strategy := models.Strategy{ID: uuid.New(), Name: "Test Momentum", EngineKey: "momentum_12_1", Category: "momentum", Description: "test"}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}

	liveAuto := models.Automation{ID: uuid.New(), UserID: user.ID, StrategyID: strategy.ID, Mode: "live", Capital: 100000, Status: "running"}
	paperAuto := models.Automation{ID: uuid.New(), UserID: user.ID, StrategyID: strategy.ID, Mode: "paper", Capital: 100000, Status: "running"}
	if err := db.Create(&liveAuto).Error; err != nil {
		t.Fatalf("failed to seed live automation: %v", err)
	}
	if err := db.Create(&paperAuto).Error; err != nil {
		t.Fatalf("failed to seed paper automation: %v", err)
	}
	t.Cleanup(func() {
		db.Unscoped().Delete(&models.Automation{}, "id IN ?", []uuid.UUID{liveAuto.ID, paperAuto.ID})
		db.Unscoped().Delete(&models.Strategy{}, "id = ?", strategy.ID)
		db.Unscoped().Delete(&models.User{}, "id = ?", user.ID)
		db.Unscoped().Delete(&models.Portfolio{}, "user_id = ?", user.ID)
	})

	if liveAuto.LastTickAt != nil || paperAuto.LastTickAt != nil {
		t.Fatal("test setup invariant broken: freshly created automations must start with a nil LastTickAt")
	}

	rt := &SimulationRuntime{logger: zap.NewNop()}
	rt.tick()

	var reloadedLive, reloadedPaper models.Automation
	if err := db.First(&reloadedLive, "id = ?", liveAuto.ID).Error; err != nil {
		t.Fatalf("failed to reload live automation: %v", err)
	}
	if err := db.First(&reloadedPaper, "id = ?", paperAuto.ID).Error; err != nil {
		t.Fatalf("failed to reload paper automation: %v", err)
	}

	if reloadedLive.LastTickAt != nil {
		t.Errorf("the paper/simulated tick loop processed a mode=\"live\" automation (LastTickAt = %v) -- "+
			"it must be handled exclusively by LiveRuntime", *reloadedLive.LastTickAt)
	}
	if reloadedPaper.LastTickAt == nil {
		t.Error("the paper automation was never processed by the simulated tick loop -- test setup or the query itself is broken")
	} else if time.Since(*reloadedPaper.LastTickAt) > time.Minute {
		t.Errorf("paper automation's LastTickAt (%v) doesn't look like it was just set by this tick()", *reloadedPaper.LastTickAt)
	}

	// The live automation must also have NO simulated Portfolio row --
	// LiveRuntime's own doc comment is explicit that live cash/positions are
	// never simulated locally; a Portfolio row appearing here would be
	// exactly the corruption this fix prevents.
	var livePortfolioCount int64
	db.Model(&models.Portfolio{}).Where("user_id = ? AND mode = ?", user.ID, "live").Count(&livePortfolioCount)
	if livePortfolioCount != 0 {
		t.Errorf("found %d simulated Portfolio row(s) for mode=\"live\" -- SimulationRuntime must never create one", livePortfolioCount)
	}
}
