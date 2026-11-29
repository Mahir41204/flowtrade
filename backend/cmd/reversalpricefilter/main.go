package main

// Temporary, not-committed research tool: tests a minimum-price entry
// filter on Contrarian Rotation (short_term_reversal) -- built after
// minHistory (see cmd/reversalminhist) failed to reproduce the improvement
// seen from restricting to the original 500 deep-history NIFTY 500 names
// (data DEPTH isn't a good proxy for genuine index-quality/liquidity). This
// tests a more direct liquidity proxy instead. Note: the analogous filter
// was REJECTED for Breakout Rider (penny names were net positive there) --
// but that's a momentum-breakout entry (new highs, a natural quality
// filter already); this is a pure "buy the worst performers" reversal with
// NO quality screen at all, a mechanically different and more exposed
// setup, so the same conclusion isn't assumed to transfer. Delete after
// use; never commit.

import (
	"encoding/json"
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
	"sort"
)

const keyPriceFilter = "short_term_reversal_pricefilter_temp"

func priceFilterVariant(ctx engine.StrategyContext) engine.StrategyResult {
	lookbackDays := ctx.Config.Int("lookbackDays", 5)
	holdings := ctx.Config.Int("holdings", 6)
	minHistory := ctx.Config.Int("minHistory", 260)
	minPrice := ctx.Config.Float("minPrice", 0)

	type ranked struct {
		symbol string
		ret    float64
	}
	var candidates []ranked
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minHistory {
			continue
		}
		closes := marketdata.Closes(c)
		if closes[len(closes)-1] < minPrice {
			continue
		}
		ret := marketdata.TrailingReturn(closes, lookbackDays, 0)
		candidates = append(candidates, ranked{s.Ticker, ret})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ret < candidates[j].ret })
	if len(candidates) > holdings {
		candidates = candidates[:holdings]
	}

	weight := 1.0 / float64(maxInt(1, len(candidates)))
	selected := map[string]bool{}
	var targets []engine.TargetPosition
	for rank, r := range candidates {
		selected[r.symbol] = true
		targets = append(targets, engine.TargetPosition{Symbol: r.symbol, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s was among the %d worst performers over the trailing %d trading days (%.1f%%)", r.symbol, holdings, lookbackDays, r.ret),
			TriggeredRule: "short_term_reversal_price_entry",
			Features:      map[string]float64{"return_short": r.ret, "rank": float64(rank + 1)}})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] {
			targets = append(targets, engine.TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "No longer among the price-filtered weekly reversal candidates", TriggeredRule: "short_term_reversal_price_exit"})
		}
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", engine.RebalanceWeekly)}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	engine.StrategyRegistry[keyPriceFilter] = priceFilterVariant

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "short_term_reversal").First(&strat).Error; err != nil {
		panic(err)
	}
	var base map[string]interface{}
	if err := json.Unmarshal([]byte(strat.Config), &base); err != nil {
		panic(err)
	}

	minPrices := []float64{0, 20, 50, 100, 200}
	labels := []string{"no filter", "min=20", "min=50", "min=100", "min=200"}
	var variants []backtest.Variant
	for _, mp := range minPrices {
		variant := map[string]interface{}{}
		for k, v := range base {
			variant[k] = v
		}
		variant["minPrice"] = mp
		b, _ := json.Marshal(variant)
		variants = append(variants, backtest.Variant{EngineKey: keyPriceFilter, ConfigJSON: string(b)})
	}

	full, first, second, err := backtest.RunVariants(variants, backtest.Config{Capital: strat.MinCapital})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%-12s | %-40s | %-40s | %-40s\n", "variant", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-12s | %-40s | %-40s | %-40s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades")
	for i, label := range labels {
		fmt.Printf("%-12s | %s | %s | %s\n", label, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%5.2f%% %5.2f  %5.2f%% %5.1f%% %5d", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades)
}
