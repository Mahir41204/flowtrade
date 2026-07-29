package engine

import (
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// TestGoldenBEESIsWatchlistable is the point of adding Gold: it must show up
// wherever the rest of NSESymbols does (watchlist search, ResolveUniverse,
// quotes), not live only inside the two allocation strategies that already
// touched it as a fixed sleeve.
func TestGoldenBEESIsWatchlistable(t *testing.T) {
	sym, ok := marketdata.SymbolMap[marketdata.AssetGold]
	if !ok {
		t.Fatal("GOLDBEES is not in marketdata.SymbolMap -- watchlist add, GetSymbols, and ResolveUniverse all key off this")
	}
	if !sym.IsETF {
		t.Error("GOLDBEES should be flagged IsETF so fundamentals.go skips generating fake company financials for it")
	}
}

// TestGoldExcludedFromFundamentals is the correctness reason IsETF exists:
// Magic Formula and Piotroski F-Score rank on EBIT/book-value/etc., numbers
// that make no sense for an ETF. Both already skip any ticker absent from
// FundamentalsMap, so the fix is simply never generating one for it.
func TestGoldExcludedFromFundamentals(t *testing.T) {
	if _, ok := marketdata.FundamentalsMap[marketdata.AssetGold]; ok {
		t.Error("GOLDBEES has a FundamentalsMap entry -- Magic Formula/Piotroski would rank it against fabricated company financials")
	}
}

// TestInUniverseReplacesAssetKeyExemption is the regression this whole
// change needed: before, a per-stock strategy's exit-cleanup loop used
// "!IsAssetKey(sym)" to avoid touching another automation's asset-class
// sleeve position sharing the same portfolio. That worked by accident only
// because none of those keys were ever reachable through ctx.Universe.
// GOLDBEES broke the accident -- it's now BOTH a real per-stock pick AND
// still AssetGold's sleeve key. inUniverse must say yes for the first case
// and no for the second.
func TestInUniverseReplacesAssetKeyExemption(t *testing.T) {
	watchlistedUniverse := []marketdata.Symbol{
		marketdata.SymbolMap["INFY"],
		marketdata.SymbolMap[marketdata.AssetGold],
	}
	if !inUniverse(watchlistedUniverse, marketdata.AssetGold) {
		t.Error("a strategy that was actually asked to consider GOLDBEES must be able to exit its own position in it")
	}

	noGoldUniverse := []marketdata.Symbol{marketdata.SymbolMap["INFY"]}
	if inUniverse(noGoldUniverse, marketdata.AssetGold) {
		t.Error("a strategy whose universe never included GOLDBEES must not treat a shared portfolio's asset-class sleeve position as its own to exit")
	}
}

// TestMomentum12_1ExitsGoldWhenWatchlisted exercises the fix end-to-end
// through a real strategy: Momentum12_1 buys GOLDBEES because it topped the
// ranking, then on a later evaluation gold falls out of the top holdings --
// it must generate a real exit, not silently hold the position forever the
// way the old !IsAssetKey guard would have.
func TestMomentum12_1ExitsGoldWhenWatchlisted(t *testing.T) {
	series := func(n int, start, perBarPct float64) []marketdata.Candle {
		out := make([]marketdata.Candle, n)
		ts := time.Now().AddDate(0, 0, -n)
		price := start
		for i := range out {
			price *= 1 + perBarPct/100
			out[i] = marketdata.Candle{Ts: ts.AddDate(0, 0, i).UnixMilli(), Open: price, High: price, Low: price, Close: price, Volume: 1000}
		}
		return out
	}

	universe := []marketdata.Symbol{
		{Ticker: "INFY", Sector: "IT"},
		{Ticker: marketdata.AssetGold, Sector: "Commodities", IsETF: true},
	}
	// INFY trends up, gold is flat -- with holdings capped at 1, INFY wins
	// the only slot and gold falls out of the top ranking this round.
	candles := map[string][]marketdata.Candle{
		"INFY":               series(260, 1500, 0.30),
		marketdata.AssetGold: series(260, 60, 0),
	}
	positions := map[string]models.Position{
		marketdata.AssetGold: {Symbol: marketdata.AssetGold, Qty: 10, AvgCost: 55},
	}

	result := Momentum12_1(StrategyContext{
		Universe:         universe,
		Candles:          candles,
		CurrentPositions: positions,
		Config:           StrategyConfig{"trendFilter": false, "holdings": float64(1)},
		Capital:          100000,
		Now:              time.Now(),
	})

	var goldTarget *TargetPosition
	for i := range result.Targets {
		if result.Targets[i].Symbol == marketdata.AssetGold {
			goldTarget = &result.Targets[i]
		}
	}
	if goldTarget == nil {
		t.Fatal("expected an exit target for GOLDBEES once it's held but no longer selected -- got none")
	}
	if goldTarget.TargetWeight != 0 {
		t.Errorf("expected a zero-weight exit for GOLDBEES, got weight %v", goldTarget.TargetWeight)
	}
}
