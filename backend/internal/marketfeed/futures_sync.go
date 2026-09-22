package marketfeed

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

// futuresContinuousInterval is the interval string the continuous "-FUT" series
// is stored under in market_bars. Deliberately the same "1day" every equity
// daily-bar read path already uses -- the "-FUT" ticker suffix is what
// namespaces it apart, so no read path needs to learn a new interval.
const futuresContinuousInterval = dailyBarInterval

// futuresSource labels every futures-derived row.
const futuresSource = "nse_bhavcopy"

// maxContinuousRebuildBars bounds how far back a daily incremental rebuild
// re-derives the continuous series -- enough to re-apply the most recent roll's
// back-adjustment to prior bars, not the whole 10-year history every night.
const maxContinuousRebuildBars = 900

// SyncFuturesRange backfills [from, to] one IST trading day at a time
// (throttled), upserting raw dated-contract bars into future_contract_bars,
// then rebuilding every catalogued underlying's continuous series in full.
func SyncFuturesRange(ctx context.Context, from, to time.Time, rule RollRule) error {
	httpc := &http.Client{Timeout: 30 * time.Second}
	from = istDay(from)
	to = istDay(to)

	fetched, missing := 0, 0
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if !IsTradingDay(d) {
			continue
		}
		rows, err := FetchFOBhavcopy(ctx, httpc, d)
		if err != nil {
			missing++
			zap.L().Debug("marketfeed: futures bhavcopy unavailable", zap.String("date", d.Format("2006-01-02")), zap.Error(err))
			time.Sleep(futuresPolitenessPause)
			continue
		}
		if err := storeRawFORows(rows); err != nil {
			zap.L().Warn("marketfeed: storing futures rows failed", zap.String("date", d.Format("2006-01-02")), zap.Error(err))
		} else {
			fetched++
		}
		time.Sleep(futuresPolitenessPause)
	}

	rebuilt := rebuildAllContinuous(ctx, 0, rule) // 0 = full depth
	checkLotSizeDrift()

	zap.L().Info("marketfeed: futures range sync complete",
		zap.Int("days_fetched", fetched), zap.Int("days_missing", missing), zap.Int("series_rebuilt", rebuilt))
	return nil
}

// SyncFuturesDay fetches one date's bhavcopy, upserts its raw rows, then
// rebuilds the trailing maxContinuousRebuildBars of every catalogued
// underlying's continuous series. Idempotent.
func SyncFuturesDay(ctx context.Context, date time.Time, rule RollRule) error {
	httpc := &http.Client{Timeout: 30 * time.Second}
	date = istDay(date)

	rows, err := FetchFOBhavcopy(ctx, httpc, date)
	if err != nil {
		return err
	}
	if err := storeRawFORows(rows); err != nil {
		return err
	}
	rebuildAllContinuous(ctx, maxContinuousRebuildBars, rule)
	checkLotSizeDrift()
	return nil
}

// storeRawFORows upserts FORows into future_contract_bars on
// (underlying, expiry, ts).
func storeRawFORows(rows []FORow) error {
	if len(rows) == 0 {
		return nil
	}
	db := marketDB()
	recs := make([]models.FutureContractBar, 0, len(rows))
	for _, r := range rows {
		if r.Underlying == "" || srcSettle(&r) <= 0 {
			continue
		}
		recs = append(recs, models.FutureContractBar{
			ID:           uuid.New(),
			Underlying:   r.Underlying,
			Expiry:       r.Expiry.UTC(),
			TS:           r.TradeDate.UTC(),
			Open:         r.Open,
			High:         r.High,
			Low:          r.Low,
			Close:        r.Close,
			Settle:       r.Settle,
			OpenInterest: r.OpenInterest,
			Volume:       r.Volume,
			LotSize:      r.LotSize,
			Source:       futuresSource,
			UpdatedAt:    time.Now(),
		})
	}
	if len(recs) == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "underlying"}, {Name: "expiry"}, {Name: "ts"}},
		DoUpdates: clause.AssignmentColumns([]string{"open", "high", "low", "close", "settle", "open_interest", "volume", "lot_size", "source", "updated_at"}),
	}).CreateInBatches(recs, 500).Error
}

