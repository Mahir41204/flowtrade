// futsync pulls NSE's end-of-day F&O bhavcopy, stores the raw dated single-
// stock-futures contracts in future_contract_bars, and rebuilds the continuous
// back-adjusted "<UNDERLYING>-FUT" series in market_bars. Unlike cmd/marketsync
// (an untracked local helper), this is a COMMITTED operational tool: it is
// re-run every time the futures catalog (marketdata.FUTUnderlyings) changes.
//
// Modes:
//
//	(default)         Incremental: sync the last few trading sessions and
//	                  rebuild the trailing continuous window.
//	-full             Backfill from today-FUTURES_BACKFILL_YEARS to today
//	                  (raw + full continuous rebuild). One-time, ~40-45 min.
//	-from / -to       Override the -full range (YYYY-MM-DD, IST).
//	-regen-catalog    Print a refreshed marketdata.FUTUnderlyings block from the
//	                  latest available bhavcopy, for a human to paste. No writes.
//	-rebuild-only     Rebuild every catalogued underlying's continuous series
//	                  from raw rows already in future_contract_bars -- no NSE
//	                  fetch. Run after a catalog regen adds names whose raw
//	                  history a prior -full/incremental run already stored.
//
// Reads DATABASE_URL (+ MARKET_DATA_DATABASE_URL when the market_bars split is
// configured) via the normal config path.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"

	"go.uber.org/zap"
)

var ist = time.FixedZone("IST", 5*3600+30*60)

func main() {
	var (
		full        = flag.Bool("full", false, "backfill the full FUTURES_BACKFILL_YEARS range")
		regen       = flag.Bool("regen-catalog", false, "print a refreshed FUTUnderlyings block and exit")
		rebuildOnly = flag.Bool("rebuild-only", false, "rebuild continuous series from stored raw rows, no NSE fetch")
		fromFlag    = flag.String("from", "", "start date YYYY-MM-DD (IST); overrides -full's default start")
		toFlag      = flag.String("to", "", "end date YYYY-MM-DD (IST); defaults to today")
		incrDays    = flag.Int("days", 6, "incremental mode: how many recent sessions to (re)sync")
	)
	flag.Parse()

	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)

	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()
	if err := models.MigrateMarketData(database.MarketDB); err != nil {
		fmt.Println("MigrateMarketData failed:", err)
		os.Exit(1)
	}

	rule := marketfeed.RollRule{OffsetDays: config.AppConfig.FuturesRollOffsetDays}
	ctx := context.Background()

	if *regen {
		httpc := &http.Client{Timeout: 30 * time.Second}
		// Walk back from today to the most recent day a bhavcopy exists.
		for d := time.Now().In(ist); ; d = d.AddDate(0, 0, -1) {
			rows, err := marketfeed.FetchFOBhavcopy(ctx, httpc, d)
			if err != nil || len(rows) == 0 {
				continue
			}
			fmt.Print(marketfeed.BuildCatalogFromBhavcopy(rows, d))
			return
		}
	}

	if *rebuildOnly {
		n := marketfeed.RebuildContinuousFromStore(ctx, rule)
		fmt.Printf("Rebuilt %d continuous series from stored raw rows.\n", n)
		return
	}

	to := time.Now().In(ist)
	if *toFlag != "" {
		to = mustDate(*toFlag)
	}

	if *full {
		from := to.AddDate(-config.AppConfig.FuturesBackfillYears, 0, 0)
		if *fromFlag != "" {
			from = mustDate(*fromFlag)
		}
		fmt.Printf("Full futures backfill: %s .. %s (roll offset %d)\n",
			from.Format("2006-01-02"), to.Format("2006-01-02"), rule.OffsetDays)
		if err := marketfeed.SyncFuturesRange(ctx, from, to, rule); err != nil {
			fmt.Println("SyncFuturesRange failed:", err)
			os.Exit(1)
		}
		fmt.Println("Done.")
		return
	}

	// Incremental.
	from := to.AddDate(0, 0, -*incrDays)
	fmt.Printf("Incremental futures sync: %s .. %s\n", from.Format("2006-01-02"), to.Format("2006-01-02"))
	if err := marketfeed.SyncFuturesRange(ctx, from, to, rule); err != nil {
		fmt.Println("sync failed:", err)
		os.Exit(1)
	}
	fmt.Println("Done.")
}

func mustDate(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", s, ist)
	if err != nil {
		fmt.Printf("bad date %q: %v\n", s, err)
		os.Exit(1)
	}
	return t
}
