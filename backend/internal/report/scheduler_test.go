package report

import (
	"testing"
	"time"
)

// istTime builds a time.Time directly in IST -- every due* function
// compares dates in IST, so tests need to construct inputs the same way
// rather than relying on the host machine's local timezone.
func istTime(y int, m time.Month, d, h int) time.Time {
	return time.Date(y, m, d, h, 0, 0, 0, ist)
}

func TestDueDaily(t *testing.T) {
	now := istTime(2026, 7, 27, 10) // a Monday

	if !dueDaily(nil, now) {
		t.Error("dueDaily() with no prior report should be due")
	}
	sameDayEarlier := istTime(2026, 7, 27, 1)
	if dueDaily(&sameDayEarlier, now) {
		t.Error("dueDaily() should not fire twice on the same IST day")
	}
	yesterday := istTime(2026, 7, 26, 23)
	if !dueDaily(&yesterday, now) {
		t.Error("dueDaily() should fire once the IST day has rolled over")
	}
}

func TestDueWeekly(t *testing.T) {
	monday := istTime(2026, 7, 27, 10)
	if dueWeekly(nil, monday) {
		t.Error("dueWeekly() must not fire on a non-Sunday")
	}

	sunday := istTime(2026, 8, 2, 10) // the following Sunday
	if !dueWeekly(nil, sunday) {
		t.Error("dueWeekly() with no prior report should fire on Sunday")
	}
	sameSundayEarlier := istTime(2026, 8, 2, 1)
	if dueWeekly(&sameSundayEarlier, sunday) {
		t.Error("dueWeekly() should not fire twice in the same ISO week")
	}
	priorSunday := istTime(2026, 7, 26, 10)
	if !dueWeekly(&priorSunday, sunday) {
		t.Error("dueWeekly() should fire again on the next ISO week's Sunday")
	}
}

func TestDueMonthly(t *testing.T) {
	mid := istTime(2026, 7, 15, 10)
	if dueMonthly(nil, mid) {
		t.Error("dueMonthly() must not fire mid-month")
	}

	firstOfMonth := istTime(2026, 8, 1, 10)
	if !dueMonthly(nil, firstOfMonth) {
		t.Error("dueMonthly() with no prior report should fire on the 1st")
	}
	sameDayEarlier := istTime(2026, 8, 1, 1)
	if dueMonthly(&sameDayEarlier, firstOfMonth) {
		t.Error("dueMonthly() should not fire twice on the same 1st")
	}
	priorMonth := istTime(2026, 7, 1, 10)
	if !dueMonthly(&priorMonth, firstOfMonth) {
		t.Error("dueMonthly() should fire again on the next month's 1st")
	}

	// A year rollover must still compare correctly -- December's "1st" and
	// next January's "1st" are a real month apart despite the year ticking.
	decFirst := istTime(2026, 12, 1, 10)
	janFirst := istTime(2027, 1, 1, 10)
	if !dueMonthly(&decFirst, janFirst) {
		t.Error("dueMonthly() should fire across a year boundary")
	}
}

func TestPeriodStart(t *testing.T) {
	now := istTime(2026, 7, 27, 10)

	got := periodStart(nil, now, 24*time.Hour)
	want := now.Add(-24 * time.Hour)
	if !got.Equal(want) {
		t.Errorf("periodStart() with no prior = %v, want %v", got, want)
	}

	last := istTime(2026, 7, 20, 10)
	got = periodStart(&last, now, 24*time.Hour)
	if !got.Equal(last) {
		t.Errorf("periodStart() with a prior report should return it unchanged, got %v want %v", got, last)
	}
}
