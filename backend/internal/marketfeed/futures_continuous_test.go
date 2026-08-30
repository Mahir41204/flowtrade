package marketfeed

import (
	"math"
	"testing"
	"time"
)

func fday(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

// buildScenario returns 6 sessions: contract A (expiry Jan-30) trades d1..d4,
// contract B (expiry Feb-27) trades all 6. A is flat at 100; B carries a rising
// basis (102 -> 106) then continues 107, 108 after A expires.
func buildScenario() []ContinuousDay {
	expA := fday("2025-01-30")
	expB := fday("2025-02-27")
	mkA := func(d string, p float64) *FORow {
		return &FORow{Underlying: "TESTCO", Expiry: expA, TradeDate: fday(d), Open: p, High: p, Low: p, Close: p, Settle: p, Volume: 1000}
	}
	mkB := func(d string, p float64) *FORow {
		return &FORow{Underlying: "TESTCO", Expiry: expB, TradeDate: fday(d), Open: p, High: p, Low: p, Close: p, Settle: p, Volume: 900}
	}
	return []ContinuousDay{
		{Date: fday("2025-01-27"), Front: mkA("2025-01-27", 100), Next: mkB("2025-01-27", 102)},
		{Date: fday("2025-01-28"), Front: mkA("2025-01-28", 100), Next: mkB("2025-01-28", 103)},
		{Date: fday("2025-01-29"), Front: mkA("2025-01-29", 100), Next: mkB("2025-01-29", 104)},
		{Date: fday("2025-01-30"), Front: mkA("2025-01-30", 100), Next: mkB("2025-01-30", 106)},
		{Date: fday("2025-01-31"), Front: mkB("2025-01-31", 107), Next: nil},
		{Date: fday("2025-02-03"), Front: mkB("2025-02-03", 108), Next: nil},
	}
}

func TestBuildContinuousNewestSegmentUnadjusted(t *testing.T) {
	out := BuildContinuous(buildScenario(), RollRule{OffsetDays: 0})
	if len(out) != 6 {
		t.Fatalf("got %d candles, want 6", len(out))
	}
	// Last two bars come from contract B directly, factor 1.0.
	if math.Abs(out[5].Close-108) > 1e-9 || math.Abs(out[4].Close-107) > 1e-9 {
		t.Errorf("newest segment adjusted: got [%v %v], want [107 108]", out[4].Close, out[5].Close)
	}
}

func TestBuildContinuousRatioBackAdjust(t *testing.T) {
	out := BuildContinuous(buildScenario(), RollRule{OffsetDays: 0})
	// Roll on the last A session (d4): factor = B(106)/A(100) = 1.06.
	// So d1..d4 (raw A=100) become 106.
	for i := 0; i < 4; i++ {
		if math.Abs(out[i].Close-106) > 1e-9 {
			t.Errorf("bar %d Close = %v, want 106 (100 * 1.06)", i, out[i].Close)
		}
	}
	for _, c := range out {
		if c.Close <= 0 || c.Open <= 0 || c.High <= 0 || c.Low <= 0 {
			t.Errorf("non-positive price after back-adjust: %+v", c)
		}
	}
}

func TestBuildContinuousPreservesSegmentReturns(t *testing.T) {
	// Give the older contract real returns so the check has teeth.
	days := buildScenario()
	prices := []float64{100, 101, 102, 103}
	for i := 0; i < 4; i++ {
		days[i].Front.Open, days[i].Front.High, days[i].Front.Low, days[i].Front.Close, days[i].Front.Settle =
			prices[i], prices[i], prices[i], prices[i], prices[i]
	}
	out := BuildContinuous(days, RollRule{OffsetDays: 0})
	// Raw A returns: 100->101->102->103. Adjusted must show the same ratios.
	for i := 1; i < 4; i++ {
		rawRet := prices[i]/prices[i-1] - 1
		adjRet := out[i].Close/out[i-1].Close - 1
		if math.Abs(rawRet-adjRet) > 1e-9 {
			t.Errorf("segment return at bar %d: raw %.6f vs adjusted %.6f", i, rawRet, adjRet)
		}
	}
}

func TestBuildContinuousRollOffsetShiftsRollSession(t *testing.T) {
	off0 := BuildContinuous(buildScenario(), RollRule{OffsetDays: 0})
	off1 := BuildContinuous(buildScenario(), RollRule{OffsetDays: 1})

	// OffsetDays:0 -> roll on d4, factor from B(d4)/A(d4)=1.06 -> bar0 = 106.
	// OffsetDays:1 -> d4 sourced from B, roll on d3, factor B(d3)/A(d3)=1.04 -> bar0 = 104.
	if math.Abs(off0[0].Close-106) > 1e-9 {
		t.Errorf("offset 0 bar0 = %v, want 106", off0[0].Close)
	}
	if math.Abs(off1[0].Close-104) > 1e-9 {
		t.Errorf("offset 1 bar0 = %v, want 104", off1[0].Close)
	}
	// And bar3 (d4) differs: 106 (adjusted A) vs 106 (raw B) -- same number here
	// by construction, but bar2 (d3) differs: 106 vs 104.
	if math.Abs(off0[2].Close-off1[2].Close) < 1e-9 {
		t.Errorf("expected offset to change bar2: off0=%v off1=%v", off0[2].Close, off1[2].Close)
	}
}

func TestNearAndNextMonthSelection(t *testing.T) {
	date := fday("2025-01-15")
	rows := []FORow{
		{Underlying: "AAA", Expiry: fday("2025-01-30")},
		{Underlying: "AAA", Expiry: fday("2025-02-27")},
		{Underlying: "AAA", Expiry: fday("2025-03-27")},
		{Underlying: "AAA", Expiry: fday("2024-12-26")}, // already expired -- must be ignored
		{Underlying: "BBB", Expiry: fday("2025-02-27")},
	}
	near := nearMonthByUnderlying(rows, date)
	if !near["AAA"].Expiry.Equal(fday("2025-01-30")) {
		t.Errorf("near AAA = %v, want 2025-01-30", near["AAA"].Expiry)
	}
	next := nextMonthByUnderlying(rows, date)
	if !next["AAA"].Expiry.Equal(fday("2025-02-27")) {
		t.Errorf("next AAA = %v, want 2025-02-27", next["AAA"].Expiry)
	}
	if _, ok := next["BBB"]; ok {
		t.Errorf("BBB has only one contract -- should have no next month")
	}
}
