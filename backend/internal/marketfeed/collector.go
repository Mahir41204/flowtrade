package marketfeed

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/models"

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

	// dailyMu guards lastDaily -- see dailyRefreshInterval.
	dailyMu   sync.Mutex
	lastDaily time.Time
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
			// 5 minutes: this cycle covers ~2530 symbols, but since
			// dailyRefreshInterval decoupled the heavier daily-bar fetch to
			// its own hourly cadence (2026-08-31), almost every pass here is
			// intraday-only -- lighter per-symbol work than when every pass
			// also pulled 300 daily bars per symbol. Sized to comfortably
			// clear even the once-an-hour pass that still does both, given
			// collectorConcurrency=30.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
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

// collectorConcurrency bounds how many symbols are fetched from Yahoo at
// once. One-at-a-time collection was fine at the original ~500-symbol NIFTY
// 500 universe (a full sequential pass comfortably fit inside one cycle's
// timeout) but stops being viable at the 2000+ symbols the 2026-08-23
// beyond-NIFTY-500 expansion added: a single in-flight request at a time
// can't finish a full pass before the cycle timeout, so the SAME prefix of
// the (fixed-order) symbol list would get refreshed every cycle while the
// rest never would -- silently starving most of the universe of fresh data
// forever, not just slowing it down. 15 mirrors the concurrency the one-off
// script that fetched this expanded universe's own seed data used against
// the same unauthenticated Yahoo endpoint, for ~2000 symbols, with zero
// failures.
//
// Raised 15 -> 30 on 2026-08-31 alongside the 5-minute cadence restore: a
// tighter poll interval gives each pass a shorter wall-clock budget to clear
// the same ~2530 symbols in, so throughput needs to roughly double to match.
const collectorConcurrency = 30

// intradayOutputSize is how many recent intraday bars each fetch requests.
// 15 bars at the "5min" default granularity is 75 minutes of history per
// call -- comfortable overlap even if a single cycle is delayed or dropped,
// without carrying the far larger payload a full session's worth (120 bars,
// the pre-2026-08-31 value, meant for a much slower ~hourly cadence where
// each fetch had to bridge a longer gap) would cost on every 5-minute pass.
const intradayOutputSize = 15

// dailyRefreshInterval decouples the daily-bar fetch from the intraday poll
// cycle. Before 2026-08-31, collectOnce fetched BOTH intraday and daily bars
// for every symbol on every pass -- 2 real Yahoo calls/symbol/cycle even
// though MarketFeedDailyCallBudget's formula (see PollInterval) only ever
// modeled 1. That mismatch was invisible at the old ~hourly cadence but
// would have doubled real call volume the moment the budget was raised to
// restore a 5-minute cadence. Daily bars only change once per session at
// most, so topping them up hourly (matched against collectOnce's own
// lastDaily bookkeeping, not a separate ticker) is more than fresh enough
// for what reads them -- GetCandles' longer chart timeframes and
// Momentum12_1's 260-bar window -- while keeping the hot intraday path down
// to the 1 call/symbol/cycle the budget is actually sized for.
const dailyRefreshInterval = time.Hour

// dailyBackfillOutputSize is the daily-bar fetch size used ONLY on this
// collector's very first daily-inclusive pass (c.lastDaily still its zero
// value at boot). 300, not a rounder 250: Momentum12_1
// (internal/engine/strategies.go) needs 260 daily bars, and Yahoo buckets
// outputSize>250 into a "2y" range instead of "1y" (see yahooInterval) --
// same one call per symbol, just a wider window.
const dailyBackfillOutputSize = 300

// dailyTopUpOutputSize is the daily-bar fetch size used on every daily pass
// AFTER the first. Deliberately small: once the full window is stored, the
// only bar that legitimately still needs refreshing is today's (still
// forming) one -- see pacing.go's "the CURRENT day's daily bar keeps
// updating through the session" comment. Requesting the full
// dailyBackfillOutputSize window on every hourly pass doesn't just waste a
// larger Yahoo payload for no reason: StoreBars upserts EVERY bar in the
// response, including ones for calendar days that already closed and
// should be immutable, and re-running that upsert can silently rewrite an
// already-settled day's close -- found live 2026-09-02, when a
// MAStackDirectEntry entry that was valid the moment it fired got closed by
// its own exit rule ~15 minutes later with no real price movement in
// between: an hourly daily-bar refresh landed in the gap and nudged the
// stored 20-day trailing average across the entry's threshold. 5 leaves
// enough margin to also refresh a day or two of legitimately-still-settling
// history (or bridge a missed pass across a long weekend) without
// re-touching the other ~295 days DeepBackfill and the first pass already
// captured.
const dailyTopUpOutputSize = 5

