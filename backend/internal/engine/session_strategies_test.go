package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// -----------------------------------------------------------------------------
// Test helpers
// -----------------------------------------------------------------------------

// istAt builds an instant on the given IST calendar date at hh:mm IST -- the
// only way to construct a meaningful ctx.Now for a strategy that reads the
// session clock.
func istAt(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, istZone)
}

// flatSeries builds n daily bars all at `price`, dated backwards from (and
// including) the IST date of `lastDay`, one calendar day apart. Bars are
// stamped 09:15 IST, matching how the collector stores real NSE daily bars
// (Yahoo timestamps them at the session open).
func flatSeries(n int, price float64, lastDay time.Time) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, n)
	base := istDate(lastDay).Add(9*time.Hour + 15*time.Minute)
	for i := n - 1; i >= 0; i-- {
		ts := base.AddDate(0, 0, -i)
		out = append(out, marketdata.Candle{
			Ts: ts.UnixMilli(), Open: price, High: price, Low: price, Close: price, Volume: 1000,
		})
	}
	return out
}

// withToday replaces the last bar's OHLC, which is how every test below
// stages "today opened at X and is currently trading at Y".
func withToday(series []marketdata.Candle, open, current float64) []marketdata.Candle {
	out := append([]marketdata.Candle{}, series...)
	last := &out[len(out)-1]
	last.Open = open
	last.Close = current
	last.High = maxFloat(open, current)
	last.Low = minFloat(open, current)
	return out
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func findTarget(targets []TargetPosition, symbol string) (TargetPosition, bool) {
	for _, t := range targets {
		if t.Symbol == symbol {
			return t, true
		}
	}
	return TargetPosition{}, false
}

// -----------------------------------------------------------------------------
// Session clock
// -----------------------------------------------------------------------------

func TestMinutesIntoSession(t *testing.T) {
	cases := []struct {
		hh, mm int
		want   int
	}{
		{9, 15, 0},    // the open
		{9, 45, 30},   // half an hour in
		{15, 30, 375}, // the close
		{9, 0, -15},   // pre-open auction, before the session
		{16, 0, 405},  // post-close session, after it
	}
	for _, c := range cases {
		got := minutesIntoSession(istAt(2026, 7, 30, c.hh, c.mm))
		if got != c.want {
			t.Errorf("minutesIntoSession(%02d:%02d) = %d, want %d", c.hh, c.mm, got, c.want)
		}
	}
}

// TestIsCurrentSessionBarRejectsYesterday guards the failure this whole
// mechanism exists for: acting on a stale bar as if it were today's, which
// produces no error and no rejection, just a strategy reading the wrong day's
// market. See session.go's header.
func TestIsCurrentSessionBarRejectsYesterday(t *testing.T) {
	now := istAt(2026, 7, 30, 9, 20)

	fresh := flatSeries(5, 100, now)
	if !isCurrentSessionBar(fresh, now) {
		t.Error("a series whose last bar is today's should be current")
	}

	stale := flatSeries(5, 100, now.AddDate(0, 0, -1))
	if isCurrentSessionBar(stale, now) {
		t.Error("a series whose last bar is yesterday's must NOT be treated as current")
	}

	if isCurrentSessionBar(nil, now) {
		t.Error("an empty series must never be treated as current")
	}
}

// TestLatestBarBeforeSkipsHolidayGaps is the cross-timezone alignment
// GlobalCueGap depends on. NSE and the US exchanges do not share a holiday
// calendar, so picking the overnight session by a fixed index offset would
// silently read the wrong day several times a year.
func TestLatestBarBeforeSkipsHolidayGaps(t *testing.T) {
	// A US series that trades Mon/Tue, is CLOSED Wed (a US holiday), and
	// resumes Thu. India trades all four days.
	mk := func(day int, close float64) marketdata.Candle {
		// US cash bars stamp 13:30 UTC = 19:00 IST, so they carry the same
		// IST calendar date as their US trading date.
		ts := time.Date(2026, 7, day, 13, 30, 0, 0, time.UTC)
		return marketdata.Candle{Ts: ts.UnixMilli(), Open: 100, High: close, Low: 100, Close: close}
	}
	ref := []marketdata.Candle{mk(27, 101), mk(28, 102), mk(30, 104)} // no bar for the 29th

	// India's session on the 30th: the newest completed US session before it
	// is the 28th, because the 29th was a US holiday.
	got, ok := latestBarBefore(ref, istAt(2026, 7, 30, 9, 20))
	if !ok {
		t.Fatal("expected a reference bar before 30 Jul")
	}
	if got.Close != 102 {
		t.Errorf("picked the wrong overnight session: close = %v, want 102 (28 Jul)", got.Close)
	}

	// And on the 31st it must be the 30th's bar -- the SAME-dated bar is
	// never eligible, which is what keeps a half-formed in-progress bar from
	// being read as a completed session.
	got, ok = latestBarBefore(ref, istAt(2026, 7, 31, 9, 20))
	if !ok || got.Close != 104 {
		t.Errorf("expected 30 Jul's bar (close 104) on 31 Jul, got ok=%v close=%v", ok, got.Close)
	}

	if _, ok := latestBarBefore(ref, istAt(2026, 7, 27, 9, 20)); ok {
		t.Error("no bar exists strictly before the first one; expected ok=false")
	}
}

// -----------------------------------------------------------------------------
// Strategy 23 -- PreOpenGapFade
// -----------------------------------------------------------------------------

// gapBase builds the series a gap-fade test needs: n bars rising at
// perBarPct, arranged so bar[n-2] closes at exactly prevClose (that IS
// yesterday's close, the level every gap below is measured against) and
// bar[n-1] is a placeholder for withToday to overwrite.
//
// It rises rather than being flat because PreOpenGapFade carries a 100-day
// trend filter, and on a flat series today's gapped-down price is by
// construction below its own trailing average -- so a flat fixture makes
// every setup fail the trend check instead of the rule under test. The slope
// is chosen so the 100-day average lands near 93, comfortably below every
// price these tests exercise, keeping each rejection attributable to the
// filter it is actually meant to be testing.
func gapBase(n int, prevClose, perBarPct float64, lastDay time.Time) []marketdata.Candle {
	out := flatSeries(n, prevClose, lastDay)
	for i := range out {
		price := prevClose
		steps := i - (n - 2)
		for s := 0; s < steps; s++ {
			price *= 1 + perBarPct/100
		}
		for s := 0; s > steps; s-- {
			price /= 1 + perBarPct/100
		}
		out[i].Open, out[i].High, out[i].Low, out[i].Close = price, price, price, price
	}
	return out
}

func gapFadeCtx(now time.Time, candles []marketdata.Candle, positions map[string]models.Position) StrategyContext {
	exitable := map[string]bool{}
	for sym := range positions {
		exitable[sym] = true
	}
	return StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "RELIANCE", Sector: "Energy"}},
		Candles:          map[string][]marketdata.Candle{"RELIANCE": candles},
		CurrentPositions: positions,
		Exitable:         exitable,
		Config:           StrategyConfig{},
		Capital:          500000,
		Now:              now,
	}
}

