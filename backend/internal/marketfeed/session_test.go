package marketfeed

import (
	"testing"
	"time"
)

func ist(t *testing.T, s string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", s, IST)
	if err != nil {
		t.Fatalf("bad fixture time %q: %v", s, err)
	}
	return parsed
}

func TestIsMarketOpen(t *testing.T) {
	tests := []struct {
		name string
		when string
		want bool
	}{
		// 2026-07-24 is a Friday, 2026-07-25/26 the weekend.
		{name: "midway through the session", when: "2026-07-24 12:00", want: true},
		{name: "exactly at open", when: "2026-07-24 09:15", want: true},
		// Close moved from 15:30 to 15:35 on 2026-08-03 -- see
		// risk.IsMarketOpen's doc comment for the Closing Auction Session
		// change this collector needs to keep polling through.
		{name: "old close time is still within the session", when: "2026-07-24 15:30", want: true},
		{name: "exactly at close", when: "2026-07-24 15:35", want: true},
		// Pre-open (09:00-09:15) is a call auction, not continuous trading.
		{name: "pre-open window is closed", when: "2026-07-24 09:00", want: false},
		{name: "just before open", when: "2026-07-24 09:14", want: false},
		{name: "just after close", when: "2026-07-24 15:36", want: false},
		{name: "overnight", when: "2026-07-24 22:00", want: false},
		{name: "saturday midsession-time", when: "2026-07-25 12:00", want: false},
		{name: "sunday midsession-time", when: "2026-07-26 12:00", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsMarketOpen(ist(t, tc.when)); got != tc.want {
				t.Errorf("IsMarketOpen(%s) = %v, want %v", tc.when, got, tc.want)
			}
		})
	}
}

// The collector sleeps until NextOpen when the market is shut -- that sleep
// is precisely what holds the 15:30 close steady until the next session.
func TestNextOpen(t *testing.T) {
	tests := []struct {
		name string
		from string
		want string
	}{
		{name: "before open, same day", from: "2026-07-24 06:00", want: "2026-07-24 09:15"},
		{name: "after close rolls to next weekday", from: "2026-07-23 16:00", want: "2026-07-24 09:15"},
		{name: "friday evening skips the weekend", from: "2026-07-24 16:00", want: "2026-07-27 09:15"},
		{name: "saturday skips to monday", from: "2026-07-25 12:00", want: "2026-07-27 09:15"},
		{name: "sunday skips to monday", from: "2026-07-26 12:00", want: "2026-07-27 09:15"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NextOpen(ist(t, tc.from))
			if !got.Equal(ist(t, tc.want)) {
				t.Errorf("NextOpen(%s) = %s, want %s", tc.from, got.Format(time.RFC3339), tc.want)
			}
		})
	}
}

// PollInterval implements interval = session / (budget / symbols), clamped.
func TestPollInterval(t *testing.T) {
	const (
		floor   = 30 * time.Second
		ceiling = 15 * time.Minute
	)

	tests := []struct {
		name    string
		budget  int
		symbols int
		want    time.Duration
	}{
		// 4000 budget / 30 symbols = 133 cycles; 22800s / 133 = 171s (session
		// extended from 22500s on 2026-08-03, see sessionSeconds' own comment).
		{name: "default budget and universe", budget: 4000, symbols: 30, want: 171 * time.Second},
		// A big budget would imply a sub-second cadence -- clamped to floor.
		{name: "huge budget clamps to floor", budget: 1_000_000, symbols: 30, want: floor},
		// Too small to complete even one pass -- clamped to ceiling.
		{name: "budget below one full cycle", budget: 10, symbols: 30, want: ceiling},
		{name: "zero budget clamps to ceiling", budget: 0, symbols: 30, want: ceiling},
		// Guards against a divide-by-zero when no symbols are configured.
		{name: "no symbols does not panic", budget: 4000, symbols: 0, want: floor},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := PollInterval(tc.budget, tc.symbols, floor, ceiling)
			if got != tc.want {
				t.Errorf("PollInterval(budget=%d, symbols=%d) = %s, want %s",
					tc.budget, tc.symbols, got, tc.want)
			}
		})
	}
}
