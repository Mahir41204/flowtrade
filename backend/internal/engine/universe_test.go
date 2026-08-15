package engine

import (
	"testing"

	"github.com/google/uuid"
)

// TestResolveUniverseAutomationOverride checks the override path (an
// automation's own Symbols list) wins over the watchlist/default rule and
// never touches the database -- it must not, since these tests run without
// one (see requireTestDB in tick_test.go for the DB-backed tests in this
// package; this one deliberately isn't one of them).
func TestResolveUniverseAutomationOverride(t *testing.T) {
	symbols, source := ResolveUniverse(uuid.New(), UniverseModeCustom, []string{"RELIANCE", "TCS"})
	if source != UniverseAutomation {
		t.Fatalf("source = %q, want %q", source, UniverseAutomation)
	}
	if len(symbols) != 2 {
		t.Fatalf("got %d symbols, want 2: %+v", len(symbols), symbols)
	}
	got := map[string]bool{symbols[0].Ticker: true, symbols[1].Ticker: true}
	if !got["RELIANCE"] || !got["TCS"] {
		t.Errorf("got tickers %v, want RELIANCE and TCS", got)
	}
}

// TestResolveUniverseOverrideDedupesAndDropsUnknown mirrors what
// automation.go's Create is supposed to have already guaranteed (every
// stored symbol is valid) but checks ResolveUniverse doesn't trust that
// blindly: a duplicate collapses, and an unknown ticker slipping through
// some other path is dropped rather than crashing or being traded blind.
func TestResolveUniverseOverrideDedupesAndDropsUnknown(t *testing.T) {
	symbols, source := ResolveUniverse(uuid.New(), UniverseModeCustom, []string{"RELIANCE", "RELIANCE", "NOT-A-REAL-TICKER"})
	if source != UniverseAutomation {
		t.Fatalf("source = %q, want %q", source, UniverseAutomation)
	}
	if len(symbols) != 1 || symbols[0].Ticker != "RELIANCE" {
		t.Fatalf("got %+v, want exactly [RELIANCE]", symbols)
	}
}

// TestResolveUniverseModeAllIgnoresWatchlist checks "all" never touches the
// database at all (it must not, since this test runs without one) -- the
// whole point of the mode is to ignore whatever's on the user's watchlist.
func TestResolveUniverseModeAllIgnoresWatchlist(t *testing.T) {
	symbols, source := ResolveUniverse(uuid.New(), UniverseModeAll, nil)
	if source != UniverseDefault {
		t.Fatalf("source = %q, want %q", source, UniverseDefault)
	}
	if len(symbols) == 0 {
		t.Fatal("expected the full tracked universe, got zero symbols")
	}
}

func TestSymbolScoped(t *testing.T) {
	cases := []struct {
		engineKey string
		want      bool
	}{
		{"momentum_12_1", true},
		{"rsi2_mean_reversion", true},
		{"sector_rotation", true},
		{"trend_200sma", false},
		{"dual_momentum_gem", false},
		{"permanent_portfolio", false},
		{"gold_vol_target", false},
		{"silver_vol_target", false},
		{"overnight_drift", false},
		{"global_cue_gap", false},
		{"volatility_targeted_allocation", false},
		{"blended", false},
		{"some_future_strategy_nobody_registered_yet", false},
		{"bollinger_keltner_squeeze", true},
		{"adx_trend_gate", true},
		{"turtle_soup_reversal", true},
		{"turn_of_month", false},
		{"pairs_relative_rotation", false},
	}
	for _, tc := range cases {
		if got := SymbolScoped(tc.engineKey); got != tc.want {
			t.Errorf("SymbolScoped(%q) = %v, want %v", tc.engineKey, got, tc.want)
		}
	}
}

func TestAutomationSymbolsParsing(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"empty string means no override", "", nil},
		{"empty array means no override", "[]", nil},
		{"malformed JSON means no override", "{not json", nil},
		{"valid list", `["RELIANCE","TCS"]`, []string{"RELIANCE", "TCS"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := automationSymbols(tc.raw)
			if len(got) != len(tc.want) {
				t.Fatalf("automationSymbols(%q) = %v, want %v", tc.raw, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("automationSymbols(%q)[%d] = %q, want %q", tc.raw, i, got[i], tc.want[i])
				}
			}
		})
	}
}
