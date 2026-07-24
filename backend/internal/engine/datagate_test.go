package engine

import (
	"testing"

	"ruleforge/internal/marketdata"
)

// buildCandleMap returns a universe map where the first `healthy` symbols have
// `bars` candles each and the rest have none -- standing in for a feed that
// only partially populated.
func buildCandleMap(healthy, bars int) map[string][]marketdata.Candle {
	out := make(map[string][]marketdata.Candle, len(marketdata.NSESymbols))
	for i, sym := range marketdata.NSESymbols {
		if i < healthy {
			out[sym.Ticker] = make([]marketdata.Candle, bars)
		}
	}
	return out
}

func TestCheckDataGate(t *testing.T) {
	total := len(marketdata.NSESymbols)
	if total == 0 {
		t.Fatal("NSESymbols is empty; this test needs a non-empty universe")
	}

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
			ok, reason := checkDataGate(buildCandleMap(tt.healthy, tt.bars))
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
