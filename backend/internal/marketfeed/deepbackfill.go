package marketfeed

import (
	"context"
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
// livemarket.deepBackfillRange (15 years) ago will never cross this on bar
// count alone -- Yahoo simply has nothing further back to give it), so this
// can't check "history starts N years ago" -- bar count is a proxy: ~3000
// trading days is a little under 15 years' worth minus a safety margin,
// comfortably past what the regular collector (300 bars) ever stores on its
// own, so a symbol at or above this has genuinely been through DeepBackfill
// at the current deepBackfillRange rather than just the routine top-up.
//
// Deliberately raised from 750 (~3 years) to 3000 when deepBackfillRange
// widened from "3y" to "15y" (2026-08-29, see that constant's own doc
// comment) -- every symbol backfilled under the old 3-year cap already sits
// at ~900 stored bars, comfortably below 750's old bar but now correctly
// BELOW 3000 too, so this widening is what makes DeepBackfill recognize
// those symbols as due for a deeper re-fetch instead of skipping them
// forever as "already done". A threshold left at 750 would have silently
// frozen the whole existing universe at its old 3-year depth even after
// deepBackfillRange itself changed.
const deepBackfillThresholdBars = 3000

// deepBackfillPause is the delay between symbols -- Yahoo's chart endpoint
// is undocumented and unauthenticated (see yahoo.go's package doc comment);
// this is politeness, not a documented rate limit to satisfy.
const deepBackfillPause = 400 * time.Millisecond

// deepBackfillStartupDelay staggers DeepBackfill away from Collector's own
// boot-time pass (run() calls collectOnce immediately, before its ticker
// even starts -- see that comment). Both fire from the same cmd/api/main.go
// boot sequence on every restart/deploy, competing for the same
// unauthenticated Yahoo endpoint and the same DB connection pool at the
// exact moment the process is least warmed up. Added 2026-08-31 alongside
// the collector's cadence restore, which raised how often that boot-time
// collision recurs in practice by shortening the steady-state poll
// interval; DeepBackfill itself is cheap per restart (deepBackfillThresholdBars
// skips anything already backfilled) so this only delays the rarer case of a
// genuinely new symbol's first-ever fetch, not a resource contention risk.
const deepBackfillStartupDelay = 3 * time.Minute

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
	select {
	case <-ctx.Done():
		return
	case <-time.After(deepBackfillStartupDelay):
	}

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
	db := marketDB()
	if db == nil {
		return 0
	}
	var count int64
	db.Model(&models.MarketBar{}).
		Where("symbol = ? AND interval = ?", symbol, interval).
		Count(&count)
	return count
}