func TestPreOpenGapFadeEntersOnQualifyingGap(t *testing.T) {
	now := istAt(2026, 7, 30, 10, 0) // inside the 09:45-10:30 entry window
	// 200 flat bars at 100, then today opens at 98.5 (-1.5% gap) and has
	// recovered to 99.2 -- above the auction price, still below the 100 close.
	candles := withToday(gapBase(200, 100, 0.15, now), 98.5, 99.2)

	res := PreOpenGapFade(gapFadeCtx(now, candles, map[string]models.Position{}))

	target, ok := findTarget(res.Targets, "RELIANCE")
	if !ok {
		t.Fatalf("expected an entry, got %d targets", len(res.Targets))
	}
	if target.TargetWeight <= 0 {
		t.Errorf("expected a buy, got weight %v", target.TargetWeight)
	}
	if target.TriggeredRule != "preopen_gap_entry" {
		t.Errorf("rule = %q, want preopen_gap_entry", target.TriggeredRule)
	}
	// The stop must sit below the auction price so the Risk Engine's ATR /
	// fixed-risk sizing models have a real distance to size against.
	if target.StopLossPrice == nil || *target.StopLossPrice >= 98.5 {
		t.Errorf("expected a stop below the 98.5 auction price, got %v", target.StopLossPrice)
	}
}

