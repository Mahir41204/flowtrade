package engine

import (
	"testing"
	"time"

	"ruleforge/internal/marketdata"
	"ruleforge/internal/models"
)

// trendingCandles builds `n` daily bars rising at a constant per-bar rate,
// which is enough for TrailingReturn over the 63- and 126-bar lookbacks
// SectorRotation scores on.
func trendingCandles(n int, start, perBarPct float64) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, n)
	price := start
	ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		price *= 1 + perBarPct/100
		out = append(out, marketdata.Candle{
			Ts:   ts.AddDate(0, 0, i).UnixMilli(),
			Open: price, High: price, Low: price, Close: price, Volume: 1000,
		})
	}
	return out
}

// TestSectorRotationCapsStocksPerSector is the regression for the "applies
// to every stock at once" complaint: before the per-sector cap, picking the
// top sectors meant buying every constituent of each, which spread the
// account across 20+ names and guaranteed most orders were rejected for want
// of capital.
func TestSectorRotationCapsStocksPerSector(t *testing.T) {
	// Six names across two sectors, each with a distinct trend strength so
	// the within-sector ranking is unambiguous.
	universe := []marketdata.Symbol{
		{Ticker: "FIN1", Sector: "Financials"},
		{Ticker: "FIN2", Sector: "Financials"},
		{Ticker: "FIN3", Sector: "Financials"},
		{Ticker: "IT1", Sector: "IT"},
		{Ticker: "IT2", Sector: "IT"},
		{Ticker: "IT3", Sector: "IT"},
	}
	candles := map[string][]marketdata.Candle{
		"FIN1": trendingCandles(200, 100, 0.30), // strongest overall
		"FIN2": trendingCandles(200, 100, 0.20),
		"FIN3": trendingCandles(200, 100, 0.10),
		"IT1":  trendingCandles(200, 100, 0.05),
		"IT2":  trendingCandles(200, 100, 0.04),
		"IT3":  trendingCandles(200, 100, 0.03),
	}

	ctx := StrategyContext{
		Universe:         universe,
		Candles:          candles,
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{"sectorsHeld": float64(1), "stocksPerSector": float64(2)},
		Capital:          100000,
		Now:              time.Now(),
	}

	result := SectorRotation(ctx)

	var entries []TargetPosition
	for _, tgt := range result.Targets {
		if tgt.TargetWeight > 0 {
			entries = append(entries, tgt)
		}
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entry targets, want 2 (1 sector x 2 stocks); targets: %+v", len(entries), entries)
	}

	// The two picks must be the strongest names in the leading sector, not an
	// arbitrary pair -- selection by criteria is the whole point.
	picked := map[string]bool{}
	var totalWeight float64
	for _, e := range entries {
		picked[e.Symbol] = true
		totalWeight += e.TargetWeight
	}
	if !picked["FIN1"] || !picked["FIN2"] {
		t.Errorf("picked %v, want the two strongest Financials (FIN1, FIN2)", picked)
	}

	// One sector held means its full weight is split across the picks, so the
	// capped basket must still be fully invested rather than leaving the rest
	// of the allocation stranded.
	if totalWeight < 0.99 || totalWeight > 1.01 {
		t.Errorf("entry weights sum to %.4f, want ~1.0", totalWeight)
	}

	for _, e := range entries {
		if e.Features["rank_in_sector"] == 0 {
			t.Errorf("%s has no rank_in_sector feature -- the journal can't show why it was picked", e.Symbol)
		}
	}
}

// TestSectorRotationHonoursUniverse checks that the strategy only ever
// considers the pool it was handed (see ResolveUniverse) -- a watchlist of
// three names must not produce a target for anything outside it.
func TestSectorRotationHonoursUniverse(t *testing.T) {
	universe := []marketdata.Symbol{
		{Ticker: "FIN1", Sector: "Financials"},
		{Ticker: "FIN2", Sector: "Financials"},
	}
	// Candles exist for a third name the user never added; it must be ignored.
	candles := map[string][]marketdata.Candle{
		"FIN1": trendingCandles(200, 100, 0.30),
		"FIN2": trendingCandles(200, 100, 0.20),
		"FIN3": trendingCandles(200, 100, 0.90),
	}

	result := SectorRotation(StrategyContext{
		Universe:         universe,
		Candles:          candles,
		CurrentPositions: map[string]models.Position{},
		Config:           StrategyConfig{},
		Capital:          100000,
		Now:              time.Now(),
	})

	for _, tgt := range result.Targets {
		if tgt.Symbol == "FIN3" {
			t.Fatal("strategy targeted a symbol outside the universe it was given")
		}
	}
}
