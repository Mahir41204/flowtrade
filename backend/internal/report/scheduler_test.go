package report

import (
	"testing"
	"time"
)

// istTime builds a time.Time directly in IST -- every due* function
// compares dates in IST, so tests need to construct inputs the same way
// rather than relying on the host machine's local timezone.
func istTime(y int, m time.Month, d, h, minute int) time.Time {
	return time.Date(y, m, d, h, minute, 0, 0, ist)
}

// Test dates below are verified against internal/risk/holidays.go's real
// 2026/2027 NSE calendar, not assumed -- see each test's own comment for
// which weekday/holiday fact it depends on.

func TestDueDaily(t *testing.T) {
	tradingDayAfterClose := istTime(2026, 7, 27, 16, 0) // a Monday, no 2026 holiday
	if !dueDaily(nil, tradingDayAfterClose) {
		t.Error("dueDaily() with no prior report should be due after 15:40 on a trading day")
	}

	beforeTarget := istTime(2026, 7, 27, 15, 0)
	if dueDaily(nil, beforeTarget) {
		t.Error("dueDaily() must not fire before 15:40 IST")
	}

	sameDayEarlier := istTime(2026, 7, 27, 15, 40)
	if dueDaily(&sameDayEarlier, tradingDayAfterClose) {
		t.Error("dueDaily() should not fire twice on the same IST day")
	}

	yesterday := istTime(2026, 7, 26, 23, 0)
	if !dueDaily(&yesterday, tradingDayAfterClose) {
		t.Error("dueDaily() should fire once the IST day has rolled over")
	}

	saturday := istTime(2026, 8, 1, 16, 0)
	if dueDaily(nil, saturday) {
		t.Error("dueDaily() must not fire on a non-trading day (weekend)")
	}
}

func TestDueWeekly(t *testing.T) {
	monday := istTime(2026, 7, 27, 16, 0)
	if dueWeekly(nil, monday) {
		t.Error("dueWeekly() must not fire on a non-Friday")
	}

	fridayBeforeTarget := istTime(2026, 7, 31, 15, 0)
	if dueWeekly(nil, fridayBeforeTarget) {
		t.Error("dueWeekly() must not fire before 15:50 IST even on a Friday")
	}

	friday := istTime(2026, 7, 31, 16, 0) // confirmed Friday, no late-July holiday
	if !dueWeekly(nil, friday) {
		t.Error("dueWeekly() with no prior report should fire on Friday after 15:50")
	}
	sameFridayEarlier := istTime(2026, 7, 31, 15, 50)
	if dueWeekly(&sameFridayEarlier, friday) {
		t.Error("dueWeekly() should not fire twice in the same ISO week")
	}

	nextFriday := istTime(2026, 8, 7, 16, 0) // confirmed Friday
	if !dueWeekly(&friday, nextFriday) {
		t.Error("dueWeekly() should fire again on the next ISO week's Friday")
	}
}

func TestDueMonthly(t *testing.T) {
	mid := istTime(2026, 7, 15, 16, 0)
	if dueMonthly(nil, mid) {
		t.Error("dueMonthly() must not fire mid-month")
	}

	// October 2026: the 31st is a Saturday (confirmed), so the 30th
	// (Friday) is the real last trading day, not the calendar's literal
	// last date.
	lastTradingDay := istTime(2026, 10, 30, 16, 0)
	if !dueMonthly(nil, lastTradingDay) {
		t.Error("dueMonthly() should fire on the month's last TRADING day, even when that isn't the last calendar date")
	}
	beforeTarget := istTime(2026, 10, 30, 15, 0)
	if dueMonthly(nil, beforeTarget) {
		t.Error("dueMonthly() must not fire before 15:50 IST")
	}
	calendarLastDate := istTime(2026, 10, 31, 16, 0) // a Saturday -- not a trading day at all
	if dueMonthly(nil, calendarLastDate) {
		t.Error("dueMonthly() must not fire on a non-trading day, even if it's the literal last calendar date")
	}
	secondToLastTradingDay := istTime(2026, 10, 29, 16, 0) // Thursday -- a trading day, but not the LAST one
	if dueMonthly(nil, secondToLastTradingDay) {
		t.Error("dueMonthly() must not fire on a trading day that isn't the month's last one")
	}

	sameDayEarlier := istTime(2026, 10, 30, 15, 50)
	if dueMonthly(&sameDayEarlier, lastTradingDay) {
		t.Error("dueMonthly() should not fire twice on the same last trading day")
	}

	// A year rollover must still compare correctly -- December 2026's last
	// trading day (31st, Thursday) and January 2027's (29th, Friday, since
	// the 30th/31st fall on a weekend) are a real month apart despite the
	// year ticking.
	decLastTradingDay := istTime(2026, 12, 31, 16, 0)
	janLastTradingDay := istTime(2027, 1, 29, 16, 0)
	if !dueMonthly(&decLastTradingDay, janLastTradingDay) {
		t.Error("dueMonthly() should fire across a year boundary")
	}
}

func TestIsLastTradingDayOfMonth(t *testing.T) {
	if !isLastTradingDayOfMonth(istTime(2026, 10, 30, 12, 0)) {
		t.Error("Oct 30, 2026 (Friday) should be the last trading day -- the 31st is a Saturday")
	}
	if isLastTradingDayOfMonth(istTime(2026, 10, 29, 12, 0)) {
		t.Error("Oct 29, 2026 (Thursday) is a trading day but not the last one that month")
	}
	if !isLastTradingDayOfMonth(istTime(2026, 7, 31, 12, 0)) {
		t.Error("Jul 31, 2026 (Friday) is both the literal last calendar date and the last trading day")
	}
}

func TestPeriodStart(t *testing.T) {
	now := istTime(2026, 7, 27, 10, 0)

	got := periodStart(nil, now, 24*time.Hour)
	want := now.Add(-24 * time.Hour)
	if !got.Equal(want) {
		t.Errorf("periodStart() with no prior = %v, want %v", got, want)
	}

	last := istTime(2026, 7, 20, 10, 0)
	got = periodStart(&last, now, 24*time.Hour)
	if !got.Equal(last) {
		t.Errorf("periodStart() with a prior report should return it unchanged, got %v want %v", got, last)
	}
}
