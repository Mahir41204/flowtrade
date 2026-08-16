package livemarket

import (
	"testing"

	"flowtrade/internal/marketdata"
)

// TestYahooSymbolResolvesReferenceSeries pins the two halves of the reference
// series definition against each other.
//
// The failure this prevents is quiet and total: yahooSymbol appends ".NS" to
// anything it doesn't recognise, so a reference key added to
// marketdata.ReferenceSeriesList without a matching case here would be
// requested as "US500.NS", 404 on every poll, store zero bars, and leave
// GlobalCueGap permanently abstaining with nothing in the logs but a debug
// line. The two facts live in different packages for good reasons (the series
// definition belongs with the market data, the vendor mapping belongs with
// the vendor client), so this is what keeps them from drifting apart.
func TestYahooSymbolResolvesReferenceSeries(t *testing.T) {
	for _, ref := range marketdata.ReferenceSeriesList {
		got := yahooSymbol(ref.Key)
		if got != ref.Upstream {
			t.Errorf("yahooSymbol(%q) = %q, want %q -- add a case in yahooSymbol for every ReferenceSeriesList entry",
				ref.Key, got, ref.Upstream)
		}
	}
}

// TestYahooSymbolStillSuffixesNSETickers guards the other direction: the
// reference cases above must not have disturbed the default path that every
// one of the ~50 tradeable NSE tickers depends on.
func TestYahooSymbolStillSuffixesNSETickers(t *testing.T) {
	cases := map[string]string{
		"RELIANCE":   "RELIANCE.NS",
		"GOLDBEES":   "GOLDBEES.NS",
		"NIFTYBEES":  "NIFTYBEES.NS",
		"NIFTY 50":   "^NSEI",
		"BANKNIFTY":  "^NSEBANK",
		" reliance ": "RELIANCE.NS", // trimmed and upper-cased
	}
	for in, want := range cases {
		if got := yahooSymbol(in); got != want {
			t.Errorf("yahooSymbol(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestYahooSymbolPassesThroughFuturesTickers guards the continuous-futures
// convention (GC=F, SI=F, ...) added for backtesting exploratory global
// futures data: these must reach Yahoo unmodified, not as "GC=F.NS".
func TestYahooSymbolPassesThroughFuturesTickers(t *testing.T) {
	cases := map[string]string{
		"GC=F": "GC=F",
		"SI=F": "SI=F",
		"CL=F": "CL=F",
		"ES=F": "ES=F",
		"gc=f": "GC=F", // upper-cased same as every other path
	}
	for in, want := range cases {
		if got := yahooSymbol(in); got != want {
			t.Errorf("yahooSymbol(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestReferenceSeriesAreNotTradeable is the invariant the whole
// reference-series concept rests on: these are rule inputs, and no path that
// turns a symbol into an order may recognise them. Both lookups below are
// real gates -- SymbolMap is what handlers.ManualTradeHandler.Place checks
// before accepting a manual order, and IsAssetKey is what marks an
// allocation sleeve a strategy is allowed to hold.
func TestReferenceSeriesAreNotTradeable(t *testing.T) {
	for _, ref := range marketdata.ReferenceSeriesList {
		if _, ok := marketdata.SymbolMap[ref.Key]; ok {
			t.Errorf("%s is in SymbolMap -- a user could place a manual order for it", ref.Key)
		}
		if marketdata.IsAssetKey(ref.Key) {
			t.Errorf("%s is an asset-class key -- an allocation strategy could hold it", ref.Key)
		}
		if !marketdata.IsReferenceSeries(ref.Key) {
			t.Errorf("%s is not recognised by IsReferenceSeries, so the engine's order-path guard would miss it", ref.Key)
		}
	}
}

// TestCollectorSymbolsIncludesReferenceSeries: being in this list is what
// gets the series collected at all, and it feeds marketfeed.DeepBackfill too
// (see cmd/api/main.go), which is what gives GlobalCueGap years of overnight
// history rather than the ~300-bar rolling window.
func TestCollectorSymbolsIncludesReferenceSeries(t *testing.T) {
	present := map[string]bool{}
	for _, sym := range marketdata.CollectorSymbols() {
		if present[sym] {
			t.Errorf("%s appears twice in CollectorSymbols -- that spends a call from the daily budget for nothing", sym)
		}
		present[sym] = true
	}
	for _, ref := range marketdata.ReferenceSeriesList {
		if !present[ref.Key] {
			t.Errorf("%s is missing from CollectorSymbols, so no bars would ever be stored for it", ref.Key)
		}
	}
}