func TestPreOpenGapFadeRejectsBadSetups(t *testing.T) {
	now := istAt(2026, 7, 30, 10, 0)
	base := gapBase(200, 100, 0.15, now)

	cases := []struct {
		name          string
		open, current float64
		when          time.Time
		why           string
	}{
		{"gap too small", 99.8, 99.9, now, "a 0.2% gap is noise, below minGapDownPct"},
		{"gap too large", 94.0, 95.0, now, "a 6% gap is news, not a dislocation that fills"},
		{"gap up", 101.5, 101.8, now, "long-only: gap-ups are not traded here"},
		{"no recovery yet", 98.5, 98.3, now, "still below the auction price, sellers still in control"},
		{"gap already filled", 98.5, 100.2, now, "nothing left to capture"},
		{"outside entry window", 98.5, 99.2, istAt(2026, 7, 30, 9, 20), "before 09:45"},
		{"after entry window", 98.5, 99.2, istAt(2026, 7, 30, 12, 0), "past 10:30"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			candles := withToday(base, c.open, c.current)
			res := PreOpenGapFade(gapFadeCtx(c.when, candles, map[string]models.Position{}))
			if len(res.Targets) != 0 {
				t.Errorf("expected no trade (%s), got %d targets", c.why, len(res.Targets))
			}
		})
	}
}

// TestPreOpenGapFadeAbstainsOnStaleBar: with only yesterday's bar stored, the
// "opening auction price" the strategy would read is yesterday's. It must
// wait for the collector rather than trade a day-old auction.
func TestPreOpenGapFadeAbstainsOnStaleBar(t *testing.T) {
	now := istAt(2026, 7, 30, 10, 0)
	stale := withToday(gapBase(200, 100, 0.15, now.AddDate(0, 0, -1)), 98.5, 99.2)

	res := PreOpenGapFade(gapFadeCtx(now, stale, map[string]models.Position{}))
	if len(res.Targets) != 0 {
		t.Errorf("expected abstention on a stale bar, got %d targets", len(res.Targets))
	}
}

func TestPreOpenGapFadeExits(t *testing.T) {
	now := istAt(2026, 7, 30, 11, 0)
	held := map[string]models.Position{"RELIANCE": {Symbol: "RELIANCE", Qty: 100, AvgCost: 99.0}}

	t.Run("gap filled", func(t *testing.T) {
		candles := withToday(gapBase(200, 100, 0.15, now), 98.5, 100.1)
		res := PreOpenGapFade(gapFadeCtx(now, candles, held))
		target, ok := findTarget(res.Targets, "RELIANCE")
		if !ok || target.TargetWeight != 0 || target.TriggeredRule != "preopen_gap_filled" {
			t.Errorf("expected a gap-filled exit, got %+v", res.Targets)
		}
	})

	t.Run("stop hit", func(t *testing.T) {
		// Opened at 98.5; the 1% stop sits at 97.515.
		candles := withToday(gapBase(200, 100, 0.15, now), 98.5, 97.0)
		res := PreOpenGapFade(gapFadeCtx(now, candles, held))
		target, ok := findTarget(res.Targets, "RELIANCE")
		if !ok || target.TargetWeight != 0 || target.TriggeredRule != "preopen_gap_stop" {
			t.Errorf("expected a stop exit, got %+v", res.Targets)
		}
	})

	t.Run("flattens before the close even on a stale bar", func(t *testing.T) {
		// 15:20 IST, past the 15:10 flatten. Bar is yesterday's -- the exit
		// must still fire, because carrying an intraday gap trade overnight
		// is a different trade than the user deployed.
		lateNow := istAt(2026, 7, 30, 15, 20)
		stale := withToday(gapBase(200, 100, 0.15, lateNow.AddDate(0, 0, -1)), 98.5, 99.2)
		res := PreOpenGapFade(gapFadeCtx(lateNow, stale, held))
		target, ok := findTarget(res.Targets, "RELIANCE")
		if !ok || target.TargetWeight != 0 || target.TriggeredRule != "preopen_gap_flatten" {
			t.Errorf("expected an end-of-day flatten, got %+v", res.Targets)
		}
	})
}

