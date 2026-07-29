package marketfeed

import (
	"testing"
	"time"

	"flowtrade/internal/livemarket"
)

func bar(daysAgo int, close float64) livemarket.Candle {
	return livemarket.Candle{
		Time:  time.Now().AddDate(0, 0, -daysAgo),
		Open:  close,
		High:  close,
		Low:   close,
		Close: close,
	}
}

func TestDropBadTicksRemovesASpikeThatReverts(t *testing.T) {
	// The BAJFINANCE case from collector.go's own doc comment: a real level
	// around 100, one bar prints ~10x that, then reverts right back.
	bars := []livemarket.Candle{
		bar(4, 98),
		bar(3, 100),
		bar(2, 1005), // bad tick: >3x both neighbors, which are close to each other
		bar(1, 102),
		bar(0, 101),
	}

	out := dropBadTicks(bars)

	if len(out) != 4 {
		t.Fatalf("dropBadTicks removed %d bars, want exactly 1 (the spike) removed, leaving 4; got %d bars", len(bars)-len(out), len(out))
	}
	for _, b := range out {
		if b.Close == 1005 {
			t.Error("the spike bar (1005) is still present in the output")
		}
	}
}

func TestDropBadTicksKeepsARealPermanentMove(t *testing.T) {
	// A genuine step change (e.g. a real one-day circuit-breaker event or a
	// real re-rating) that does NOT revert afterward must be kept -- only a
	// spike-then-immediately-back-down pattern is a vendor error.
	bars := []livemarket.Candle{
		bar(4, 100),
		bar(3, 100),
		bar(2, 400), // big move...
		bar(1, 410), // ...but it STAYS, doesn't revert
		bar(0, 405),
	}

	out := dropBadTicks(bars)

	if len(out) != len(bars) {
		t.Errorf("dropBadTicks removed a bar from a real, non-reverting move: got %d bars, want all %d kept", len(out), len(bars))
	}
}

func TestDropBadTicksKeepsNeighborsThatAreThemselvesFarApart(t *testing.T) {
	// Even if the middle bar looks spiky relative to one neighbor, if the
	// two neighbors aren't close to each other, this isn't the narrow
	// "spike then revert" pattern -- it could be the first/last bar of a
	// real move. Must not be dropped.
	bars := []livemarket.Candle{
		bar(4, 100),
		bar(3, 100),
		bar(2, 350), // spiky vs bar(3)=100, but...
		bar(1, 340), // ...bar(1) is close to bar(2), not to bar(3)
		bar(0, 345),
	}

	out := dropBadTicks(bars)

	if len(out) != len(bars) {
		t.Errorf("dropBadTicks removed a bar where the neighbors themselves diverge: got %d bars, want all %d kept", len(out), len(bars))
	}
}

func TestDropBadTicksNeverTouchesFirstOrLastBar(t *testing.T) {
	// The filter only evaluates interior bars (i=1..len-2) -- the first and
	// last bars have no two-sided neighbor context to judge them by, and
	// must always survive unconditionally.
	bars := []livemarket.Candle{
		bar(2, 999999), // extreme, but it's the FIRST bar
		bar(1, 100),
		bar(0, 100),
	}
	out := dropBadTicks(bars)
	if len(out) != 3 || out[0].Close != 999999 {
		t.Errorf("dropBadTicks altered the first bar; got %d bars, first close = %v", len(out), out[0].Close)
	}
}

func TestDropBadTicksHandlesShortSeries(t *testing.T) {
	if out := dropBadTicks(nil); len(out) != 0 {
		t.Errorf("dropBadTicks(nil) = %d bars, want 0", len(out))
	}
	one := []livemarket.Candle{bar(0, 100)}
	if out := dropBadTicks(one); len(out) != 1 {
		t.Errorf("dropBadTicks(1 bar) = %d bars, want 1 (too short to evaluate, returned as-is)", len(out))
	}
}

func TestIsBadTick(t *testing.T) {
	cases := []struct {
		name            string
		prev, cur, next float64
		want            bool
	}{
		{"spike up that reverts", 100, 350, 102, true},
		{"spike down that reverts", 100, 30, 98, true},
		{"no spike at all", 100, 101, 102, false},
		{"spike that does not revert", 100, 350, 340, false},
		{"zero price never counts as a spike", 0, 350, 100, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isBadTick(c.prev, c.cur, c.next); got != c.want {
				t.Errorf("isBadTick(%v, %v, %v) = %v, want %v", c.prev, c.cur, c.next, got, c.want)
			}
		})
	}
}