// dailyOutputSizeFor picks the daily-bar fetch size for a pass, split out as
// its own pure function so the first-pass/top-up choice above is unit
// testable without a live provider or database.
func dailyOutputSizeFor(firstDailyPass bool) int {
	if firstDailyPass {
		return dailyBackfillOutputSize
	}
	return dailyTopUpOutputSize
}

// collectOnce fetches and stores one round of bars, spread across a bounded
// pool of workers rather than one request at a time (see collectorConcurrency).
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

	// includeDaily gates the once-per-dailyRefreshInterval daily-bar fetch
	// (see that constant's doc comment). now() is called once here rather
	// than per-worker so every symbol in this pass agrees on whether it's
	// "a daily pass" -- lastDaily is updated eagerly (before the fetches
	// actually run) so a slow pass can't leave the window open for a
	// concurrent second pass to also decide it owes a daily fetch.
	c.dailyMu.Lock()
	firstDailyPass := c.lastDaily.IsZero()
	includeDaily := firstDailyPass || c.now().Sub(c.lastDaily) >= dailyRefreshInterval
	if includeDaily {
		c.lastDaily = c.now()
	}
	c.dailyMu.Unlock()

	dailyOutputSize := dailyOutputSizeFor(firstDailyPass)

	symbols := make(chan string)
	go func() {
		defer close(symbols)
		for _, symbol := range c.cfg.Symbols {
			select {
			case <-ctx.Done():
				return
			case <-c.stop:
				return
			case symbols <- symbol:
			}
		}
	}()

	var mu sync.Mutex
	var stored, failed int
	record := func(n int, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			failed++
		} else {
			stored += n
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < collectorConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for symbol := range symbols {
				if intraday {
					record(c.collectSymbol(ctx, symbol, c.cfg.IntradayInterval, intradayOutputSize))
				}
				if includeDaily {
					record(c.collectSymbol(ctx, symbol, dailyBarInterval, dailyOutputSize))
				}
			}
		}()
	}
	wg.Wait()

	zap.L().Info("marketfeed: collection complete",
		zap.Int("bars_stored", stored), zap.Int("symbols_failed", failed),
		zap.Bool("intraday", intraday), zap.Bool("daily", includeDaily),
		zap.Int("daily_output_size", dailyOutputSize))
}

func (c *Collector) collectSymbol(ctx context.Context, symbol, interval string, outputSize int) (int, error) {
	bars, err := c.provider.Candles(ctx, symbol, interval, outputSize)
	if err != nil {
		// Warn, not Debug: this deployment runs zap.NewProduction(), whose
		// default level is INFO -- a Debug call here is silently dropped and
		// a symbol can fail every single cycle with nothing to show for it
		// in production logs (the same blind spot found and fixed in
		// motilaloswal/trading.go's decode-miss logging).
		zap.L().Warn("marketfeed: candle fetch failed",
			zap.String("symbol", symbol), zap.String("interval", interval), zap.Error(err))
		return 0, err
	}
	if len(bars) == 0 {
		return 0, nil
	}
	return len(bars), StoreBars(symbol, interval, "yahoo", bars)
}

