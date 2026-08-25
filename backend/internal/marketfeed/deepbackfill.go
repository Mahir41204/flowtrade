package marketfeed

import (
	"context"
	"flowtrade/internal/database"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/models"
	"time"

	"go.uber.org/zap"
)

// dailyBarInterval matches the granularity Collector.collectOnce stores
// daily bars under and GetCandles reads them back by.
const dailyBarInterval = "1day"

// deepBackfillThresholdBars is how many stored daily bars a symbol needs
// before DeepBackfill considers it already done and skips re-fetching.
// Real per-symbol history varies (a symbol listed less than
// livemarket.deepBackfillRange (5 years) ago will never cross this on bar
// count alone -- Yahoo simply has nothing further back to give it), so this
// can't check "history starts N years ago" -- bar count is a proxy: ~750
// trading days is ~3 years, comfortably past what the regular collector
// (300 bars) ever stores on its own, so a symbol at or above this has been
// through DeepBackfill at least once rather than just the routine top-up.
const deepBackfillThresholdBars = 750

// deepBackfillPause is the delay between symbols -- Yahoo's chart endpoint
// is undocumented and unauthenticated (see yahoo.go's package doc comment);
// this is politeness, not a documented rate limit to satisfy.
const deepBackfillPause = 400 * time.Millisecond

// DeepBackfill fetches each symbol's daily history back to
// livemarket.deepBackfillRange (via YahooClient.FetchDailyHistory) and
// stores it, once -- unlike Collector, which only ever keeps the trailing
// ~300 daily bars current. Runs in the caller's goroutine; callers wanting
// this in the background should `go marketfeed.DeepBackfill(...)`
// themselves (see cmd/api/main.go), same pattern as everything else in
// this package.
//
// Skips a symbol that already has deepBackfillThresholdBars+ stored daily
// bars, so a restart doesn't re-fetch years of history per symbol every
// time -- this is a one-time-per-symbol job, not a recurring poll.
func DeepBackfill(ctx context.Context, yahoo *livemarket.YahooClient, symbols []string) {
	zap.L().Info("marketfeed: deep backfill starting", zap.Int("symbols", len(symbols)))

	var backfilled, skipped, failed int
	for _, symbol := range symbols {
		select {
		case <-ctx.Done():
			zap.L().Info("marketfeed: deep backfill cancelled",
				zap.Int("backfilled", backfilled), zap.Int("skipped", skipped))
			return
		default:
		}

		if storedBarCount(symbol, dailyBarInterval) >= deepBackfillThresholdBars {
			skipped++
			continue
		}

		bars, err := yahoo.FetchDailyHistory(ctx, symbol)
		if err != nil {
			failed++
			zap.L().Debug("marketfeed: deep backfill fetch failed", zap.String("symbol", symbol), zap.Error(err))
			time.Sleep(deepBackfillPause)
			continue
		}
		if err := StoreBars(symbol, dailyBarInterval, "yahoo", bars); err != nil {
			failed++
			zap.L().Warn("marketfeed: deep backfill store failed", zap.String("symbol", symbol), zap.Error(err))
			time.Sleep(deepBackfillPause)
			continue
		}

		backfilled++
		zap.L().Debug("marketfeed: deep backfill stored symbol",
			zap.String("symbol", symbol), zap.Int("bars", len(bars)))
		time.Sleep(deepBackfillPause)
	}

	zap.L().Info("marketfeed: deep backfill complete",
		zap.Int("backfilled", backfilled), zap.Int("skipped_already_done", skipped), zap.Int("failed", failed))
}

func storedBarCount(symbol, interval string) int64 {
	if database.DB == nil {
		return 0
	}
	var count int64
	database.DB.Model(&models.MarketBar{}).
		Where("symbol = ? AND interval = ?", symbol, interval).
		Count(&count)
	return count
}
