package marketfeed

import (
	"context"
	"time"

	"flowtrade/internal/models"
	"flowtrade/internal/risk"

	"go.uber.org/zap"
)

// -----------------------------------------------------------------------------
// FUTURES BHAVCOPY SCHEDULER
// -----------------------------------------------------------------------------
// Mirrors backtest.Scheduler: check every 15 minutes, act once per IST trading
// day after the NSE F&O bhavcopy is typically published (~18:00-18:45 IST;
// retry hourly up to 23:00), skip weekends/holidays, and use the presence of a
// same-day future_contract_bars row as the "already ran" marker so a restart
// neither duplicates nor skips a day.
//
// Started from cmd/api/main.go ONLY when config.FuturesDataEnabled is true, and
// only on a worker/monolith role.
// -----------------------------------------------------------------------------

const (
	futSchedCheckInterval = 15 * time.Minute
	futSchedRunHourIST    = 19
	futSchedStopHourIST   = 23
)

// FuturesScheduler pulls each trading day's NSE F&O bhavcopy and rebuilds the
// continuous single-stock futures series.
type FuturesScheduler struct {
	ticker   *time.Ticker
	quit     chan struct{}
	logger   *zap.Logger
	rollRule RollRule
}

// NewFuturesScheduler builds a scheduler with the given roll offset (sessions
// before the near-month's last session to roll).
func NewFuturesScheduler(logger *zap.Logger, rollOffsetDays int) *FuturesScheduler {
	return &FuturesScheduler{logger: logger, rollRule: RollRule{OffsetDays: rollOffsetDays}}
}

func (s *FuturesScheduler) Start() {
	s.ticker = time.NewTicker(futSchedCheckInterval)
	s.quit = make(chan struct{})
	go func() {
		s.safeSyncIfDue(time.Now())
		for {
			select {
			case <-s.ticker.C:
				s.safeSyncIfDue(time.Now())
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	s.logger.Info("Futures bhavcopy scheduler started",
		zap.Duration("check_interval", futSchedCheckInterval), zap.Int("run_hour_ist", futSchedRunHourIST),
		zap.Int("roll_offset_days", s.rollRule.OffsetDays))
}

func (s *FuturesScheduler) Stop() {
	if s.quit != nil {
		close(s.quit)
		s.quit = nil
	}
}

func (s *FuturesScheduler) safeSyncIfDue(now time.Time) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("futures bhavcopy sync panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
		}
	}()
	s.syncIfDue(now)
}

func (s *FuturesScheduler) syncIfDue(now time.Time) {
	local := now.In(IST)
	if local.Hour() < futSchedRunHourIST || local.Hour() >= futSchedStopHourIST {
		return
	}
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday || risk.IsMarketHoliday(local) {
		return
	}
	today := istDay(local)
	if s.alreadyRan(today) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := SyncFuturesDay(ctx, today, s.rollRule); err != nil {
		s.logger.Warn("futures bhavcopy sync failed (will retry next check)",
			zap.String("date", today.Format("2006-01-02")), zap.Error(err))
		return
	}
	s.logger.Info("Futures bhavcopy synced", zap.String("date", today.Format("2006-01-02")))
}

// alreadyRan reports whether future_contract_bars already has a row for today's
// session -- the restart-safe "done for the day" marker.
func (s *FuturesScheduler) alreadyRan(today time.Time) bool {
	db := marketDB()
	if db == nil {
		return false
	}
	var count int64
	db.Model(&models.FutureContractBar{}).Where("ts = ?", today.UTC()).Count(&count)
	return count > 0
}
