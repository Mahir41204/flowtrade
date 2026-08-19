package backtest

import (
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it.
// Deliberately not test/testutil (see report_test.go's/ledger_test.go's
// identical helper for why an internal test file -- package backtest, not
// backtest_test -- has to stay clear of anything that could import backtest
// back).
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "backtest")
	database.DB = db
	return db
}

// aFarFutureNonHolidayYear is 2030 -- risk.nseHolidays only has entries for
// 2025-2027, so any date in this year returns IsMarketHoliday=false
// unconditionally (the "year == nil" branch), independent of which weekday
// it happens to land on. Combined with nextWeekday below, this gives a
// deterministic "definitely a real trading day" or "definitely a weekend"
// date without hand-calculating a calendar.
const aFarFutureNonHolidayYear = 2030

// nextWeekday walks forward from `from` to the next date (inclusive) that
// falls on `day` -- avoids hand-computing which day of the week a literal
// date constant lands on.
func nextWeekday(from time.Time, day time.Weekday) time.Time {
	for from.Weekday() != day {
		from = from.AddDate(0, 0, 1)
	}
	return from
}

func aMonday(hour int) time.Time {
	base := time.Date(aFarFutureNonHolidayYear, time.January, 1, hour, 0, 0, 0, ist)
	return nextWeekday(base, time.Monday)
}

func aSaturday(hour int) time.Time {
	base := time.Date(aFarFutureNonHolidayYear, time.January, 1, hour, 0, 0, 0, ist)
	return nextWeekday(base, time.Saturday)
}

func countScheduledRuns(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	db.Model(&models.BacktestRun{}).Where("triggered_by = ?", "scheduled").Count(&count)
	return count
}

// resetBacktestTables truncates every table this file's tests touch, before
// each test runs. testdb.RequireDB gives this whole package test binary its
// own private, isolated Postgres schema (created fresh per run), so this
// can't affect any other package's tests -- it only clears state one test in
// THIS file left behind for the next one, which matters here specifically
// because sweep() operates on every public strategy in the table, not a
// caller-scoped subset.
func resetBacktestTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"backtest_window_results", "backtest_runs", "ops_alerts", "strategies", "market_bars"} {
		if err := db.Exec("TRUNCATE TABLE " + table + " CASCADE").Error; err != nil {
			t.Fatalf("failed to truncate %q: %v", table, err)
		}
	}
}

func seedPublicStrategy(t *testing.T, db *gorm.DB, engineKey string) models.Strategy {
	t.Helper()
	s := models.Strategy{
		ID: uuid.New(), Name: "Scheduler Test " + engineKey, EngineKey: engineKey,
		Category: "test", Description: "test fixture", MinCapital: 10000, IsPublic: true,
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}
	return s
}

func seedMarketBar(t *testing.T, db *gorm.DB, symbol string, days int, close float64) {
	t.Helper()
	now := time.Now()
	bars := make([]models.MarketBar, days)
	for i := range bars {
		daysAgo := days - i
		price := close
		if daysAgo%2 == 0 {
			price *= 0.99
		}
		bars[i] = models.MarketBar{
			ID: uuid.New(), Symbol: symbol, Interval: "1day",
			TS:   now.AddDate(0, 0, -daysAgo),
			Open: price, High: price, Low: price, Close: price,
			Volume: 100000, Source: "test-fixture",
		}
	}
	if err := db.Create(&bars).Error; err != nil {
		t.Fatalf("failed to seed market bars for %s: %v", symbol, err)
	}
}

// TestSweepIfDueSkipsBeforeRunHour confirms the gate never even reaches the
// database before dailyRunHourIST -- rerunning at, say, 6 AM IST would just
// find yesterday's bars again at real CPU cost.
func TestSweepIfDueSkipsBeforeRunHour(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	s := &Scheduler{logger: zap.NewNop()}

	before := countScheduledRuns(t, db)
	s.sweepIfDue(aMonday(dailyRunHourIST - 1))
	after := countScheduledRuns(t, db)

	if after != before {
		t.Errorf("sweepIfDue ran before the daily run hour: scheduled-run count went from %d to %d", before, after)
	}
}