// RebuildContinuousFromStore rebuilds every catalogued underlying's full-depth
// continuous "-FUT" series from whatever raw rows already sit in
// future_contract_bars, without fetching anything from NSE. For after a
// catalog regen (marketdata.FUTUnderlyings grew) when the raw history for the
// newly-added names is already there -- storeRawFORows keeps every bhavcopy
// row regardless of catalog membership, so a wider catalog often just needs
// its continuous series built, not a re-fetch of days already on file.
func RebuildContinuousFromStore(ctx context.Context, rule RollRule) int {
	n := rebuildAllContinuous(ctx, 0, rule)
	checkLotSizeDrift()
	return n
}

// rebuildAllContinuous rebuilds the continuous "-FUT" series for every
// catalogued underlying. lookbackBars <= 0 rebuilds full depth. Returns how
// many series it wrote.
func rebuildAllContinuous(ctx context.Context, lookbackBars int, rule RollRule) int {
	n := 0
	for _, c := range marketdata.FUTUnderlyings {
		select {
		case <-ctx.Done():
			return n
		default:
		}
		if c.Underlying == "" {
			continue
		}
		ticker, ok := marketdata.FuturesTickerFor(c.Underlying)
		if !ok {
			continue
		}
		nseSym := marketdata.NSESymbolForFutures(ticker)
		candles, err := buildContinuousFromStore(nseSym, lookbackBars, rule)
		if err != nil || len(candles) == 0 {
			continue
		}
		if err := StoreBars(ticker, futuresContinuousInterval, futuresSource, candles); err != nil {
			zap.L().Warn("marketfeed: storing continuous futures series failed", zap.String("ticker", ticker), zap.Error(err))
			continue
		}
		n++
	}
	return n
}

// buildContinuousFromStore reads future_contract_bars for one NSE symbol,
// groups by session, picks near/next month per session, and back-adjusts.
func buildContinuousFromStore(nseSymbol string, lookbackBars int, rule RollRule) ([]livemarket.Candle, error) {
	db := marketDB()
	var raw []models.FutureContractBar
	q := db.Where("underlying = ?", nseSymbol).Order("ts ASC, expiry ASC")
	if err := q.Find(&raw).Error; err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}

	// Group rows by session date. Every row of the same session shares the
	// EXACT same TS (storeRawFORows stamps them all from one istDay(date)
	// call for that fetch), so the key needs no further truncation -- an
	// earlier version did `.Truncate(24 * time.Hour)` here, which (combined
	// with BuildContinuous's own istDay(v.date) on the way out) silently
	// shifted every stored candle two calendar days earlier than its real
	// session: istDay() stores "IST midnight" as an 18:30-UTC-the-day-before
	// value, so truncating that to a UTC day floor and then re-deriving IST
	// midnight from it lands on the PREVIOUS day, not the original one.
	// Found 2026-09-22 -- every futures bar had been mislabeled since this
	// feature shipped, silently eating into the freshness gate's buffer.
	type sess struct {
		date time.Time
		rows []models.FutureContractBar
	}
	order := make([]time.Time, 0)
	bySess := make(map[time.Time]*sess)
	for _, r := range raw {
		key := r.TS.UTC()
		s, ok := bySess[key]
		if !ok {
			s = &sess{date: key}
			bySess[key] = s
			order = append(order, key)
		}
		s.rows = append(s.rows, r)
	}
	sort.Slice(order, func(i, j int) bool { return order[i].Before(order[j]) })

	// A stock that cycled off NSE's F&O-eligible list and back on leaves a
	// multi-year hole in its bhavcopy history with no trading days in
	// between -- there is no valid overlap day to back-adjust across a gap
	// like that, so splicing the two sides together produces one
	// nonsensical "session-to-session" return spanning years, not a day.
	// That single point dwarfs every real return in a volatility calc: found
	// 2026-09-22 via ADANIPOWER-FUT (a 2020->2026 gap producing a raw ~330%
	// "one-day" jump) and confirmed on two more symbols, all resuming on the
	// same date -- a real NSE F&O eligibility-list revision, not a data bug
	// on this app's side. maxSessionGapDays is generous enough to span any
	// real NSE holiday cluster (the longest is a handful of days) while
	// being far short of an eligibility gap (the observed gaps were
	// 3.6-6.8 YEARS): only the most recent contiguous run is kept, so a
	// reinstated stock earns a fresh, honest volatility history instead of
	// inheriting a comparison against trading that happened years earlier.
	const maxSessionGapDays = 15
	cut := 0
	for i := 1; i < len(order); i++ {
		if order[i].Sub(order[i-1]) > maxSessionGapDays*24*time.Hour {
			cut = i
		}
	}
	order = order[cut:]

	days := make([]ContinuousDay, 0, len(order))
	for _, key := range order {
		s := bySess[key]
		sort.Slice(s.rows, func(i, j int) bool { return s.rows[i].Expiry.Before(s.rows[j].Expiry) })
		// near = earliest expiry >= session date; next = the one after.
		var front, next *models.FutureContractBar
		for i := range s.rows {
			if s.rows[i].Expiry.Before(key) {
				continue
			}
			if front == nil {
				front = &s.rows[i]
				continue
			}
			if next == nil {
				next = &s.rows[i]
				break
			}
		}
		if front == nil {
			continue
		}
		cd := ContinuousDay{Date: key, Front: foRowFromBar(front)}
		if next != nil {
			cd.Next = foRowFromBar(next)
		}
		days = append(days, cd)
	}

	candles := BuildContinuous(days, rule)
	if lookbackBars > 0 && len(candles) > lookbackBars {
		candles = candles[len(candles)-lookbackBars:]
	}
	return candles, nil
}

