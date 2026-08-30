package engine

import (
	"testing"
	"time"
)

// istAt is defined in session_strategies_test.go, same package.

func TestTradeablePrice_RejectsNonPositivePrice(t *testing.T) {
	now := istAt(2026, 8, 19, 10, 0)
	ts := now
	if tradeablePrice(0, PriceSourceStoredBar, &ts, now, "RELIANCE") {
		t.Error("price 0 must never be tradeable, whatever the source or bar age")
	}
	if tradeablePrice(-5, PriceSourceStoredBar, &ts, now, "RELIANCE") {
		t.Error("a negative price must never be tradeable")
	}
}

func TestTradeablePrice_RejectsSyntheticSource(t *testing.T) {
	now := istAt(2026, 8, 19, 10, 0)
	ts := now
	if tradeablePrice(100, PriceSourceSynthetic, &ts, now, "RELIANCE") {
		t.Error("a synthetic price must never be tradeable, even with a fresh timestamp")
	}
}

func TestTradeablePrice_RejectsNilBarTS(t *testing.T) {
	now := istAt(2026, 8, 19, 10, 0)
	if tradeablePrice(100, PriceSourceStoredBar, nil, now, "RELIANCE") {
		t.Error("a stored-bar price with no timestamp is an unverifiable age and must be refused, not trusted")
	}
}

func TestTradeablePrice_RejectsFutureBar(t *testing.T) {
	now := istAt(2026, 8, 19, 10, 0)
	future := now.Add(time.Hour)
	if tradeablePrice(100, PriceSourceStoredBar, &future, now, "RELIANCE") {
		t.Error("a bar timestamped after `now` must be refused (negative age is not a valid freshness signal)")
	}
}

func TestTradeablePrice_TodaysBarAlwaysPasses(t *testing.T) {
	// 2026-08-19 is a Wednesday -- an ordinary trading day, no weekend/
	// holiday edge case in play.
	cases := []struct {
		name string
		now  time.Time
		bar  time.Time
	}{
		{"just after open, bar from the same minute", istAt(2026, 8, 19, 9, 16), istAt(2026, 8, 19, 9, 15)},
		{"mid-session, bar from six hours earlier today", istAt(2026, 8, 19, 15, 20), istAt(2026, 8, 19, 9, 20)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !tradeablePrice(100, PriceSourceStoredBar, &c.bar, c.now, "RELIANCE") {
				t.Errorf("a bar dated today should always be tradeable regardless of intraday age (now=%v bar=%v)", c.now, c.bar)
			}
		})
	}
}

func TestTradeablePrice_PriorDayBarWithinGraceWindowPasses(t *testing.T) {
	// Tuesday's real close, evaluated 5 minutes into Wednesday's session --
	// today's own first bar has not necessarily landed yet.
	yesterday := istAt(2026, 8, 18, 15, 30)
	now := istAt(2026, 8, 19, 9, 20)
	if !tradeablePrice(100, PriceSourceStoredBar, &yesterday, now, "RELIANCE") {
		t.Error("yesterday's real close should be accepted in the first minutes of today's session, before today's own bar could plausibly exist")
	}
}

func TestTradeablePrice_PriorDayBarPastGraceWindowFails(t *testing.T) {
	// Same prior-day bar, but now 75 minutes into today's session -- well
	// past dataFreshnessGraceMinutes (45), and the collector has had ample
	// time to produce at least one bar for today if it's actually healthy.
	yesterday := istAt(2026, 8, 18, 15, 30)
	now := istAt(2026, 8, 19, 10, 30)
	if tradeablePrice(100, PriceSourceStoredBar, &yesterday, now, "RELIANCE") {
		t.Error("a prior-day bar should be refused once the grace window has passed -- this is the actual FT-05 regression this check exists for")
	}
}

func TestTradeablePrice_StaleBarBeyondMaxAgeFailsEvenWithinGraceWindow(t *testing.T) {
	// A bar from six days ago (a genuinely dead feed), evaluated in the
	// first minutes of today's session -- inside the grace window's TIME
	// OF DAY, but the bar itself is far too old for the grace window to
	// excuse. This is what stops a week-dead collector from silently
	// passing every single morning forever.
	stale := istAt(2026, 8, 13, 15, 30) // the previous Thursday
	now := istAt(2026, 8, 19, 9, 20)
	if tradeablePrice(100, PriceSourceStoredBar, &stale, now, "RELIANCE") {
		t.Error("a bar older than maxStaleBarAge must be refused regardless of time-of-day -- the grace window bounds WHEN a prior-day bar is accepted, not HOW OLD one may be")
	}
}

func TestTradeablePrice_BarJustUnderMaxAgePassesWithinGrace(t *testing.T) {
	justUnderMax := istAt(2026, 8, 19, 9, 20).Add(-maxStaleBarAge + time.Hour)
	now := istAt(2026, 8, 19, 9, 20)
	if !tradeablePrice(100, PriceSourceStoredBar, &justUnderMax, now, "RELIANCE") {
		t.Error("a bar just inside maxStaleBarAge, within the grace window, should still be accepted")
	}
}

func TestTradeablePrice_BarJustOverMaxAgeFails(t *testing.T) {
	justOverMax := istAt(2026, 8, 19, 9, 20).Add(-maxStaleBarAge - time.Hour)
	now := istAt(2026, 8, 19, 9, 20)
	if tradeablePrice(100, PriceSourceStoredBar, &justOverMax, now, "RELIANCE") {
		t.Error("a bar just past maxStaleBarAge should be refused even though it falls within the grace window's time-of-day")
	}
}
