package backtest

import "testing"

// TestPeriodsPerYearMatchesCalendarReality is the regression test for the
// bug this file's own addition fixes: Sharpe's annualization used to be a
// hardcoded 252 (the daily trading-day count) regardless of what bar size
// was actually being replayed. Get this wrong and a weekly-timeframe
// backtest's Sharpe comes out roughly sqrt(252/52) ≈ 2.2x inflated -- wrong
// in a specific, misleading direction, not just imprecise.
func TestPeriodsPerYearMatchesCalendarReality(t *testing.T) {
	cases := map[string]float64{
		"":       tradingDaysPerYear, // unset -- every pre-existing caller, must stay exactly 252
		"1day":   tradingDaysPerYear,
		"1week":  365.25 / 7,
		"1month": 12,
		"3month": 4,
		"6month": 2,
		"1year":  1,
		"custom": tradingDaysPerYear, // variable bar length -- 252 is the sane fallback, not a guess
	}
	for timeframe, want := range cases {
		if got := periodsPerYear(timeframe); !almostEqual(got, want) {
			t.Errorf("periodsPerYear(%q) = %v, want %v", timeframe, got, want)
		}
	}
}

func TestBarWordMatchesTimeframe(t *testing.T) {
	cases := map[string]string{
		"":       "trading day",
		"1day":   "trading day",
		"1week":  "week",
		"1month": "month",
		"3month": "quarter",
		"6month": "half-year",
		"1year":  "year",
		"custom": "custom-bucket",
	}
	for timeframe, want := range cases {
		if got := barWord(timeframe); got != want {
			t.Errorf("barWord(%q) = %q, want %q", timeframe, got, want)
		}
	}
}
