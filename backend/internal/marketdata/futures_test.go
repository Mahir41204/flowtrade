package marketdata

import (
	"strings"
	"testing"
	"time"
)

func TestFuturesCatalogMapsConsistent(t *testing.T) {
	if len(FUTSymbols) == 0 {
		t.Fatal("FUTSymbols is empty")
	}
	if len(FUTSymbols) != len(FUTSymbolMap) || len(FUTSymbols) != len(FUTContractMap) {
		t.Fatalf("map sizes disagree: FUTSymbols=%d FUTSymbolMap=%d FUTContractMap=%d",
			len(FUTSymbols), len(FUTSymbolMap), len(FUTContractMap))
	}
	for _, s := range FUTSymbols {
		if !strings.HasSuffix(s.Ticker, futuresTickerSuffix) {
			t.Errorf("FUTSymbols ticker %q missing %q suffix", s.Ticker, futuresTickerSuffix)
		}
		c, ok := FUTContractMap[s.Ticker]
		if !ok {
			t.Errorf("FUTContractMap missing %q", s.Ticker)
			continue
		}
		if c.Underlying == "" {
			t.Errorf("%q has empty Underlying", s.Ticker)
		}
		if c.Ticker != s.Ticker {
			t.Errorf("contract Ticker %q != symbol Ticker %q", c.Ticker, s.Ticker)
		}
		if _, ok := FUTSymbolMap[s.Ticker]; !ok {
			t.Errorf("FUTSymbolMap missing %q", s.Ticker)
		}
	}
}

// The whole safety story of the feature depends on the futures universe being
// a SEPARATE list -- never reaching the equity collector, deep-backfill, data
// gate, or per-tick candle budget, all of which size off len(NSESymbols).
func TestFuturesUniverseIsDisjointFromEquity(t *testing.T) {
	collector := make(map[string]bool)
	for _, s := range CollectorSymbols() {
		collector[s] = true
	}
	for _, s := range FUTSymbols {
		if _, ok := SymbolMap[s.Ticker]; ok {
			t.Errorf("%q is in the equity SymbolMap", s.Ticker)
		}
		if collector[s.Ticker] {
			t.Errorf("%q is in CollectorSymbols() -- the equity feed must never see it", s.Ticker)
		}
	}
	for _, s := range NSESymbols {
		if IsFuturesSymbol(s.Ticker) {
			t.Errorf("equity ticker %q collides with a futures ticker", s.Ticker)
		}
	}
}

func TestLotSizeForFallsBackToOne(t *testing.T) {
	if got := LotSizeFor("RELIANCE"); got != 1 {
		t.Errorf("LotSizeFor(equity) = %v, want 1", got)
	}
	if got := LotSizeFor("NOT-A-REAL-SYMBOL"); got != 1 {
		t.Errorf("LotSizeFor(unknown) = %v, want 1", got)
	}
	if _, ok := FuturesTickerFor("RELIANCE"); ok {
		if got := LotSizeFor("RELIANCE-FUT"); got <= 1 {
			t.Errorf("LotSizeFor(RELIANCE-FUT) = %v, want a real lot size > 1", got)
		}
	}
}

func TestUnderlyingOfRoundTrips(t *testing.T) {
	tk, ok := FuturesTickerFor("RELIANCE")
	if !ok {
		t.Skip("RELIANCE-FUT not catalogued in the seed list")
	}
	if got := UnderlyingOf(tk); got != "RELIANCE" {
		t.Errorf("UnderlyingOf(%q) = %q, want RELIANCE", tk, got)
	}
	// A structurally-valid but uncatalogued futures ticker still strips.
	if got := UnderlyingOf("ZZZZ-FUT"); got != "ZZZZ" {
		t.Errorf("UnderlyingOf(ZZZZ-FUT) = %q, want ZZZZ", got)
	}
	if got := UnderlyingOf("RELIANCE"); got != "" {
		t.Errorf("UnderlyingOf(non-future) = %q, want empty", got)
	}
}

func TestLotSizeAsOfWalksHistory(t *testing.T) {
	// Temporarily inject a history onto a catalogued contract.
	tk, ok := FuturesTickerFor("RELIANCE")
	if !ok {
		t.Skip("RELIANCE-FUT not catalogued")
	}
	orig := FUTContractMap[tk]
	defer func() { FUTContractMap[tk] = orig }()

	c := orig
	c.LotSize = 500
	c.LotHistory = []LotRevision{
		{EffectiveFrom: "2018-01-01", LotSize: 250},
		{EffectiveFrom: "2021-06-01", LotSize: 500},
	}
	FUTContractMap[tk] = c

	d := func(s string) time.Time { tm, _ := time.Parse("2006-01-02", s); return tm }
	if got := LotSizeAsOf(tk, d("2019-03-15")); got != 250 {
		t.Errorf("LotSizeAsOf 2019 = %v, want 250", got)
	}
	if got := LotSizeAsOf(tk, d("2022-03-15")); got != 500 {
		t.Errorf("LotSizeAsOf 2022 = %v, want 500", got)
	}
	if got := LotSizeAsOf(tk, d("2010-01-01")); got != 500 {
		t.Errorf("LotSizeAsOf pre-history = %v, want fallback 500", got)
	}
}
