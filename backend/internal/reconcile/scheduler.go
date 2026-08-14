package reconcile

import (
	"context"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"time"

	"go.uber.org/zap"
)

// interval between automatic reconciliation sweeps. Deliberately much
// coarser than the 8s trading tick -- this is a drift check, not a
// real-time feed, and every sweep costs a broker API call per connection.
const interval = 30 * time.Minute

// Scheduler periodically reconciles every "connected" real-broker
// connection in the background, so drift surfaces (as a notification/alert
// -- see Run) even if nobody happens to open the Reconciliation tab that
// day. Mirrors internal/marketfeed.Collector's shape (a ticker-driven
// background loop with Start/Stop), the existing pattern for this kind of
// job in this codebase.
type Scheduler struct {
	ticker *time.Ticker
	quit   chan struct{}
	logger *zap.Logger
}

func NewScheduler(logger *zap.Logger) *Scheduler {
	return &Scheduler{logger: logger}
}

func (s *Scheduler) Start() {
	s.ticker = time.NewTicker(interval)
	s.quit = make(chan struct{})

	go func() {
		// Fires once immediately, not just on the first tick -- a cold
		// start (Render free-tier wake, a crash restart) is exactly when
		// drift is most likely: a broker-side protective stop can fire
		// while this process is down (see engine/live.go's
		// placeProtectiveStop), and the longer reconcile waits to run, the
		// longer the app's own books stay wrong about a position that may
		// already be flat. Previously this waited out the full 30-minute
		// interval even right after boot.
		s.safeSweep()
		for {
			select {
			case <-s.ticker.C:
				s.safeSweep()
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	s.logger.Info("Reconciliation scheduler started", zap.Duration("interval", interval))
}

// safeSweep recovers a panic from one sweep rather than crashing the whole
// process -- an unhandled panic in ANY goroutine terminates the entire Go
// program, not just this scheduler.
func (s *Scheduler) safeSweep() {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("reconcile sweep panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
		}
	}()
	s.sweep()
}

func (s *Scheduler) Stop() {
	if s.quit != nil {
		close(s.quit)
		s.quit = nil
	}
}

// sweep reconciles every connected real-broker connection. Best-effort per
// connection: one broken session (lapsed hosted login, revoked
// credentials) must not stop the rest of the sweep, and there's no HTTP
// request here to report an error back to -- Run's own "error" status row
// is the only record a failed attempt leaves.
func (s *Scheduler) sweep() {
	var connections []models.BrokerConnection
	// Only brokers with a real adapter have anything to reconcile --
	// stub-adapter connections (see broker/stub.go) would just fail Login.
	if err := database.DB.Where("status = ? AND broker = ?", "connected", "motilal_oswal").
		Find(&connections).Error; err != nil {
		s.logger.Error("reconcile: failed to list broker connections", zap.Error(err))
		return
	}

	for _, conn := range connections {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		run := Run(ctx, conn)
		cancel()

		if run.Status == "error" {
			s.logger.Warn("reconcile: sweep skipped a connection",
				zap.String("connection_id", conn.ID.String()), zap.String("error", run.ErrorMessage))
		}
	}
}
