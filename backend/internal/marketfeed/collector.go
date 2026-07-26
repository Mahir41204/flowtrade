package marketfeed

import (
	"context"
	"math"
	"sync"
	"time"

	"ruleforge/internal/database"
	"ruleforge/internal/livemarket"
	"ruleforge/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Config controls the collector's cadence and appetite for upstream calls.
type Config struct {
	// DailyCallBudget is the number of upstream requests one session may
	// spend. See PollInterval -- the cadence is derived from this rather
	// than hardcoded, because MO publishes no rate limit to divide by.
	DailyCallBudget int
	// MinInterval / MaxInterval clamp the derived cadence.
	MinInterval time.Duration
	MaxInterval time.Duration
	// IntradayInterval is the bar granularity stored during the session.
	IntradayInterval string
	// Symbols is the universe to keep current.
	Symbols []string
}

// Collector polls a Provider during market hours and persists bars.
//
// It deliberately holds no per-request state and owns its own goroutine:
// Start returns immediately and Stop blocks until the loop has exited, so
// main.go can defer Stop without leaking a ticker across a restart.
type Collector struct {
	cfg      Config
	provider livemarket.Provider

	stop     chan struct{}
	stopped  chan struct{}
	stopOnce sync.Once
	now      func() time.Time
}

func New(provider livemarket.Provider, cfg Config) *Collector {
	if cfg.IntradayInterval == "" {
		cfg.IntradayInterval = "5min"
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = 30 * time.Second
	}
	if cfg.MaxInterval <= 0 {
		cfg.MaxInterval = 15 * time.Minute
	}
	return &Collector{
		cfg:      cfg,
		provider: provider,
		stop:     make(chan struct{}),
		stopped:  make(chan struct{}),
		now:      time.Now,
	}
}

// Interval reports the cadence derived from the configured budget.
func (c *Collector) Interval() time.Duration {
	return PollInterval(c.cfg.DailyCallBudget, len(c.cfg.Symbols), c.cfg.MinInterval, c.cfg.MaxInterval)
}

func (c *Collector) Start() {
	interval := c.Interval()
	zap.L().Info("marketfeed: collector starting",
		zap.Int("symbols", len(c.cfg.Symbols)),
		zap.Int("daily_call_budget", c.cfg.DailyCallBudget),
		zap.Duration("poll_interval", interval),
		zap.String("intraday_interval", c.cfg.IntradayInterval),
		zap.Bool("market_open_now", IsMarketOpen(c.now())))

	go c.run(interval)
}

func (c *Collector) Stop() {
	c.stopOnce.Do(func() { close(c.stop) })
	<-c.stopped
}

func (c *Collector) run(interval time.Duration) {
	defer close(c.stopped)

	// Backfill immediately so charts have history on first boot instead of
	// waiting for bars to accumulate one session at a time.
	c.collectOnce(context.Background())

	timer := time.NewTimer(c.waitFor(interval))
	defer timer.Stop()

	for {
		select {
		case <-c.stop:
			zap.L().Info("marketfeed: collector stopped")
			return
		case <-timer.C:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			c.collectOnce(ctx)
			cancel()
			timer.Reset(c.waitFor(interval))
		}
	}
}

// waitFor returns how long to sleep before the next poll: the normal
// interval while the session is live, otherwise straight through to the next
// open. Sleeping to the open is what implements "data fetched at 15:30 is
// held until 09:15 the next trading day" -- nothing overwrites the stored
// bars in between because nothing runs.
func (c *Collector) waitFor(interval time.Duration) time.Duration {
	now := c.now()
	if IsMarketOpen(now) {
		return interval
	}

	wait := NextOpen(now).Sub(now.In(IST))
	if wait < time.Minute {
		wait = time.Minute
	}
	zap.L().Info("marketfeed: market closed, sleeping until next session",
		zap.Time("next_open_ist", NextOpen(now)),
		zap.Duration("sleeping_for", wait))
	return wait
}

// collectOnce fetches and stores one round of bars.
func (c *Collector) collectOnce(ctx context.Context) {
	if len(c.cfg.Symbols) == 0 {
		return
	}
	if database.DB == nil {
		zap.L().Warn("marketfeed: skipping collection, database not ready")
		return
	}

	// Outside the session, still refresh daily bars once so an overnight or
	// weekend boot has history to draw -- but skip the intraday sampling,
	// which would only re-record a static close.
	intraday := IsMarketOpen(c.now())

	var stored, failed int
	for _, symbol := range c.cfg.Symbols {
		select {
		case <-c.stop:
			return
		default:
		}

		if intraday {
			n, err := c.collectSymbol(ctx, symbol, c.cfg.IntradayInterval, 120)
			if err != nil {
				failed++
			} else {
				stored += n
			}
		}

		// 300, not a rounder 250: Momentum12_1 (internal/engine/strategies.go)
		// needs 260 daily bars, so 250 left it permanently just short. Yahoo
		// buckets outputSize>250 into a "2y" range instead of "1y" (see
		// yahooInterval) -- same one call per symbol, just a wider window.
		n, err := c.collectSymbol(ctx, symbol, dailyBarInterval, 300)
		if err != nil {
			failed++
			continue
		}
		stored += n
	}

	zap.L().Info("marketfeed: collection complete",
		zap.Int("bars_stored", stored), zap.Int("symbols_failed", failed),
		zap.Bool("intraday", intraday))
}

func (c *Collector) collectSymbol(ctx context.Context, symbol, interval string, outputSize int) (int, error) {
	bars, err := c.provider.Candles(ctx, symbol, interval, outputSize)
	if err != nil {
		zap.L().Debug("marketfeed: candle fetch failed",
			zap.String("symbol", symbol), zap.String("interval", interval), zap.Error(err))
		return 0, err
	}
	if len(bars) == 0 {
		return 0, nil
	}
	return len(bars), StoreBars(symbol, interval, "yahoo", bars)
}

// StoreBars upserts bars on the (symbol, interval, ts) unique index. Upsert
// rather than insert because the bar covering the current interval keeps
// changing as ticks arrive -- its high, low, close and volume are only final
// once that interval has elapsed.
func StoreBars(symbol, interval, source string, bars []livemarket.Candle) error {
	if len(bars) == 0 {
		return nil
	}
	bars = dropBadTicks(bars)

	rows := make([]models.MarketBar, 0, len(bars))
	for _, b := range bars {
		if b.Time.IsZero() {
			continue
		}
		rows = append(rows, models.MarketBar{
			ID:        uuid.New(),
			Symbol:    symbol,
			Interval:  interval,
			TS:        b.Time.UTC(),
			Open:      b.Open,
			High:      b.High,
			Low:       b.Low,
			Close:     b.Close,
			Volume:    b.Volume,
			Source:    source,
			UpdatedAt: time.Now(),
		})
	}
	if len(rows) == 0 {
		return nil
	}

	return database.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "symbol"}, {Name: "interval"}, {Name: "ts"}},
		DoUpdates: clause.AssignmentColumns([]string{"open", "high", "low", "close", "volume", "source", "updated_at"}),
	}).CreateInBatches(rows, 200).Error
}

