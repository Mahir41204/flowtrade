package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
)

// buildCandleMap returns a universe map where the first `healthy` symbols
// have `bars` candles each and the rest have none -- standing in for a feed
// that only partially populated. The last candle in every healthy series is
// timestamped lastBarTS, since checkDataGate's freshness check (see
// TestCheckDataGate_Freshness below) reads only the newest bar's Ts.
func buildCandleMap(healthy, bars int, lastBarTS time.Time) map[string][]marketdata.Candle {
	out := make(map[string][]marketdata.Candle, len(marketdata.NSESymbols))
	for i, sym := range marketdata.NSESymbols {
		if i < healthy {
			series := make([]marketdata.Candle, bars)
			if bars > 0 {
				series[bars-1].Ts = lastBarTS.UnixMilli()
			}
			out[sym.Ticker] = series
		}
	}
	return out
}

func TestCheckDataGate(t *testing.T) {
	total := len(marketdata.NSESymbols)
	if total == 0 {
		t.Fatal("NSESymbols is empty; this test needs a non-empty universe")
	}
	// A fixed, ordinary trading-day instant -- every case below stamps its
	// candles at exactly this "now" (or leaves them absent) so only the
	// COUNT dimension is under test here; see TestCheckDataGate_Freshness
	// for the recency dimension.
	now := istAt(2026, 8, 19, 11, 0)

	tests := []struct {
		name    string
		healthy int
		bars    int
		wantOK  bool
	}{
		{
			// The case this gate exists for: an empty feed must not look like
			// "no symbol qualifies", which the ranking strategies would turn
			// into a zero target weight for every held position.
			name:    "empty feed is closed",
			healthy: 0,
			bars:    0,
			wantOK:  false,
		},
		{
			name:    "fully populated feed is open",
			healthy: total,
			bars:    minCandlesForSignal,
			wantOK:  true,
		},
		{
			name:    "symbols present but all too short is closed",
			healthy: total,
			bars:    minCandlesForSignal - 1,
			wantOK:  false,
		},
		{
			// A handful of thin symbols is normal -- new listings, vendor
			// gaps -- and each strategy already skips those individually.
			name:    "one thin symbol still open",
			healthy: total - 1,
			bars:    minCandlesForSignal,
			wantOK:  true,
		},
		{
			// The threshold is "strictly fewer than half", so an even split
			// still trades -- half the universe is plenty to rank against.
			name:    "exactly half healthy is open",
			healthy: (total + 1) / 2,
			bars:    minCandlesForSignal,
			wantOK:  true,
		},
		{
			name:    "just under half healthy is closed",
			healthy: (total / 2) - 1,
			bars:    minCandlesForSignal,
			wantOK:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, reason := checkDataGate(buildCandleMap(tt.healthy, tt.bars, now), now)
			if ok != tt.wantOK {
				t.Fatalf("checkDataGate() ok = %v, want %v (reason: %q)", ok, tt.wantOK, reason)
			}
			// A closed gate must say why -- an automation that silently stops
			// trading is exactly the failure mode CLAUDE.md's explainability
			// rule forbids.
			if !ok && reason == "" {
				t.Error("checkDataGate() closed the gate without a reason")
			}
			if ok && reason != "" {
				t.Errorf("checkDataGate() open but gave reason %q", reason)
			}
		})
	}
}

// TestCheckDataGate_Freshness is the FT-05 regression coverage: a feed with
// PLENTY of history (every count-based check above passes) but whose bars
// have stopped updating must still be treated as an outage, not a healthy
// signal -- see checkDataGate's own doc comment on why bar COUNT alone
// can't tell "the collector died last week" apart from "the market has
// been quiet".
func TestCheckDataGate_Freshness(t *testing.T) {
	total := len(marketdata.NSESymbols)
	now := istAt(2026, 8, 19, 11, 0) // mid-session, ordinary Wednesday

	t.Run("fully populated but every bar is a week stale is closed", func(t *testing.T) {
		staleTS := now.AddDate(0, 0, -7)
		ok, reason := checkDataGate(buildCandleMap(total, minCandlesForSignal, staleTS), now)
		if ok {
			t.Fatal("checkDataGate() should close on a week-stale feed even though every symbol has ample bar COUNT")
		}
		if reason == "" {
			t.Error("checkDataGate() closed the gate without a reason")
		}
	})

	t.Run("fully populated with today's bars is open", func(t *testing.T) {
		ok, _ := checkDataGate(buildCandleMap(total, minCandlesForSignal, now), now)
		if !ok {
			t.Fatal("checkDataGate() should stay open when every symbol's newest bar is dated today")
		}
	})

	t.Run("yesterday's bars within the post-open grace window are open", func(t *testing.T) {
		earlyOpen := istAt(2026, 8, 19, 9, 20)
		yesterdayClose := istAt(2026, 8, 18, 15, 30)
		ok, _ := checkDataGate(buildCandleMap(total, minCandlesForSignal, yesterdayClose), earlyOpen)
		if !ok {
			t.Fatal("checkDataGate() should stay open on yesterday's real close in the first minutes of today's session, before today's own bar could plausibly exist yet")
		}
	})

	t.Run("yesterday's bars past the grace window are closed", func(t *testing.T) {
		yesterdayClose := istAt(2026, 8, 18, 15, 30)
		ok, _ := checkDataGate(buildCandleMap(total, minCandlesForSignal, yesterdayClose), now)
		if ok {
			t.Fatal("checkDataGate() should close once the grace window has passed and every bar is still dated yesterday")
		}
	})

	t.Run("just under half fresh, half stale is open", func(t *testing.T) {
		freshHalf := (total + 1) / 2
		candles := buildCandleMap(freshHalf, minCandlesForSignal, now)
		staleTS := now.AddDate(0, 0, -7)
		for i := freshHalf; i < total; i++ {
			series := make([]marketdata.Candle, minCandlesForSignal)
			series[minCandlesForSignal-1].Ts = staleTS.UnixMilli()
			candles[marketdata.NSESymbols[i].Ticker] = series
		}
		ok, _ := checkDataGate(candles, now)
		if !ok {
			t.Fatal("checkDataGate() should stay open when at least half the universe has a fresh bar, mirroring the count check's own threshold")
		}
	})
}