func foRowFromBar(b *models.FutureContractBar) *FORow {
	return &FORow{
		Underlying:   b.Underlying,
		Expiry:       b.Expiry,
		TradeDate:    b.TS,
		Open:         b.Open,
		High:         b.High,
		Low:          b.Low,
		Close:        b.Close,
		Settle:       b.Settle,
		OpenInterest: b.OpenInterest,
		Volume:       b.Volume,
		LotSize:      b.LotSize,
	}
}

// checkLotSizeDrift compares the latest observed board lot per underlying
// against the checked-in catalog and raises one OpsAlert listing every
// mismatch, so an operator can regenerate FUTUnderlyings.
func checkLotSizeDrift() {
	db := marketDB()
	var latest []struct {
		Underlying string
		LotSize    int
	}
	// Most recent non-zero lot size per underlying.
	if err := db.Raw(`
		SELECT DISTINCT ON (underlying) underlying, lot_size
		FROM future_contract_bars
		WHERE lot_size > 0
		ORDER BY underlying, ts DESC
	`).Scan(&latest).Error; err != nil {
		zap.L().Debug("marketfeed: lot-size drift check query failed", zap.Error(err))
		return
	}

	observed := make(map[string]int, len(latest))
	for _, l := range latest {
		observed[l.Underlying] = l.LotSize
	}

	var drift []string
	for _, c := range marketdata.FUTUnderlyings {
		if c.Underlying == "" || c.LotSize <= 0 {
			continue
		}
		got, ok := observed[c.Underlying]
		if !ok || got == 0 {
			continue
		}
		if got != c.LotSize {
			drift = append(drift, fmt.Sprintf("%s: catalog %d, bhavcopy %d", c.Underlying, c.LotSize, got))
		}
	}
	if len(drift) == 0 {
		return
	}
	sort.Strings(drift)
	body := "The checked-in futures lot sizes disagree with the latest NSE F&O bhavcopy. " +
		"Regenerate marketdata.FUTUnderlyings with `cmd/futsync -regen-catalog`.\n\n" + joinLines(drift)
	if database.DB == nil {
		return
	}
	database.DB.Create(&models.OpsAlert{
		ID:       uuid.New(),
		Severity: models.AlertSeverityWarning,
		Source:   models.AlertSourceDataFeed,
		Title:    fmt.Sprintf("Futures lot-size drift on %d underlying(s)", len(drift)),
		Body:     body,
	})
}

func joinLines(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += "\n"
		}
		out += "  - " + s
	}
	return out
}
