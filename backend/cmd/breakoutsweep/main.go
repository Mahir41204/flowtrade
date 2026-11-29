package main

// Temporary, not-committed research tool: sweeps Breakout Rider's
// atrStopMultiple through several values against the UNMODIFIED live
// donchian_breakout strategy code (a pure config change, no new strategy
// variant needed) -- built after cmd/breakoutdiag found the 2xATR stop has
// a 0% win rate across 186 trades, averaging -7.67% each on a ~9-day hold
// with almost no favorable move first (2.83% avg MFE), suggesting it's
// cutting near-immediate breakout failures rather than protecting real
// winners-gone-bad. Each value is checked on the full period AND an even
// first/second-half split, so a candidate only counts if it holds up on
// both halves, not just the aggregate. Delete after use; never commit.

import (
	"encoding/json"
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
)

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "donchian_breakout").First(&strat).Error; err != nil {
		panic(err)
	}

	var base map[string]interface{}
	if err := json.Unmarshal([]byte(strat.Config), &base); err != nil {
		panic(err)
	}

	exitLens := []int{6, 7, 8, 9, 10, 12, 15}
	var configs []string
	for _, e := range exitLens {
		variant := map[string]interface{}{}
		for k, v := range base {
			variant[k] = v
		}
		variant["exitChannel"] = e
		b, _ := json.Marshal(variant)
		configs = append(configs, string(b))
	}

	full, first, second, err := backtest.RunSweep("donchian_breakout", configs, backtest.Config{
		Capital: strat.MinCapital,
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%-6s | %-40s | %-40s | %-40s\n", "exitN", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-6s | %-40s | %-40s | %-40s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades")
	for i, e := range exitLens {
		fmt.Printf("%-6d | %s | %s | %s\n", e, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%5.2f%% %5.2f  %5.2f%% %5.1f%% %5d", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades)
}
