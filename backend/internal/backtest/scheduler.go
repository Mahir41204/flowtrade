package backtest

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/risk"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ist is India Standard Time as a fixed +5:30 offset -- same reasoning as
// every other package's own copy (risk.ist, marketfeed.IST): a fixed offset
// doesn't depend on the deployment host having tzdata installed, and IST
// never observes daylight saving.
var ist = time.FixedZone("IST", 5*3600+30*60)

// checkInterval mirrors report.Scheduler's own reasoning: the actual
// trigger (an IST calendar day reaching dailyRunHourIST) only changes once a
// day, so checking every 15 minutes is frequent enough to fire within 15
// minutes of the target hour without re-querying strategies 96 times a day.
const checkInterval = 15 * time.Minute

// dailyRunHourIST is deliberately before NSE's 9:15 AM open: yesterday's
// daily bar is already final and settled by then, and running before the
// open means this sweep never competes with the live collector for CPU
// during the session.
const dailyRunHourIST = 9

// Scheduler runs the canonical backtest sweep once per NSE trading day, so
// every public strategy's marketplace card shows a real, current
// CAGR/Sharpe/Max DD without depending on some user happening to click "Run
// backtest" from an empty watchlist (the only way that number was ever
// getting set before this existed).
type Scheduler struct {
	ticker *time.Ticker
	quit   chan struct{}
	logger *zap.Logger
}

func NewScheduler(logger *zap.Logger) *Scheduler {
	return &Scheduler{logger: logger}
}

func (s *Scheduler) Start() {
	s.ticker = time.NewTicker(checkInterval)
	s.quit = make(chan struct{})

	go func() {
		s.safeSweepIfDue(time.Now())
		for {
			select {
			case <-s.ticker.C:
				s.safeSweepIfDue(time.Now())
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	activeScheduler = s
	s.logger.Info("Backtest scheduler started",
		zap.Duration("check_interval", checkInterval), zap.Int("daily_run_hour_ist", dailyRunHourIST))
}

func (s *Scheduler) Stop() {
	if s.quit != nil {
		close(s.quit)
		s.quit = nil
	}
	if activeScheduler == s {
		activeScheduler = nil
	}
}

// sweepIfDue runs the canonical sweep once per IST calendar day, at or after
// dailyRunHourIST, and only on a real NSE trading day -- rerunning against
// unchanged market data on a weekend/holiday would just reproduce
// yesterday's numbers at real CPU cost (22 strategies over the full tracked
// universe, walk-forward windowed). "Already run today" is read back from
// BacktestRun itself (triggered_by='scheduled') rather than a separate
// marker table, so a process restart can neither duplicate nor skip a day's
// run.
// safeSweepIfDue recovers a panic from one sweep rather than crashing the
// whole process -- an unhandled panic in ANY goroutine terminates the entire
// Go program, not just this scheduler.
func (s *Scheduler) safeSweepIfDue(now time.Time) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("backtest sweep panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
		}
	}()
	s.sweepIfDue(now)
}

func (s *Scheduler) sweepIfDue(now time.Time) {
	local := now.In(ist)
	if local.Hour() < dailyRunHourIST {
		return
	}
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday || risk.IsMarketHoliday(local) {
		return
	}
	if s.alreadyRanToday(local) {
		return
	}
	s.sweep("scheduled", false)
}

func (s *Scheduler) alreadyRanToday(local time.Time) bool {
	startOfDay := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, ist)
	var count int64
	database.DB.Model(&models.BacktestRun{}).
		Where("triggered_by = ? AND created_at >= ?", "scheduled", startOfDay).
		Count(&count)
	return count > 0
}

// TriggerNow runs the sweep immediately in the background, for an admin who
// doesn't want to wait for the next scheduled run (e.g. right after the
// tracked universe changed). No-ops if the scheduler was never started
// (e.g. under test) rather than panicking on a nil receiver.
func TriggerNow() {
	if activeScheduler == nil {
		return
	}
	go activeScheduler.sweep("admin", true)
}

// activeScheduler is the process-wide running scheduler, set by Start and
// cleared by Stop -- mirrors database.DB/config.AppConfig's own
// package-level-singleton convention, so handlers.AdminHandler can trigger a
// sweep without main.go threading the *Scheduler instance all the way down
// through the handler layer.
var activeScheduler *Scheduler

// sweep runs the canonical backtest for every public strategy the daily-bar
// harness can price (see models.BacktestUnsupported), over the full tracked
// universe -- never a user's own watchlist, since these results are what
// every user sees on the marketplace. alwaysNotify raises a completion
// OpsAlert regardless of outcome (an admin who explicitly asked for this is
// waiting to hear back); the routine daily run only raises one if something
// actually failed, so a fully successful night doesn't add noise to a queue
// meant for things that need attention.
func (s *Scheduler) sweep(triggeredBy string, alwaysNotify bool) {
	var strategies []models.Strategy
	if err := database.DB.Where("is_public = ?", true).Find(&strategies).Error; err != nil {
		s.logger.Error("backtest scheduler: failed to list strategies", zap.Error(err))
		return
	}

	ran, failed, skipped := 0, 0, 0
	for _, strat := range strategies {
		if _, unsupported := models.BacktestUnsupportedReason(strat.EngineKey); unsupported {
			skipped++
			continue
		}
		if _, _, err := RunAndPersist(strat, uuid.Nil, triggeredBy, nil, true, "equity"); err != nil {
			failed++
			s.logger.Warn("backtest scheduler: run failed",
				zap.String("strategy_id", strat.ID.String()), zap.String("engine_key", strat.EngineKey), zap.Error(err))
			continue
		}
		ran++
	}

	s.logger.Info("Backtest scheduler: sweep complete",
		zap.String("triggered_by", triggeredBy), zap.Int("ran", ran), zap.Int("failed", failed), zap.Int("skipped_unsupported", skipped))

	if alwaysNotify || failed > 0 {
		severity := models.AlertSeverityInfo
		if failed > 0 {
			severity = models.AlertSeverityWarning
		}
		database.DB.Create(&models.OpsAlert{
			ID: uuid.New(), Severity: severity, Source: models.AlertSourceBacktest,
			Title: "Marketplace backtest sweep complete",
			Body: fmt.Sprintf("%s sweep: %d strategy backtest(s) refreshed, %d failed, %d skipped (unsupported by the daily-bar harness).",
				triggeredBy, ran, failed, skipped),
		})
	}
}
