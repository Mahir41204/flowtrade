package risk

import (
	"testing"
	"time"
)

// IsMarketHoliday was `return false` unconditionally, so on every NSE holiday
// the market gate opened and strategies traded against the previous session's
// stale close.
func TestIsMarketHolidayRecognisesPublishedHolidays(t *testing.T) {
	// 26 January 2026 is a Monday and Republic Day -- a weekday closure, so
	// the weekend check can't be what catches it.
	republicDay := time.Date(2026, 1, 26, 11, 0, 0, 0, ist)
	if !IsMarketHoliday(republicDay) {
		t.Error("26 Jan 2026 (Republic Day) should be a trading holiday")
	}
	if name := HolidayName(republicDay); name != "Republic Day" {
		t.Errorf("HolidayName = %q, want %q", name, "Republic Day")
	}

	if open, reason := IsMarketOpen(republicDay); open {
		t.Error("the market must be closed on a trading holiday")
	} else if reason == "" {
		t.Error("a closed market must always give a reason")
	}
}

func TestIsMarketHolidayIgnoresOrdinaryTradingDays(t *testing.T) {
	// 27 January 2026, a Tuesday, is an ordinary session.
	ordinary := time.Date(2026, 1, 27, 11, 0, 0, 0, ist)
	if IsMarketHoliday(ordinary) {
		t.Error("27 Jan 2026 is an ordinary trading day")
	}
	if open, reason := IsMarketOpen(ordinary); !open {
		t.Errorf("the market should be open at 11:00 IST on an ordinary Tuesday, got %q", reason)
	}
}

// The holiday list is maintained by hand and will eventually lapse. An
// unknown year must not silently halt all trading.
func TestUnknownYearDoesNotBlockTrading(t *testing.T) {
	far := time.Date(2099, 3, 10, 11, 0, 0, 0, ist) // a Tuesday
	if IsMarketHoliday(far) {
		t.Error("a year with no calendar data must not be treated as a holiday")
	}
}

func TestHolidayCalendarCoverageIsMaintained(t *testing.T) {
	latest := HolidayCalendarCoverage()
	if latest < time.Now().Year() {
		t.Errorf("the NSE holiday calendar only covers through %d, which is already in the past -- "+
			"add the current year's published list to holidays.go", latest)
	}
}

// A year having ANY entry isn't the same as it being COMPLETE --
// HolidayCalendarCoverage alone can't tell a fully-published year apart from
// one that only got a handful of holidays typed in before the rest of NSE's
// list was available. This is the same signal cmd/api's startup warning
// checks; asserted here directly so a thin CURRENT/PAST year fails the test
// suite too, not just a silent log line nobody happens to be watching.
func TestNoThinYearsUpToNow(t *testing.T) {
	if thin := ThinYears(time.Now().Year()); len(thin) > 0 {
		t.Errorf("holidays.go has a suspiciously thin year on file (fewer than %d entries): %v -- "+
			"verify it against NSE's published list and fill in what's missing", minHolidaysPerYear, thin)
	}
}

// Session boundaries are IST, and IST has no DST, so these are exact.
func TestMarketSessionBoundaries(t *testing.T) {
	day := func(h, m int) time.Time {
		return time.Date(2026, 1, 27, h, m, 0, 0, ist)
	}
	if open, _ := IsMarketOpen(day(9, 14)); open {
		t.Error("09:14 IST is before the open")
	}
	if open, _ := IsMarketOpen(day(9, 15)); !open {
		t.Error("09:15 IST is the open")
	}
	if open, _ := IsMarketOpen(day(15, 30)); !open {
		t.Error("15:30 IST is within the session (close moved to 15:35 on 2026-08-03)")
	}
	if open, _ := IsMarketOpen(day(15, 35)); !open {
		t.Error("15:35 IST is the close and still counts as open")
	}
	if open, _ := IsMarketOpen(day(15, 36)); open {
		t.Error("15:36 IST is after the close")
	}
	// Saturday.
	if open, _ := IsMarketOpen(time.Date(2026, 1, 31, 11, 0, 0, 0, ist)); open {
		t.Error("the market is closed at weekends")
	}
}
