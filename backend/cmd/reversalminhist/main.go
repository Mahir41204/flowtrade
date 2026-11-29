package main

// Temporary, not-committed research tool: sweeps Contrarian Rotation's
// (short_term_reversal) EXISTING minHistory config parameter (currently 260
// trading days) against the UNMODIFIED live strategy code, on the FULL
// ~2,500-symbol universe -- built after confirming that restricting to just
// the original 500 deep-history symbols (via UNIVERSE_LIMIT_500) turned a
// weak/regime-flipping backtest (full CAGR 3.72%, Sharpe 0.03, second-half
// Sharpe -0.93) into a consistently better one (CAGR 8.86%, Sharpe 0.20,
// second-half Sharpe +0.10) on every metric in every period. Rather than
// hardcode a universe restriction, this tests whether raising the
// strategy's OWN minHistory knob reproduces that same effect naturally --
// requiring more real history as a candidate correlates with being an
// established, liquid name, without hand-picking a symbol list. Delete
// after use; never commit.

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
	if err := database.DB.Where("engine_key = ?", "short_term_reversal").First(&strat).Error; err != nil {
		panic(err)
	}

	var base map[string]interface{}
	if err := json.Unmarshal([]byte(strat.Config), &base); err != nil {
		panic(err)
	}

	minHistories := []int{260, 400, 600, 800, 900, 1200, 1600}
	var configs []string
	for _, mh := range minHistories {
		variant := map[string]interface{}{}
		for k, v := range base {
			variant[k] = v
		}
		variant["minHistory"] = mh
		b, _ := json.Marshal(variant)
		configs = append(configs, string(b))
	}

	full, first, second, err := backtest.RunSweep("short_term_reversal", configs, backtest.Config{
		Capital: strat.MinCapital,
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%-6s | %-40s | %-40s | %-40s\n", "minH", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-6s | %-40s | %-40s | %-40s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades", "CAGR  Sharpe MaxDD  Win%  Trades")
	for i, mh := range minHistories {
		fmt.Printf("%-6d | %s | %s | %s\n", mh, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%5.2f%% %5.2f  %5.2f%% %5.1f%% %5d", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades)
}
