package marketfeed

import (
	"flowtrade/internal/livemarket"
	"flowtrade/internal/models"
	"fmt"
	"time"
)

// ResampleDaily aggregates daily bars (oldest-first, as LoadBars returns
// them) into coarser candles -- one output bar per calendar bucket
// ("1week"|"1month"|"3month"|"6month"|"1year"), rather than fetching each
// granularity from Yahoo separately. Powers the long-horizon chart
// timeframes in handlers.GetCandles: with the full daily history since
// listing already stored (see DeepBackfill), every coarser view is just a
// different grouping of the same rows.
//
// Input must already be sorted ascending by TS -- LoadBars guarantees this,
// and this function does a single linear pass assuming it.
func ResampleDaily(bars []models.MarketBar, bucket string) []livemarket.Candle {
	keyFn := bucketKeyFunc(bucket)
	if keyFn == nil || len(bars) == 0 {
		return nil
	}

	out := make([]livemarket.Candle, 0, len(bars)/5+1)
	var cur livemarket.Candle
	var curKey string
	open := false

	flush := func() {
		if open {
			out = append(out, cur)
		}
	}

	for _, b := range bars {
		key := keyFn(b.TS)
		if !open || key != curKey {
			flush()
			cur = livemarket.Candle{Time: b.TS, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume}
			curKey = key
			open = true
			continue
		}
		if b.High > cur.High {
			cur.High = b.High
		}
		if b.Low < cur.Low {
			cur.Low = b.Low
		}
		cur.Close = b.Close
		cur.Volume += b.Volume
	}
	flush()

	return out
}

// bucketKeyFunc returns a function mapping a bar's timestamp to a string
// key identifying which output candle it belongs to -- consecutive bars
// sharing a key get merged into one. nil for an unrecognized bucket name.
func bucketKeyFunc(bucket string) func(t time.Time) string {
	switch bucket {
	case "1week":
		return func(t time.Time) string {
			year, week := t.ISOWeek()
			return fmt.Sprintf("%d-W%02d", year, week)
		}
	case "1month":
		return func(t time.Time) string {
			return fmt.Sprintf("%d-%02d", t.Year(), int(t.Month()))
		}
	case "3month":
		return func(t time.Time) string {
			quarter := (int(t.Month())-1)/3 + 1
			return fmt.Sprintf("%d-Q%d", t.Year(), quarter)
		}
	case "6month":
		return func(t time.Time) string {
			half := (int(t.Month())-1)/6 + 1
			return fmt.Sprintf("%d-H%d", t.Year(), half)
		}
	case "1year":
		return func(t time.Time) string { return fmt.Sprintf("%d", t.Year()) }
	default:
		return nil
	}
}
