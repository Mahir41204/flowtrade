package engine

import (
	"flowtrade/internal/marketdata"
	"testing"
	"time"
)

func dailyCandle(dateISO string, close float64) marketdata.Candle {
	t, err := time.Parse("2006-01-02", dateISO)
	if err != nil {
		panic(err)
	}
	return marketdata.Candle{Ts: t.UnixMilli(), Open: close, High: close, Low: close, Close: close, Volume: 100}
}

func TestValidateTimeframeAcceptsEmptyAndKnownValues(t *testing.T) {
	for _, tf := range []string{"", "1day", "1week", "1month", "3month", "6month", "1year"} {
		if err := ValidateTimeframe(tf, 0); err != nil {
			t.Errorf("ValidateTimeframe(%q, 0) = %v, want nil", tf, err)
		}
	}
}

func TestValidateTimeframeRejectsUnknownValue(t *testing.T) {
	if err := ValidateTimeframe("15min", 0); err == nil {
		t.Error("ValidateTimeframe(\"15min\", 0) = nil, want an error -- not a supported timeframe")
	}
}

func TestValidateTimeframeCustomRequiresDaysInRange(t *testing.T) {
	if err := ValidateTimeframe("custom", 0); err == nil {
		t.Error("ValidateTimeframe(\"custom\", 0) = nil, want an error -- 0 days is out of range")
	}
	if err := ValidateTimeframe("custom", 200); err == nil {
		t.Error("ValidateTimeframe(\"custom\", 200) = nil, want an error -- above the 90-day ceiling")
	}
	if err := ValidateTimeframe("custom", 10); err != nil {
		t.Errorf("ValidateTimeframe(\"custom\", 10) = %v, want nil", err)
	}
}

func TestResampleForTimeframeIsIdentityForDaily(t *testing.T) {
	daily := map[string][]marketdata.Candle{
		"A": {dailyCandle("2026-01-01", 100), dailyCandle("2026-01-02", 101)},
	}
	for _, tf := range []string{"", "1day"} {
		got := ResampleForTimeframe(daily, tf, 0)
		if len(got["A"]) != 2 {
			t.Errorf("ResampleForTimeframe(daily, %q, 0) returned %d bars for A, want 2 (unchanged)", tf, len(got["A"]))
		}
	}
}

func TestResampleForTimeframeWeeklyMergesSameISOWeek(t *testing.T) {
	// 2026-01-05 (Mon) through 2026-01-09 (Fri) are the same ISO week;
	// 2026-01-12 (Mon) starts the next one.
	daily := map[string][]marketdata.Candle{
		"A": {
			dailyCandle("2026-01-05", 100),
			dailyCandle("2026-01-06", 102),
			dailyCandle("2026-01-07", 98),
			dailyCandle("2026-01-08", 105),
			dailyCandle("2026-01-09", 103),
			dailyCandle("2026-01-12", 110),
		},
	}
	got := ResampleForTimeframe(daily, "1week", 0)
	weekly := got["A"]
	if len(weekly) != 2 {
		t.Fatalf("weekly bars = %d, want 2 (one for each ISO week)", len(weekly))
	}
	if weekly[0].Open != 100 {
		t.Errorf("first week Open = %v, want 100 (Monday's open)", weekly[0].Open)
	}
	if weekly[0].Close != 103 {
		t.Errorf("first week Close = %v, want 103 (Friday's close)", weekly[0].Close)
	}
	if weekly[0].High != 105 {
		t.Errorf("first week High = %v, want 105 (the week's actual high)", weekly[0].High)
	}
	if weekly[0].Low != 98 {
		t.Errorf("first week Low = %v, want 98 (the week's actual low)", weekly[0].Low)
	}
	if weekly[1].Close != 110 {
		t.Errorf("second week Close = %v, want 110 (the lone Monday bar)", weekly[1].Close)
	}
}

func TestBucketByCountGroupsFixedNumberOfBars(t *testing.T) {
	candles := []marketdata.Candle{
		dailyCandle("2026-01-01", 10), dailyCandle("2026-01-02", 11), dailyCandle("2026-01-03", 12),
		dailyCandle("2026-01-04", 13), dailyCandle("2026-01-05", 14),
	}
	out := bucketByCount(candles, 2)
	if len(out) != 3 {
		t.Fatalf("bucketByCount(5 bars, n=2) returned %d buckets, want 3 (2+2+1, partial trailing bucket kept)", len(out))
	}
	if out[0].Open != 10 || out[0].Close != 11 {
		t.Errorf("first bucket open/close = %v/%v, want 10/11", out[0].Open, out[0].Close)
	}
	if out[2].Open != 14 || out[2].Close != 14 {
		t.Errorf("trailing partial bucket open/close = %v/%v, want 14/14 (single bar)", out[2].Open, out[2].Close)
	}
}

func TestResampleForTimeframeCustomUsesCustomTimeframeDays(t *testing.T) {
	daily := map[string][]marketdata.Candle{
		"A": {
			dailyCandle("2026-01-01", 10), dailyCandle("2026-01-02", 11), dailyCandle("2026-01-03", 12),
		},
	}
	got := ResampleForTimeframe(daily, "custom", 3)
	if len(got["A"]) != 1 {
		t.Fatalf("custom 3-day bucket over 3 bars = %d buckets, want 1", len(got["A"]))
	}
	if got["A"][0].Close != 12 {
		t.Errorf("bucket Close = %v, want 12 (the last bar's close)", got["A"][0].Close)
	}
}