// -----------------------------------------------------------------------------
// Strategy 24 -- OvernightDrift
// -----------------------------------------------------------------------------

func driftCtx(now time.Time, candles []marketdata.Candle, positions map[string]models.Position) StrategyContext {
	exitable := map[string]bool{}
	for sym := range positions {
		exitable[sym] = true
	}
	return StrategyContext{
		Universe:         marketdata.NSESymbols,
		Candles:          map[string][]marketdata.Candle{marketdata.AssetDomesticEquity: candles},
		CurrentPositions: positions,
		Exitable:         exitable,
		Config:           StrategyConfig{},
		Capital:          200000,
		Now:              now,
	}
}

// risingSeries trends upward so the default 200-day trend filter passes.
func risingSeries(n int, start, perBarPct float64, lastDay time.Time) []marketdata.Candle {
	out := flatSeries(n, start, lastDay)
	price := start
	for i := range out {
		price *= 1 + perBarPct/100
		out[i].Open, out[i].High, out[i].Low, out[i].Close = price, price, price, price
	}
	return out
}

func TestOvernightDriftEntersIntoTheClose(t *testing.T) {
	now := istAt(2026, 7, 30, 15, 20) // inside the 15:10-15:30 entry window
	candles := risingSeries(250, 100, 0.05, now)

	res := OvernightDrift(driftCtx(now, candles, map[string]models.Position{}))
	target, ok := findTarget(res.Targets, marketdata.AssetDomesticEquity)
	if !ok || target.TargetWeight <= 0 || target.TriggeredRule != "overnight_drift_entry" {
		t.Fatalf("expected an entry into the close, got %+v", res.Targets)
	}
}

func TestOvernightDriftDoesNotEnterOutsideTheClosingWindow(t *testing.T) {
	for _, hhmm := range [][2]int{{9, 20}, {12, 0}, {15, 5}} {
		now := istAt(2026, 7, 30, hhmm[0], hhmm[1])
		candles := risingSeries(250, 100, 0.05, now)
		res := OvernightDrift(driftCtx(now, candles, map[string]models.Position{}))
		if len(res.Targets) != 0 {
			t.Errorf("at %02d:%02d expected no entry, got %d targets", hhmm[0], hhmm[1], len(res.Targets))
		}
	}
}

func TestOvernightDriftSkipsDowntrendWhenFiltered(t *testing.T) {
	now := istAt(2026, 7, 30, 15, 20)
	falling := risingSeries(250, 200, -0.05, now) // below its own 200-day average

	res := OvernightDrift(driftCtx(now, falling, map[string]models.Position{}))
	if len(res.Targets) != 0 {
		t.Errorf("expected no entry below the trend filter, got %d targets", len(res.Targets))
	}

	// ...and takes it when the filter is turned off, which is the strategy as
	// the source research measures it.
	ctx := driftCtx(now, falling, map[string]models.Position{})
	ctx.Config = StrategyConfig{"requireUptrend": false}
	if res := OvernightDrift(ctx); len(res.Targets) != 1 {
		t.Errorf("with requireUptrend=false expected an entry, got %d targets", len(res.Targets))
	}
}

