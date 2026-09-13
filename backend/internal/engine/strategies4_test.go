package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// trendThenPullbackCloses builds a close-price series that first rises
// steadily for upDays (building separation between the 8/34/50-day SMAs
// into a clear bullish stack), then declines steadily for downDays --
// exactly the "bullish stack, shallow pullback" shape MAStackDirectEntry's
// in_band/shallow_dip entry rules are meant to catch.
func trendThenPullbackCloses(upDays int, upPct float64, downDays int, downPct float64) []float64 {
	closes := make([]float64, 0, upDays+downDays)
	price := 100.0
	for i := 0; i < upDays; i++ {
		price *= 1 + upPct/100
		closes = append(closes, price)
	}
	for i := 0; i < downDays; i++ {
		price *= 1 - downPct/100
		closes = append(closes, price)
	}
	return closes
}

func closesToCandles(closes []float64) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, len(closes))
	ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, c := range closes {
		out = append(out, marketdata.Candle{
			Ts:   ts.AddDate(0, 0, i).UnixMilli(),
			Open: c, High: c, Low: c, Close: c, Volume: 1000,
		})
	}
	return out
}

// TestDirectEntrySkipsSymbolAlreadyAtExitTrigger is the regression for the
// live "buys and sells immediately" report (2026-09-01): a pullback shallow
// enough to still be in_band against the 8/34/50 stack can already be below
// the trailing 20-candle average that rule (2) exits on, since nothing tied
// the entry bands to that average. Before the fix in MAStackDirectEntry this
// produced an entry that the very next evaluation (15-minute pacing floor,
// which never delays an exit) immediately closed again.
func TestDirectEntrySkipsSymbolAlreadyAtExitTrigger(t *testing.T) {
	// 60 days up at 0.5%/day builds a well-separated bullish stack, then 6
	// days down at 1.5%/day pulls price into the [slow,fast] band while the
	// 20-day trailing average (still dominated by the near-peak closes) sits
	// above today's price.
	closes := trendThenPullbackCloses(60, 0.5, 6, 1.5)
	price := closes[len(closes)-1]
	fast := marketdata.SMA(closes, 8)
	mid := marketdata.SMA(closes, 34)
	slow := marketdata.SMA(closes, 50)
	exitAvg := marketdata.SMA(closes, 20)

	// Sanity-check the fixture actually reproduces the bug's precondition
	// before asserting on the strategy's behavior -- if any of these drift,
	// the test below would pass for the wrong reason.
	if !(fast > mid && mid > slow) {
		t.Fatalf("fixture is not a bullish stack: fast=%.2f mid=%.2f slow=%.2f", fast, mid, slow)
	}
	if !(price >= slow && price <= fast) {
		t.Fatalf("fixture price %.2f is not in the [slow,fast]=[%.2f,%.2f] band", price, slow, fast)
	}
	if !(price < exitAvg) {
		t.Fatalf("fixture price %.2f is not below the 20-day exit average %.2f -- doesn't reproduce the bug", price, exitAvg)
	}

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": closesToCandles(closes)},
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := MAStackDirectEntry(ctx)
	for _, tgt := range result.Targets {
		if tgt.TargetWeight > 0 {
			t.Fatalf("expected no entry for a symbol already below its own exit average, got target %+v", tgt)
		}
	}
}

// TestDirectEntryStillEntersWithinBandAboveExitAverage confirms the fix
// above doesn't overcorrect: a bullish-stack pullback that BOUNCES back into
// the band from below, ending above the trailing 20-day average, should
// still enter -- same as before the fix. (A pullback that lands in_band by
// declining monotonically tends to drag the fast (8-day) average below the
// mid (34-day) one before it clears the 20-day average, breaking the
// bullish-stack precondition itself -- a real bounce, not a straight
// decline, is what actually isolates this case.)
func TestDirectEntryStillEntersWithinBandAboveExitAverage(t *testing.T) {
	closes := trendThenPullbackCloses(60, 0.5, 6, 1.5)
	bounce := closes[len(closes)-1]
	for i := 0; i < 4; i++ {
		bounce *= 1.02
		closes = append(closes, bounce)
	}
	// Hold flat for several days after the climb: a still-rising last close
	// would always sit above the average of itself and the (lower) days
	// before it, making price<=fast impossible to isolate from price>=
	// exitAvg at the same time. Flattening at the recent high lets the fast
	// (8-day) average fully roll the low trough days out of its window and
	// catch up to price, while the slower 20-day average is still catching
	// up from below.
	for i := 0; i < 7; i++ {
		closes = append(closes, bounce)
	}
	price := closes[len(closes)-1]
	fast := marketdata.SMA(closes, 8)
	mid := marketdata.SMA(closes, 34)
	slow := marketdata.SMA(closes, 50)
	exitAvg := marketdata.SMA(closes, 20)

	if !(fast > mid && mid > slow) {
		t.Fatalf("fixture is not a bullish stack: fast=%.2f mid=%.2f slow=%.2f", fast, mid, slow)
	}
	if !(price >= slow && price <= fast) {
		t.Fatalf("fixture price %.2f is not in the [slow,fast]=[%.2f,%.2f] band", price, slow, fast)
	}
	if !(price >= exitAvg) {
		t.Fatalf("fixture price %.2f is below the 20-day exit average %.2f -- doesn't isolate the in_band case", price, exitAvg)
	}

	ctx := StrategyContext{
		Universe:         []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:          map[string][]marketdata.Candle{"TESTCO": closesToCandles(closes)},
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := MAStackDirectEntry(ctx)
	found := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an in_band entry above the exit average to still fire, got targets %+v", result.Targets)
	}
}