// TestSweepIfDueSkipsWeekends confirms a Saturday at a valid hour still
// doesn't trigger a sweep -- NSE isn't open, and rerunning against
// unchanged data just burns CPU.
func TestSweepIfDueSkipsWeekends(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	s := &Scheduler{logger: zap.NewNop()}

	before := countScheduledRuns(t, db)
	s.sweepIfDue(aSaturday(dailyRunHourIST + 1))
	after := countScheduledRuns(t, db)

	if after != before {
		t.Errorf("sweepIfDue ran on a Saturday: scheduled-run count went from %d to %d", before, after)
	}
}

// TestSweepIfDueRunsOnceOnAValidTradingDay is the positive case: a real
// weekday, at/after the run hour, with a public strategy the harness can
// price, produces exactly one new "scheduled" BacktestRun.
func TestSweepIfDueRunsOnceOnAValidTradingDay(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 40, 2500)
	seedPublicStrategy(t, db, "rsi2_mean_reversion")

	s := &Scheduler{logger: zap.NewNop()}
	before := countScheduledRuns(t, db)
	s.sweepIfDue(aMonday(dailyRunHourIST))
	after := countScheduledRuns(t, db)

	if after != before+1 {
		t.Fatalf("scheduled-run count = %d, want %d (exactly one new run)", after, before+1)
	}
}

// TestAlreadyRanTodayDetectsAPriorScheduledRun is the dedup guarantee
// sweepIfDue relies on to make a process restart safe (see the scheduler's
// own doc comment) -- tested directly against alreadyRanToday rather than
// through the full sweepIfDue/sweep path, because BacktestRun.CreatedAt is
// stamped with the real wall clock at insert time regardless of what `now`
// a caller passes to sweepIfDue -- a synthetic far-future `now` (used by the
// other tests in this file to get a deterministic weekday) would never
// match a real CreatedAt, so this test uses the real current time for both
// sides of the comparison instead.
func TestAlreadyRanTodayDetectsAPriorScheduledRun(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	s := &Scheduler{logger: zap.NewNop()}
	now := time.Now().In(ist)

	if s.alreadyRanToday(now) {
		t.Fatal("alreadyRanToday = true before any scheduled run exists for today")
	}

	if err := db.Create(&models.BacktestRun{
		ID: uuid.New(), StrategyID: uuid.New(), TriggeredBy: "scheduled", Status: "completed", Assumptions: "[]",
	}).Error; err != nil {
		t.Fatalf("failed to seed a scheduled BacktestRun: %v", err)
	}

	if !s.alreadyRanToday(now) {
		t.Fatal("alreadyRanToday = false after a scheduled run was created moments ago")
	}
}

// TestSweepSkipsUnsupportedStrategiesWithoutPersisting confirms
// BacktestUnsupported strategies are counted as skipped, not failed, and
// never get a BacktestRun row at all -- distinct from a real failure, which
// does persist a "failed" row (see TestSweepCountsFailuresAndAlerts).
func TestSweepSkipsUnsupportedStrategiesWithoutPersisting(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "TCS", 40, 3800)
	strat := seedPublicStrategy(t, db, "overnight_drift") // in models.BacktestUnsupported

	s := &Scheduler{logger: zap.NewNop()}
	s.sweep("scheduled", false)

	var count int64
	db.Model(&models.BacktestRun{}).Where("strategy_id = ?", strat.ID).Count(&count)
	if count != 0 {
		t.Errorf("expected no BacktestRun row for a skipped/unsupported strategy, got %d", count)
	}
}