func TestOvernightDriftHoldsThroughTheEntryWindowThenExitsNextMorning(t *testing.T) {
	held := map[string]models.Position{
		marketdata.AssetDomesticEquity: {Symbol: marketdata.AssetDomesticEquity, Qty: 50, AvgCost: 100},
	}

	// Still the same afternoon: keep holding, the gap hasn't happened yet.
	afternoon := istAt(2026, 7, 30, 15, 25)
	res := OvernightDrift(driftCtx(afternoon, risingSeries(250, 100, 0.05, afternoon), held))
	if len(res.Targets) != 0 {
		t.Errorf("expected to keep holding inside the entry window, got %d targets", len(res.Targets))
	}

	// Next morning: sell, which is the entire trade.
	morning := istAt(2026, 7, 31, 9, 25)
	res = OvernightDrift(driftCtx(morning, risingSeries(250, 100, 0.05, morning), held))
	target, ok := findTarget(res.Targets, marketdata.AssetDomesticEquity)
	if !ok || target.TargetWeight != 0 || target.TriggeredRule != "overnight_drift_exit" {
		t.Fatalf("expected a next-morning exit, got %+v", res.Targets)
	}
}

// TestOvernightDriftWaitsForTodaysBarBeforeExiting is the regression for the
// worst silent failure in this file. Fills book at the newest stored bar's
// close (engine.referencePrice). If the collector hasn't refreshed by the
// time the morning exit fires, selling would book at YESTERDAY's close --
// the same price the position was opened at -- reporting the overnight move
// as exactly zero P&L, with no error anywhere to show for it.
func TestOvernightDriftWaitsForTodaysBarBeforeExiting(t *testing.T) {
	morning := istAt(2026, 7, 31, 9, 18)
	held := map[string]models.Position{
		marketdata.AssetDomesticEquity: {Symbol: marketdata.AssetDomesticEquity, Qty: 50, AvgCost: 100},
	}
	stale := risingSeries(250, 100, 0.05, morning.AddDate(0, 0, -1))

	res := OvernightDrift(driftCtx(morning, stale, held))
	if len(res.Targets) != 0 {
		t.Fatalf("must not exit against a stale bar -- that books the gap as zero P&L; got %+v", res.Targets)
	}

	// Once the collector catches up, the exit fires.
	fresh := risingSeries(250, 100, 0.05, morning)
	res = OvernightDrift(driftCtx(morning, fresh, held))
	if len(res.Targets) != 1 {
		t.Errorf("expected the exit once today's bar is stored, got %d targets", len(res.Targets))
	}
}

// -----------------------------------------------------------------------------
// Strategy 25 -- GlobalCueGap
// -----------------------------------------------------------------------------

// usSession builds one completed US cash bar for the given IST/US date,
// stamped 13:30 UTC (19:00 IST) as Yahoo stamps ^GSPC.
func usSession(day time.Time, open, close float64) marketdata.Candle {
	ist := day.In(istZone)
	ts := time.Date(ist.Year(), ist.Month(), ist.Day(), 13, 30, 0, 0, time.UTC)
	return marketdata.Candle{Ts: ts.UnixMilli(), Open: open, High: maxFloat(open, close), Low: minFloat(open, close), Close: close}
}

func cueCtx(now time.Time, india []marketdata.Candle, ref []marketdata.Candle, positions map[string]models.Position) StrategyContext {
	exitable := map[string]bool{}
	for sym := range positions {
		exitable[sym] = true
	}
	return StrategyContext{
		Universe: marketdata.NSESymbols,
		Candles: map[string][]marketdata.Candle{
			marketdata.AssetDomesticEquity: india,
			marketdata.RefUSLargeCap:       ref,
		},
		CurrentPositions: positions,
		Exitable:         exitable,
		Config:           StrategyConfig{},
		Capital:          200000,
		Now:              now,
	}
}

