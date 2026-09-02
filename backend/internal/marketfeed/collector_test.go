package marketfeed

import "testing"

// TestDailyOutputSizeForFirstPassVsTopUp locks in the 2026-09-02 fix: only
// the collector's very first daily-inclusive pass should request the full
// dailyBackfillOutputSize window. Every pass after that must stay small
// (dailyTopUpOutputSize) so a routine hourly refresh can't re-upsert --
// and silently revise -- daily bars for calendar days that already closed.
// See dailyTopUpOutputSize's own doc comment for the live incident this
// guards against (MAStackDirectEntry closing a position ~15 minutes after
// opening it with no real price movement in between).
func TestDailyOutputSizeForFirstPassVsTopUp(t *testing.T) {
	if got := dailyOutputSizeFor(true); got != dailyBackfillOutputSize {
		t.Fatalf("first daily pass: want dailyBackfillOutputSize (%d), got %d", dailyBackfillOutputSize, got)
	}
	if got := dailyOutputSizeFor(false); got != dailyTopUpOutputSize {
		t.Fatalf("subsequent daily pass: want dailyTopUpOutputSize (%d), got %d", dailyTopUpOutputSize, got)
	}
	// The whole point is that these differ -- a future edit that collapses
	// them back to one constant would silently reopen the bug.
	if dailyBackfillOutputSize <= dailyTopUpOutputSize {
		t.Fatalf("dailyBackfillOutputSize (%d) must be larger than dailyTopUpOutputSize (%d)",
			dailyBackfillOutputSize, dailyTopUpOutputSize)
	}
}
