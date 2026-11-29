package main

// Temporary, not-committed research tool: tests a 200-day trend filter on
// Contrarian Rotation (short_term_reversal) -- only buy a short-term dip if
// the name's LONGER-term trend is still up (price > 200-day SMA), same idea
// RSI2MeanReversion already uses per its own doc comment, which explicitly
// contrasts itself with short_term_reversal's total lack of one: "will also
// catch names in genuine, deeper trouble". Built after the corrected
// diagnostic (post rebalance-gating fix, see
// flowtrade_backtest_rebalance_gating_bugfix_2026-08-27 memory) showed a
// real, not-catastrophic-but-weak baseline (CAGR 3.72%, Sharpe 0.03, MaxDD
// 53.66%) with several worst trades being sustained 3-4+ week declines, not
// quick failed bounces -- exactly what a trend filter targets. Delete after
// use; never commit.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
	"sort"
)

const keyTrendFilter = "short_term_reversal_trendfilter_temp"

func trendFilterVariant(ctx engine.StrategyContext) engine.StrategyResult {
	lookbackDays := ctx.Config.Int("lookbackDays", 5)
	holdings := ctx.Config.Int("holdings", 6)
	minHistory := ctx.Config.Int("minHistory", 260)
	trendLen := ctx.Config.Int("trendSMALen", 200)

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
		price := closes[len(closes)-1]
		sma := marketdata.SMA(closes, trendLen)
		if sma <= 0 || price <= sma {
			continue // longer-term trend isn't up -- skip, no matter how oversold short-term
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
			Reason:        fmt.Sprintf("%s was among the %d worst performers over the trailing %d trading days (%.1f%%) while still above its %d-day trend", r.symbol, holdings, lookbackDays, r.ret, trendLen),
			TriggeredRule: "short_term_reversal_trend_entry",
			Features:      map[string]float64{"return_short": r.ret, "rank": float64(rank + 1)}})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] {
			targets = append(targets, engine.TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "No longer among the trend-filtered weekly reversal candidates", TriggeredRule: "short_term_reversal_trend_exit"})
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

	engine.StrategyRegistry[keyTrendFilter] = trendFilterVariant

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "short_term_reversal").First(&strat).Error; err != nil {
		panic(err)
	}

	variants := []backtest.Variant{
		{EngineKey: "short_term_reversal", ConfigJSON: strat.Config},
		{EngineKey: keyTrendFilter, ConfigJSON: strat.Config},
	}
	labels := []string{"original", "trendfilter(200d)"}

	full, first, second, err := backtest.RunVariants(variants, backtest.Config{Capital: strat.MinCapital})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%-18s | %-40s | %-40s | %-40s\n", "variant", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-18s | %-40s | %-40s | %-40s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades")
	for i, label := range labels {
		fmt.Printf("%-18s | %s | %s | %s\n", label, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%5.2f%% %5.2f  %5.2f%% %5.1f%% %5d", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades)
}