// badTickSpikeRatio and badTickRevertRatio define what "spikes then
// immediately reverts" means: close at least 3x (or 1/3x) the neighbors on
// both sides counts as a spike; ending within 20% of where it started
// counts as a revert. Deliberately wide margins -- a REAL move that big
// (halt-and-reopen, a genuine one-day circuit-breaker event) essentially
// never fully reverts the very next session, so this is tuned to catch
// vendor data errors, not to second-guess real volatility.
const (
	badTickSpikeRatio  = 3.0
	badTickRevertRatio = 0.20
)

// dropBadTicks removes a single-bar spike-then-revert pattern: a bar whose
// close differs from BOTH its immediate neighbors by badTickSpikeRatio,
// where the neighbors are themselves close to each other (the series
// "reverts" right after). Found by hand while validating internal/backtest
// against real history -- Yahoo's archived NSE data has a handful of these
// (e.g. BAJFINANCE prints 252.95 on 2005-07-28 against a real ~2.3 level
// the day before AND the day after; nothing corporate happened, it's a bad
// tick in the vendor's own archive). A genuine stock split is a permanent
// step change adjclose corrects for (see yahoo.go's toCandles); this is
// the different, narrower case of a print that's simply wrong and reverts
// on its own -- adjclose does nothing for it because there was no real
// corporate action to adjust for.
func dropBadTicks(bars []livemarket.Candle) []livemarket.Candle {
	if len(bars) < 3 {
		return bars
	}
	out := make([]livemarket.Candle, 0, len(bars))
	out = append(out, bars[0])
	for i := 1; i < len(bars)-1; i++ {
		prev, cur, next := bars[i-1].Close, bars[i].Close, bars[i+1].Close
		if isBadTick(prev, cur, next) {
			continue // drop the spike bar entirely, leaving a 1-day gap
		}
		out = append(out, bars[i])
	}
	out = append(out, bars[len(bars)-1])
	return out
}

func isBadTick(prev, cur, next float64) bool {
	if prev <= 0 || cur <= 0 || next <= 0 {
		return false
	}
	spikedUp := cur > prev*badTickSpikeRatio && cur > next*badTickSpikeRatio
	spikedDown := cur*badTickSpikeRatio < prev && cur*badTickSpikeRatio < next
	if !spikedUp && !spikedDown {
		return false
	}
	// The neighbors themselves must be close to each other -- otherwise
	// this could be the FIRST or LAST bar of a real, permanent move that
	// just happens to look spiky from one side.
	revert := math.Abs(next-prev) < prev*badTickRevertRatio
	return revert
}

// LoadBars reads stored bars oldest-first, which is the order charts expect.
func LoadBars(symbol, interval string, limit int) ([]models.MarketBar, error) {
	if database.DB == nil {
		return nil, gorm.ErrInvalidDB
	}
	if limit <= 0 {
		limit = 100
	}

	// Newest-first with a limit, then reversed -- ordering ascending and
	// limiting would return the OLDEST rows, not the most recent ones.
	var rows []models.MarketBar
	if err := database.DB.
		Where("symbol = ? AND interval = ?", symbol, interval).
		Order("ts DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}

	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}