// marketDB resolves which *gorm.DB connection market_bars actually lives on.
// Prefers database.MarketDB (set by database.ConnectMarketData(), which
// itself falls back to database.DB when no split is configured -- see that
// function's own doc comment), but falls back to database.DB directly when
// MarketDB is nil. That second fallback matters for tests: many test files
// across this codebase set database.DB directly as their own local setup
// (grep for "database.DB = db") without knowing this split exists, and
// there's no single chokepoint to make them all call ConnectMarketData()
// too -- this keeps every one of them working unchanged rather than
// requiring each to be found and patched individually.
func marketDB() *gorm.DB {
	if database.MarketDB != nil {
		return database.MarketDB
	}
	return database.DB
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

	return marketDB().Clauses(clause.OnConflict{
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
	db := marketDB()
	if db == nil {
		return nil, gorm.ErrInvalidDB
	}
	if limit <= 0 {
		limit = 100
	}

	// Newest-first with a limit, then reversed -- ordering ascending and
	// limiting would return the OLDEST rows, not the most recent ones.
	var rows []models.MarketBar
	if err := db.
		Where("symbol = ? AND interval = ?", symbol, interval).
		Order("ts DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}

	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// LoadBarsForSymbols batch-loads the latest `limit` bars per symbol, oldest-
// first within each symbol's own slice (same convention as LoadBars), in ONE
// round trip instead of one query per symbol.
//
// Built for internal/engine's per-tick buildUniverseCandles, which used to
// call LoadBars once per marketdata.NSESymbols entry -- fine at ~500 symbols,
// but after the 2026-08-23 beyond-NIFTY-500 expansion (~2530 symbols) that
// was 2500+ sequential round trips on EVERY tick (every 8s for
// SimulationRuntime), which is what actually blew a tick's wall-clock time
// well past its own interval budget (see internal/engine/load_test.go's
// TestSimulationTickCompletesWithinIntervalForManyUsersAndAutomations) --
// not the per-automation work, which hadn't changed at all.
//
// Uses a LATERAL join, not the window-function ("ROW_NUMBER() OVER
// (PARTITION BY symbol ...) ... WHERE rn <= N") form this originally shipped
// with. That form needs Postgres to read and sort EVERY matching row for
// EVERY requested symbol before it can discard anything past N -- fine at
// the 900-bar-per-symbol depth this ran against for months, but once
// deepBackfillRange widened to 15 years (~3700 bars/symbol, 2026-08-29) that
// same query started reading ~4x more rows than it needed per symbol, and a
// live production alert (Supabase CPU >80%) traced straight back to it:
// EXPLAIN ANALYZE for just 3 old blue-chip symbols went from 5ms with this
// LATERAL form to *4 full seconds* with the window-function form, scanning
// 11,000+ rows to answer a "give me the latest 400" question. At the full
// ~2500-symbol universe, called every 8s by engine.buildUniverseCandles,
// that's what was driving the CPU alert.
//
// This form asks Postgres for each symbol's own trailing window directly:
// per symbol, an index-only backward scan on idx_bar_symbol_interval_ts
// (symbol, interval, ts) that stops after `limit` rows, via a Nested
// Loop/LATERAL rather than one giant sort over the combined result -- cost
// becomes O(symbols x limit) instead of O(symbols x rows-ever-stored), which
// is the whole fix. No new index needed; the existing one already supports
// an efficient backward scan per symbol, the old query just never asked for
// one. Still exactly N rows per symbol, not N total across every symbol
// combined, same correctness guarantee the window-function form existed for
// (see git history for why a plain `IN (...) ORDER BY ts DESC LIMIT N` was
// wrong to begin with).
func LoadBarsForSymbols(symbols []string, interval string, limit int) (map[string][]models.MarketBar, error) {
	out := make(map[string][]models.MarketBar, len(symbols))
	if len(symbols) == 0 {
		return out, nil
	}
	db := marketDB()
	if db == nil {
		return nil, gorm.ErrInvalidDB
	}
	if limit <= 0 {
		limit = 100
	}

	// Built as ARRAY[?,?,...] with one scalar placeholder per symbol, NOT
	// unnest(?::text[]) with the whole []string bound as a single array
	// parameter -- that form 500'd production on first deploy
	// (2026-08-29): "function pg_catalog.unnest(unknown) is not unique",
	// because gorm's postgres driver binds a Go []string here without the
	// type information a driver-level array parameter needs (this app
	// connects through Supabase's Supavisor pooler, which pushes gorm
	// toward its simple-protocol/text codepath rather than the binary
	// extended protocol that would normally carry the array's type OID).
	// symbol IN (?) elsewhere in this codebase works with a bare []string
	// specifically because gorm special-cases that exact "IN (?)" shape
	// and expands it into "IN (?,?,?...)" with individual scalar args
	// itself, before the driver ever sees a slice -- this does the same
	// expansion by hand for a shape gorm doesn't special-case.
	placeholders := make([]string, len(symbols))
	args := make([]interface{}, 0, len(symbols)+2)
	for i, sym := range symbols {
		placeholders[i] = "?"
		args = append(args, sym)
	}
	args = append(args, interval, limit)

	query := `
		SELECT b.id, b.symbol, b.interval, b.ts, b.open, b.high, b.low, b.close, b.volume, b.source, b.updated_at
		FROM unnest(ARRAY[` + strings.Join(placeholders, ",") + `]::text[]) AS s(symbol)
		CROSS JOIN LATERAL (
			SELECT * FROM market_bars mb
			WHERE mb.symbol = s.symbol AND mb.interval = ?
			ORDER BY mb.ts DESC
			LIMIT ?
		) b
		ORDER BY b.symbol, b.ts ASC
	`

	var rows []models.MarketBar
	err := db.Raw(query, args...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.Symbol] = append(out[r.Symbol], r)
	}
	return out, nil
}