func TestGlobalCueGapEntersOnUnderTransmission(t *testing.T) {
	now := istAt(2026, 7, 30, 9, 40) // inside the 09:25-10:15 entry window
	// US rose 2% overnight; India opened only +0.4% (20% transmission) and
	// trades at 100.6 against an implied 102.
	india := withToday(flatSeries(250, 100, now), 100.4, 100.6)
	ref := []marketdata.Candle{usSession(now.AddDate(0, 0, -1), 5000, 5100)}

	res := GlobalCueGap(cueCtx(now, india, ref, map[string]models.Position{}))
	target, ok := findTarget(res.Targets, marketdata.AssetDomesticEquity)
	if !ok || target.TargetWeight <= 0 || target.TriggeredRule != "global_cue_entry" {
		t.Fatalf("expected an under-transmission entry, got %+v", res.Targets)
	}
	if got := target.Features["cue_pct"]; got < 1.99 || got > 2.01 {
		t.Errorf("cue_pct = %v, want ~2.0 (open-to-close on the US session)", got)
	}
}

func TestGlobalCueGapRejectsBadSetups(t *testing.T) {
	now := istAt(2026, 7, 30, 9, 40)
	yesterday := now.AddDate(0, 0, -1)
	base := flatSeries(250, 100, now)

	cases := []struct {
		name                  string
		indiaOpen, indiaPrice float64
		refOpen, refClose     float64
		when                  time.Time
		why                   string
	}{
		{"cue too weak", 100.05, 100.1, 5000, 5010, now, "a 0.2% overnight move is below minCuePct"},
		{"cue negative", 99.5, 99.6, 5000, 4900, now, "long-only: a risk-off cue means stay out, not short"},
		{"already transmitted", 101.8, 101.9, 5000, 5100, now, "India opened +1.8% of a +2% cue -- nothing left"},
		{"India gapped down against a positive cue", 99.5, 99.7, 5000, 5100, now, "domestic news overrode the global one"},
		{"already past implied level", 100.4, 102.5, 5000, 5100, now, "price is already above the implied open"},
		{"outside entry window", 100.4, 100.6, 5000, 5100, istAt(2026, 7, 30, 11, 30), "past 10:15"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			india := withToday(base, c.indiaOpen, c.indiaPrice)
			ref := []marketdata.Candle{usSession(yesterday, c.refOpen, c.refClose)}
			res := GlobalCueGap(cueCtx(c.when, india, ref, map[string]models.Position{}))
			if len(res.Targets) != 0 {
				t.Errorf("expected no trade (%s), got %+v", c.why, res.Targets)
			}
		})
	}
}

// TestGlobalCueGapAbstainsWithoutReferenceData: a missing reference series
// must never read as "a quiet night". engine.buildUniverseCandles leaves the
// key out entirely rather than synthesizing one, so this is the shape the
// strategy actually sees when the US feed hasn't been collected.
func TestGlobalCueGapAbstainsWithoutReferenceData(t *testing.T) {
	now := istAt(2026, 7, 30, 9, 40)
	india := withToday(flatSeries(250, 100, now), 100.4, 100.6)

	ctx := cueCtx(now, india, nil, map[string]models.Position{})
	delete(ctx.Candles, marketdata.RefUSLargeCap)

	if res := GlobalCueGap(ctx); len(res.Targets) != 0 {
		t.Errorf("expected abstention with no reference series, got %+v", res.Targets)
	}
}

