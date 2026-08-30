package marketfeed

import (
	"sort"
	"time"

	"flowtrade/internal/livemarket"
)

// -----------------------------------------------------------------------------
// CONTINUOUS BACK-ADJUSTED SINGLE-STOCK FUTURES SERIES
// -----------------------------------------------------------------------------
// A single-stock future expires monthly, so no one dated contract has enough
// history to backtest. BuildContinuous stitches the near-month contract's
// end-of-day settlement history into ONE continuous daily series per underlying
// by ratio (Panama) back-adjustment:
//
//   - The series follows the near-month contract, rolling to the next month
//     `OffsetDays` sessions before the near month's last trading session
//     (liquidity has already migrated by then).
//   - At each roll, factor = nextContractSettle / nearContractSettle measured
//     on the overlap session, and EVERY bar at or before that roll is
//     multiplied by the running product of all later factors.
//   - The newest segment therefore has factor 1.0 -- the latest stored bar is
//     the real near-month price, so live sizing sees a true number -- and
//     per-segment percentage returns are preserved (which is what the
//     strategies actually compute on).
//
// Volume and open interest are carried from the source contract's row, NOT
// scaled -- a documented limitation.
// -----------------------------------------------------------------------------

// RollRule parameterises the roll timing.
type RollRule struct {
	// OffsetDays is how many trading sessions before the near-month's last
	// session to roll into the next month. 0 = roll on the last session; the
	// production default (config.FuturesRollOffsetDays) is 1.
	OffsetDays int
}

// ContinuousDay is one session's near- and next-month rows for a single
// underlying. Next may be nil when the next month isn't trading yet.
type ContinuousDay struct {
	Date  time.Time
	Front *FORow
	Next  *FORow
}

// srcPrice picks the settlement price, falling back to the traded close.
func srcSettle(r *FORow) float64 {
	if r == nil {
		return 0
	}
	if r.Settle > 0 {
		return r.Settle
	}
	return r.Close
}

// BuildContinuous returns one back-adjusted daily candle per input day, oldest
// first. Input need not be sorted. Days without a usable Front price are
// dropped.
func BuildContinuous(days []ContinuousDay, rule RollRule) []livemarket.Candle {
	if len(days) == 0 {
		return nil
	}
	// Defensive copy + chronological sort.
	work := make([]ContinuousDay, 0, len(days))
	for _, d := range days {
		if srcSettle(d.Front) <= 0 {
			continue
		}
		work = append(work, d)
	}
	if len(work) == 0 {
		return nil
	}
	sort.Slice(work, func(i, j int) bool { return work[i].Date.Before(work[j].Date) })

	offset := rule.OffsetDays
	if offset < 0 {
		offset = 0
	}

	// Segment = a maximal run of consecutive days whose Front contract is the
	// same expiry. Within a segment, the last `offset` days are re-sourced
	// from Next (the contract liquidity has rolled to) -- this is what makes
	// the roll happen `offset` sessions early.
	type dayView struct {
		date          time.Time
		open, high    float64
		low, closeP   float64
		settle        float64
		volume        int64
		oi            int64
		contractExp   time.Time // which contract this day is priced from
		overlapNext   float64   // Next contract settle on this day (for the roll ratio), 0 if unavailable
		overlapFront  float64   // Front contract settle on this day
	}

	views := make([]dayView, 0, len(work))

	// First pass: segment boundaries by Front expiry.
	segStart := 0
	flush := func(end int) {
		// [segStart, end) share one Front expiry.
		rollAt := end - offset
		if rollAt < segStart {
			rollAt = segStart // offset >= segment length: whole segment sources from Next
		}
		for i := segStart; i < end; i++ {
			d := work[i]
			var src *FORow
			var exp time.Time
			if i >= rollAt && d.Next != nil {
				src = d.Next
				exp = d.Next.Expiry
			} else {
				src = d.Front
				exp = d.Front.Expiry
			}
			openP := src.Open
			if openP <= 0 {
				openP = srcSettle(src)
			}
			highP := src.High
			if highP <= 0 {
				highP = srcSettle(src)
			}
			lowP := src.Low
			if lowP <= 0 {
				lowP = srcSettle(src)
			}
			v := dayView{
				date:         d.Date,
				open:         openP,
				high:         highP,
				low:          lowP,
				closeP:       srcSettle(src),
				settle:       srcSettle(src),
				volume:       src.Volume,
				oi:           src.OpenInterest,
				contractExp:  exp,
				overlapFront: srcSettle(d.Front),
			}
			if d.Next != nil {
				v.overlapNext = srcSettle(d.Next)
			}
			views = append(views, v)
		}
	}
	for i := 1; i < len(work); i++ {
		if !work[i].Front.Expiry.Equal(work[i-1].Front.Expiry) {
			flush(i)
			segStart = i
		}
	}
	flush(len(work))

	// Second pass: ratio back-adjust, newest -> oldest.
	out := make([]livemarket.Candle, len(views))
	factor := 1.0
	for i := len(views) - 1; i >= 0; i-- {
		v := views[i]
		out[i] = livemarket.Candle{
			Time:   istDay(v.date),
			Open:   v.open * factor,
			High:   v.high * factor,
			Low:    v.low * factor,
			Close:  v.closeP * factor,
			Volume: v.volume,
		}
		if i > 0 && !views[i].contractExp.Equal(views[i-1].contractExp) {
			// A roll happens between i-1 and i. The overlap ratio is measured
			// on day i-1, where Front is still the old contract and Next is
			// the new one.
			prev := views[i-1]
			if prev.overlapFront > 0 && prev.overlapNext > 0 {
				factor *= prev.overlapNext / prev.overlapFront
			}
			// else: no clean overlap -- leave factor unchanged (small level
			// gap rather than a wrong scale). The sync logs a count of these.
		}
	}
	return out
}

// SettleSeriesFor exposes just the adjusted settlement series (Time, Close) --
// handy for tests and for the eyeball check against the equity chart.
func SettleSeriesFor(days []ContinuousDay, rule RollRule) []livemarket.Candle {
	return BuildContinuous(days, rule)
}
