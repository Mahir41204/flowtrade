package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
	"time"
)

// validTimeframes are the values models.Automation.Timeframe accepts --
// "1day" (the default, unchanged pre-existing behavior) plus every
// calendar bucket GET /api/market/candles already resamples daily bars into
// for chart viewing (see marketfeed.ResampleDaily), and "custom" for a
// fixed N-trading-day bucket (see CustomTimeframeDays on the model).
var validTimeframes = map[string]bool{
	"1day": true, "1week": true, "1month": true,
	"3month": true, "6month": true, "1year": true, "custom": true,
}

// ValidateTimeframe checks a deploy request's timeframe + custom day count
// before anything is persisted -- handlers.AutomationHandler.Create's
// caller. customDays is only meaningful (and only validated) when
// timeframe == "custom".
func ValidateTimeframe(timeframe string, customDays int) error {
	if timeframe == "" {
		return nil // empty means "1day", same as an explicit "1day"
	}
	if !validTimeframes[timeframe] {
		return fmt.Errorf("timeframe must be one of 1day, 1week, 1month, 3month, 6month, 1year, custom")
	}
	if timeframe == "custom" && (customDays < 2 || customDays > 90) {
		return fmt.Errorf("custom_timeframe_days must be between 2 and 90")
	}
	return nil
}

// resampleForTimeframe turns the raw daily candle set every automation's
// universe is loaded as (see buildUniverseCandles) into what a strategy
// deployed on a coarser timeframe actually sees. "1day"/empty is the
// identity -- returns daily straight through, so every automation that
// never opted into a coarser timeframe is completely unaffected by this
// existing at all, not just unaffected in practice.
func resampleForTimeframe(daily map[string][]marketdata.Candle, timeframe string, customDays int) map[string][]marketdata.Candle {
	if timeframe == "" || timeframe == "1day" {
		return daily
	}

	out := make(map[string][]marketdata.Candle, len(daily))
	bucketFn := calendarBucketFunc(timeframe)
	for symbol, candles := range daily {
		if timeframe == "custom" {
			out[symbol] = bucketByCount(candles, customDays)
		} else if bucketFn != nil {
			out[symbol] = bucketByCalendar(candles, bucketFn)
		} else {
			out[symbol] = candles // unrecognized timeframe: fail open to daily for this symbol
		}
	}
	return out
}

// calendarBucketFunc mirrors marketfeed.bucketKeyFunc exactly (same bucket
// boundaries as the chart-viewing endpoint uses for these same timeframe
// names) -- kept as its own copy rather than an import because
// internal/marketfeed operates on models.MarketBar, not
// marketdata.Candle, and threading a conversion through just to share six
// lines of switch statement isn't worth the coupling.
func calendarBucketFunc(timeframe string) func(ts int64) string {
	switch timeframe {
	case "1week":
		return func(ts int64) string {
			year, week := time.UnixMilli(ts).UTC().ISOWeek()
			return fmt.Sprintf("%d-W%02d", year, week)
		}
	case "1month":
		return func(ts int64) string {
			t := time.UnixMilli(ts).UTC()
			return fmt.Sprintf("%d-%02d", t.Year(), int(t.Month()))
		}
	case "3month":
		return func(ts int64) string {
			t := time.UnixMilli(ts).UTC()
			quarter := (int(t.Month())-1)/3 + 1
			return fmt.Sprintf("%d-Q%d", t.Year(), quarter)
		}
	case "6month":
		return func(ts int64) string {
			t := time.UnixMilli(ts).UTC()
			half := (int(t.Month())-1)/6 + 1
			return fmt.Sprintf("%d-H%d", t.Year(), half)
		}
	case "1year":
		return func(ts int64) string { return fmt.Sprintf("%d", time.UnixMilli(ts).UTC().Year()) }
	default:
		return nil
	}
}

// bucketByCalendar merges consecutive (already-ascending) daily candles that
// share a calendar key into one OHLCV candle per key -- open/high/low/close
// aggregate normally, volume sums.
func bucketByCalendar(candles []marketdata.Candle, keyFn func(ts int64) string) []marketdata.Candle {
	if len(candles) == 0 {
		return nil
	}
	out := make([]marketdata.Candle, 0, len(candles)/5+1)
	cur := candles[0]
	curKey := keyFn(cur.Ts)
	for _, c := range candles[1:] {
		key := keyFn(c.Ts)
		if key != curKey {
			out = append(out, cur)
			cur = c
			curKey = key
			continue
		}
		if c.High > cur.High {
			cur.High = c.High
		}
		if c.Low < cur.Low {
			cur.Low = c.Low
		}
		cur.Close = c.Close
		cur.Volume += c.Volume
	}
	out = append(out, cur)
	return out
}

// bucketByCount merges every n consecutive daily candles into one, counted
// from the START of the stored history -- not calendar-aligned, so it isn't
// distorted by how many trading days actually fell in a given week/month
// (a bucket always covers the same NUMBER of bars, matching what "a custom
// N-day chart" means on a real charting platform). The final, possibly
// partial, bucket is kept rather than dropped -- a strategy needing to know
// "is this incomplete" already treats the newest bar as still-forming.
func bucketByCount(candles []marketdata.Candle, n int) []marketdata.Candle {
	if len(candles) == 0 || n < 1 {
		return nil
	}
	out := make([]marketdata.Candle, 0, len(candles)/n+1)
	for i := 0; i < len(candles); i += n {
		end := i + n
		if end > len(candles) {
			end = len(candles)
		}
		cur := candles[i]
		for _, c := range candles[i+1 : end] {
			if c.High > cur.High {
				cur.High = c.High
			}
			if c.Low < cur.Low {
				cur.Low = c.Low
			}
			cur.Close = c.Close
			cur.Volume += c.Volume
		}
		out = append(out, cur)
	}
	return out
}