// TestGlobalCueGapFlattensWithoutReferenceData: an intraday strategy that can
// enter but not exit is worse than one that can do neither, so the end-of-day
// flatten must not depend on the US feed being available.
func TestGlobalCueGapFlattensWithoutReferenceData(t *testing.T) {
	now := istAt(2026, 7, 30, 15, 20) // past the 15:10 flatten
	held := map[string]models.Position{
		marketdata.AssetDomesticEquity: {Symbol: marketdata.AssetDomesticEquity, Qty: 50, AvgCost: 100},
	}
	ctx := cueCtx(now, withToday(flatSeries(250, 100, now), 100.4, 100.6), nil, held)
	delete(ctx.Candles, marketdata.RefUSLargeCap)

	res := GlobalCueGap(ctx)
	target, ok := findTarget(res.Targets, marketdata.AssetDomesticEquity)
	if !ok || target.TargetWeight != 0 || target.TriggeredRule != "global_cue_flatten" {
		t.Fatalf("expected an end-of-day flatten regardless of the reference feed, got %+v", res.Targets)
	}
}

func TestGlobalCueGapExitsAtImpliedLevel(t *testing.T) {
	now := istAt(2026, 7, 30, 12, 0)
	held := map[string]models.Position{
		marketdata.AssetDomesticEquity: {Symbol: marketdata.AssetDomesticEquity, Qty: 50, AvgCost: 100.6},
	}
	// Implied open on a +2% cue is 102; price has got there.
	india := withToday(flatSeries(250, 100, now), 100.4, 102.1)
	ref := []marketdata.Candle{usSession(now.AddDate(0, 0, -1), 5000, 5100)}

	res := GlobalCueGap(cueCtx(now, india, ref, held))
	target, ok := findTarget(res.Targets, marketdata.AssetDomesticEquity)
	if !ok || target.TargetWeight != 0 || target.TriggeredRule != "global_cue_target" {
		t.Fatalf("expected an exit at the implied level, got %+v", res.Targets)
	}
}

// TestGlobalCueGapIgnoresSameDayReferenceBar pins the alignment rule. If the
// reference series ever carried a bar dated today (a half-formed one, which
// is what would happen if this were swapped onto a 24-hour future), reading
// it would mean trading against a session that has not finished.
func TestGlobalCueGapIgnoresSameDayReferenceBar(t *testing.T) {
	now := istAt(2026, 7, 30, 9, 40)
	india := withToday(flatSeries(250, 100, now), 100.4, 100.6)
	ref := []marketdata.Candle{
		usSession(now.AddDate(0, 0, -1), 5000, 5000), // flat overnight -- no cue
		usSession(now, 5000, 5150),                   // today's, must be ignored
	}

	res := GlobalCueGap(cueCtx(now, india, ref, map[string]models.Position{}))
	if len(res.Targets) != 0 {
		t.Errorf("must not read a same-dated reference bar as the overnight cue, got %+v", res.Targets)
	}
}

// -----------------------------------------------------------------------------
// Reference series can never become an order
// -----------------------------------------------------------------------------

// TestReferenceSeriesNeverBecomesAnOrder covers the central guard in
// splitTargets. US index bars are collected as a rule INPUT; they are not
// instruments this platform can buy, and the enforcement lives in the engine
// rather than being trusted to each strategy.
func TestReferenceSeriesNeverBecomesAnOrder(t *testing.T) {
	positions := map[string]models.Position{
		marketdata.RefUSLargeCap: {Symbol: marketdata.RefUSLargeCap, Qty: 10, AvgCost: 5000},
	}
	targets := []TargetPosition{
		{Symbol: marketdata.RefUSLargeCap, TargetWeight: 1.0, TriggeredRule: "buggy_entry"},
		{Symbol: marketdata.RefUSLargeCap, TargetWeight: 0, TriggeredRule: "buggy_exit"},
		{Symbol: "RELIANCE", TargetWeight: 0.1, TriggeredRule: "legitimate_entry"},
	}

	exits, entries := splitTargets(targets, positions)
	for _, tgt := range append(append([]TargetPosition{}, exits...), entries...) {
		if marketdata.IsReferenceSeries(tgt.Symbol) {
			t.Errorf("%s is a signal-only series and must never reach the order path", tgt.Symbol)
		}
	}
	if len(entries) != 1 || entries[0].Symbol != "RELIANCE" {
		t.Errorf("the legitimate entry should survive; got %+v", entries)
	}
}