// TestSweepCountsFailuresAndAlerts confirms a genuine failure (an engine key
// that isn't registered at all) still persists a "failed" BacktestRun and
// raises a warning OpsAlert -- the routine daily path (alwaysNotify=false)
// only alerts when something actually needs attention.
func TestSweepCountsFailuresAndAlerts(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	strat := seedPublicStrategy(t, db, "does_not_exist_in_registry")

	var alertsBefore int64
	db.Model(&models.OpsAlert{}).Where("source = ?", models.AlertSourceBacktest).Count(&alertsBefore)

	s := &Scheduler{logger: zap.NewNop()}
	s.sweep("scheduled", false)

	var run models.BacktestRun
	if err := db.Where("strategy_id = ?", strat.ID).First(&run).Error; err != nil {
		t.Fatalf("expected a persisted BacktestRun for the failed strategy, got none: %v", err)
	}
	if run.Status != "failed" {
		t.Errorf("run status = %q, want failed", run.Status)
	}

	var alertsAfter int64
	db.Model(&models.OpsAlert{}).Where("source = ?", models.AlertSourceBacktest).Count(&alertsAfter)
	if alertsAfter != alertsBefore+1 {
		t.Errorf("OpsAlert count = %d, want %d (exactly one new alert for the failure)", alertsAfter, alertsBefore+1)
	}
	var alert models.OpsAlert
	db.Where("source = ?", models.AlertSourceBacktest).Order("created_at desc").First(&alert)
	if alert.Severity != models.AlertSeverityWarning {
		t.Errorf("alert severity = %q, want warning (a failure occurred)", alert.Severity)
	}
}

// TestSweepAlwaysNotifiesWhenAsked confirms alwaysNotify=true (an admin's
// TriggerNow) raises an info-severity OpsAlert even when everything
// succeeded -- an admin who explicitly asked for this is waiting to hear
// back either way.
func TestSweepAlwaysNotifiesWhenAsked(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 40, 2500)
	seedPublicStrategy(t, db, "rsi2_mean_reversion")

	var before int64
	db.Model(&models.OpsAlert{}).Where("source = ?", models.AlertSourceBacktest).Count(&before)

	s := &Scheduler{logger: zap.NewNop()}
	s.sweep("admin", true)

	var after int64
	db.Model(&models.OpsAlert{}).Where("source = ?", models.AlertSourceBacktest).Count(&after)
	if after != before+1 {
		t.Fatalf("OpsAlert count = %d, want %d (alwaysNotify must alert even on full success)", after, before+1)
	}
	var alert models.OpsAlert
	db.Where("source = ?", models.AlertSourceBacktest).Order("created_at desc").First(&alert)
	if alert.Severity != models.AlertSeverityInfo {
		t.Errorf("alert severity = %q, want info (nothing failed)", alert.Severity)
	}
}

// TestSweepNoAlertOnRoutineFullSuccess is TestSweepAlwaysNotifiesWhenAsked's
// mirror: the routine scheduled path (alwaysNotify=false) must stay silent
// when nothing failed, so a fully successful night doesn't add noise to a
// queue meant for things that need attention.
func TestSweepNoAlertOnRoutineFullSuccess(t *testing.T) {
	db := requireTestDB(t)
	resetBacktestTables(t, db)
	seedMarketBar(t, db, "RELIANCE", 40, 2500)
	seedPublicStrategy(t, db, "rsi2_mean_reversion")

	var before int64
	db.Model(&models.OpsAlert{}).Where("source = ?", models.AlertSourceBacktest).Count(&before)

	s := &Scheduler{logger: zap.NewNop()}
	s.sweep("scheduled", false)

	var after int64
	db.Model(&models.OpsAlert{}).Where("source = ?", models.AlertSourceBacktest).Count(&after)
	if after != before {
		t.Errorf("OpsAlert count = %d, want %d (a fully successful routine sweep must stay silent)", after, before)
	}
}

// TestTriggerNowNoOpsWithoutAnActiveScheduler confirms the nil-receiver
// guard: calling TriggerNow before any Scheduler.Start() must not panic.
func TestTriggerNowNoOpsWithoutAnActiveScheduler(t *testing.T) {
	activeScheduler = nil // in case an earlier test in this binary left one running
	TriggerNow()          // must not panic
}
