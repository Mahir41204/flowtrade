package main

// Temporary, not-committed local dev tool: mirrors internal/models.MarketBar
// rows (the market_bars table) from a source database into a destination
// database -- built so backtests can run against a LOCAL Postgres instead of
// the remote Supabase pooler (a full-universe backtest read history for
// ~2,500 symbols one query at a time over that pooler and took 40-60+
// minutes; the same data served from localhost is milliseconds per query).
//
// -full does ONE query per symbol (marketdata.CollectorSymbols(), the exact
// same list the real collector/backtest harness use), no row limit, no
// interval filter -- WHERE symbol = ? is backed directly by the
// (symbol, interval, ts) unique index, which measured a reliable 200-1500ms
// per call even over the remote pooler. Two faster-looking alternatives were
// tried and both failed against production's 2-minute statement_timeout:
//   - one giant unfiltered SELECT * (streamed ~491K of ~3.38M rows in 2min,
//     then got killed -- and the pgx driver reported that as a clean
//     end-of-rows, not an error, so it went unnoticed until row counts were
//     checked by hand)
//   - keyset pagination ordered by id (a random UUID) or ctid (needs a sort
//     with no supporting index) -- both forced Postgres to examine most/all
//     of the table per page instead of seeking, and timed out on page one
//
// Modes:
//
//	-full     Wipe the destination market_bars table and copy EVERY row from
//	          source, one symbol at a time. Needed the first time, and again
//	          any time new symbols get added or DeepBackfill runs against the
//	          source -- see the incremental note below for why.
//	(default) Incremental. Reads the destination's own MAX(ts), subtracts
//	          overlapWindow as a safety margin, and pulls every source row
//	          newer than that cutoff -- across ALL symbols, in ONE query,
//	          since that result set is small enough to stay well under the
//	          statement timeout -- then upserts (ON CONFLICT DO NOTHING on
//	          the (symbol, interval, ts) unique index all bars already
//	          carry). This does NOT discover a symbol that has no local rows
//	          yet: a brand-new symbol's backfilled history is almost
//	          entirely OLDER than the cutoff, so it would be silently
//	          skipped. Run -full again after any universe expansion or
//	          backfill run on the server.
//
// SOURCE_DATABASE_URL and DEST_DATABASE_URL are required env vars -- this
// never guesses a database to point at. Source is only ever read from.
//
// Delete this file after use; never commit it.

import (
	"database/sql"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	overlapWindow = 7 * 24 * time.Hour
	batchSize     = 2000 // per dest upsert
)

func main() {
	full := false
	for _, a := range os.Args[1:] {
		if a == "-full" || a == "--full" {
			full = true
		}
	}

	sourceURL := os.Getenv("SOURCE_DATABASE_URL")
	destURL := os.Getenv("DEST_DATABASE_URL")
	if sourceURL == "" || destURL == "" {
		fmt.Println("SOURCE_DATABASE_URL and DEST_DATABASE_URL must both be set.")
		os.Exit(1)
	}

	source := mustOpen(sourceURL)
	dest := mustOpen(destURL)

	if err := dest.AutoMigrate(&models.MarketBar{}); err != nil {
		panic(fmt.Sprintf("dest AutoMigrate failed: %v", err))
	}

	var cutoff time.Time
	if full {
		fmt.Println("Full sync requested: truncating destination market_bars ...")
		if err := dest.Exec("TRUNCATE TABLE market_bars").Error; err != nil {
			panic(fmt.Sprintf("truncate failed: %v", err))
		}
	} else {
		var maxTS sql.NullTime
		if err := dest.Raw("SELECT MAX(ts) FROM market_bars").Scan(&maxTS).Error; err != nil {
			panic(fmt.Sprintf("reading local max(ts) failed: %v", err))
		}
		if maxTS.Valid {
			cutoff = maxTS.Time.Add(-overlapWindow)
			fmt.Printf("Incremental sync: pulling bars newer than %s (local max minus %s overlap) ...\n",
				cutoff.Format("2 Jan 2006"), overlapWindow)
		} else {
			fmt.Println("Destination is empty -- doing a full sync instead.")
			full = true
		}
	}

	upsert := func(page []models.MarketBar) {
		for i := 0; i < len(page); i += batchSize {
			end := i + batchSize
			if end > len(page) {
				end = len(page)
			}
			chunk := page[i:end]
			if err := dest.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "symbol"}, {Name: "interval"}, {Name: "ts"}},
				DoNothing: true,
			}).Create(&chunk).Error; err != nil {
				panic(fmt.Sprintf("upsert batch failed: %v", err))
			}
		}
	}

	rowCount := 0

	if full {
		symbols := marketdata.CollectorSymbols()
		for i, sym := range symbols {
			var page []models.MarketBar
			if err := source.Model(&models.MarketBar{}).Where("symbol = ?", sym).Find(&page).Error; err != nil {
				panic(fmt.Sprintf("source query failed for %s (after %d rows, %d/%d symbols): %v", sym, rowCount, i, len(symbols), err))
			}
			if len(page) > 0 {
				upsert(page)
				rowCount += len(page)
			}
			fmt.Printf("\r[%d/%d] %s: %d rows (%d total)...          ", i+1, len(symbols), sym, len(page), rowCount)
		}
	} else {
		var page []models.MarketBar
		q := source.Model(&models.MarketBar{})
		if !cutoff.IsZero() {
			q = q.Where("ts > ?", cutoff)
		}
		if err := q.Find(&page).Error; err != nil {
			panic(fmt.Sprintf("incremental source query failed: %v", err))
		}
		if len(page) > 0 {
			upsert(page)
			rowCount += len(page)
		}
		fmt.Printf("%d rows synced...", rowCount)
	}

	fmt.Printf("\nDone: %d rows synced.\n", rowCount)
}

func mustOpen(dsn string) *gorm.DB {
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		panic(fmt.Sprintf("connect failed: %v", err))
	}
	return db
}