// TestDirectEntryExitsHeldPositionBelowTrailingAverage confirms the exit
// path itself (rule 2) is untouched by the entry-side fix: a position
// legitimately opened earlier still exits once price genuinely falls below
// the trailing 20-day average.
func TestDirectEntryExitsHeldPositionBelowTrailingAverage(t *testing.T) {
	closes := trendThenPullbackCloses(60, 0.5, 6, 1.5)

	ctx := StrategyContext{
		Universe: []marketdata.Symbol{{Ticker: "TESTCO"}},
		Candles:  map[string][]marketdata.Candle{"TESTCO": closesToCandles(closes)},
		CurrentPositions: map[string]models.Position{
			"TESTCO": {Symbol: "TESTCO", Qty: 10, AvgCost: closes[len(closes)-10]},
		},
		Exitable: map[string]bool{"TESTCO": true},
		Config:   StrategyConfig{},
		Capital:  100000,
		Now:      time.Now(),
	}

	result := MAStackDirectEntry(ctx)
	exited := false
	for _, tgt := range result.Targets {
		if tgt.Symbol == "TESTCO" && tgt.TargetWeight == 0 {
			exited = true
		}
	}
	if !exited {
		t.Fatalf("expected a held position below its trailing average to exit, got targets %+v", result.Targets)
	}
}

// TestDirectTrendExitSignalRequiresBufferBelowAverage locks in the
// 2026-09-12 whipsaw fix: a close merely UNDER the trailing average must not
// exit -- it needs to be exitBufferPct or more below it. Validated against
// real NSE history (RunVariants, full period + both halves independently)
// before landing here; see directTrendExitSignal's own doc comment for the
// numbers. fast/mid are passed in already satisfying fast>mid, so only the
// average-lookback leg (not the fast-below-mid leg) is under test.
func TestDirectTrendExitSignalRequiresBufferBelowAverage(t *testing.T) {
	const exitBufferPct = 2.0
	base := make([]float64, 19)
	for i := range base {
		base[i] = 100.0
	}

	closesFor := func(todayClose float64) []float64 {
		return append(append([]float64{}, base...), todayClose)
	}

	// A shallow dip: comfortably under the average, but by less than the
	// buffer -- must NOT exit. The old (unbuffered) rule would have exited
	// on this alone, which is exactly the live whipsaw pattern this fixes.
	shallow := closesFor(99.5)
	shallowAvg := marketdata.SMA(shallow, 20)
	shallowPctBelow := (shallowAvg - shallow[len(shallow)-1]) / shallowAvg * 100
	if shallowPctBelow <= 0 || shallowPctBelow >= exitBufferPct {
		t.Fatalf("fixture doesn't isolate the shallow-dip case: %.3f%% below average (want strictly between 0%% and %.1f%%)", shallowPctBelow, exitBufferPct)
	}
	if exit, _, rule := directTrendExitSignal(shallow, 110, 100, 8, 34, 20, exitBufferPct); exit {
		t.Fatalf("expected no exit for a %.2f%% dip (under the %.1f%% buffer), got exit via rule %q", shallowPctBelow, exitBufferPct, rule)
	}

	// A real breakdown: clearly past the buffer -- must exit.
	deep := closesFor(96.0)
	deepAvg := marketdata.SMA(deep, 20)
	deepPctBelow := (deepAvg - deep[len(deep)-1]) / deepAvg * 100
	if deepPctBelow <= exitBufferPct {
		t.Fatalf("fixture doesn't isolate the real-breakdown case: %.3f%% below average (want > %.1f%%)", deepPctBelow, exitBufferPct)
	}
	if exit, _, rule := directTrendExitSignal(deep, 110, 100, 8, 34, 20, exitBufferPct); !exit || rule != "avg_lookback_exit" {
		t.Fatalf("expected avg_lookback_exit for a %.2f%% breakdown (past the %.1f%% buffer), got exit=%v rule=%q", deepPctBelow, exitBufferPct, exit, rule)
	}
}
