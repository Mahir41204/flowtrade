package main

// Temporary, not-committed verification tool: runs engine.VolumeSurgeCrossover
// (internal/engine/strategies5.go) against real NSE history via
// backtest.RunSweep. As of 2026-09-15 (this run): tests the new
// requireSpikeHeld flag (false=current shipped behavior vs true=the
// re-added "spike gain not yet given back" confirmation) at
// volumeSpikeWindowDays=10 (the established best window from the prior
// sweep), on BOTH the NIFTY 500 subset and the full ~2527-symbol universe,
// to see whether it recovers the second-half improvement the old
// (differently-built) confirmDays=4 version had. Delete after use; never
// commit.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"fmt"
	"sort"

	"go.uber.org/zap"
)

func main() {
	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)

	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	heldValues := []bool{false, true}
	configJSONs := make([]string, len(heldValues))
	for i, h := range heldValues {
		configJSONs[i] = fmt.Sprintf(`{"fastLength":8,"midLength":34,"exitSlowLength":50,"volumeMultiple":2.0,"volumeAvgLookback":10,"volumeSpikeWindowDays":10,"dryCandleLookback":10,"dryCandleRatio":0.5,"positionSize":0.12,"maxPositions":8,"exitBufferPct":0,"requireSpikeHeld":%v}`, h)
	}

	runSweep("NIFTY 500", heldValues, configJSONs, backtest.Config{
		Capital:  100000,
		Universe: marketdata.NSESymbols[:500],
	}, 500)

	runSweep("FULL UNIVERSE", heldValues, configJSONs, backtest.Config{
		Capital:  100000,
		Universe: marketdata.NSESymbols,
	}, len(marketdata.NSESymbols))
}

func runSweep(label string, heldValues []bool, configJSONs []string, cfg backtest.Config, universeSize int) {
	full, first, second, err := backtest.RunSweep("volume_surge_crossover", configJSONs, cfg)
	if err != nil {
		panic(err)
	}

	fmt.Printf("\n########## %s -- requireSpikeHeld sweep (volumeSpikeWindowDays=10 fixed) ##########\n", label)
	fmt.Printf("Universe: %d symbols\n\n", universeSize)
	fmt.Printf("%-18s | %-45s | %-45s | %-45s\n", "requireSpikeHeld", "FULL PERIOD", "FIRST HALF", "SECOND HALF")
	fmt.Printf("%-18s | %-45s | %-45s | %-45s\n", "", "CAGR  Sharpe MaxDD  Win%  Trades AvgHold", "CAGR  Sharpe MaxDD  Win%  Trades AvgHold", "CAGR  Sharpe MaxDD  Win%  Trades AvgHold")
	for i, h := range heldValues {
		fmt.Printf("%-18v | %s | %s | %s\n", h, fmt1(full[i]), fmt1(first[i]), fmt1(second[i]))
	}

	fmt.Println("\nassumptions:")
	for _, a := range full[0].Assumptions {
		fmt.Println(" -", a)
	}
	fmt.Printf("bars available: %d\n", full[0].BarsAvailable)

	printTradeLog(fmt.Sprintf("%s -- SECOND HALF, requireSpikeHeld=true", label), second[1].Aggregate.Trades)
}

// printTradeLog prints every completed round-trip (a "sell" Trade carries
// EntryDate/EntryPrice for the matching earlier buy) in the given period,
// sorted worst PnL first, plus a quick/slow-exit split -- a quick exit
// (<=2 bars held) is the shape a whipsawing exit rule (SMA-cross or
// dry-candle firing right after entry) would produce.
func printTradeLog(label string, trades []backtest.Trade) {
	var sells []backtest.Trade
	for _, t := range trades {
		if t.Side == "sell" {
			sells = append(sells, t)
		}
	}
	sort.Slice(sells, func(i, j int) bool { return sells[i].PnL < sells[j].PnL })

	quick, slow := 0, 0
	quickPnL, slowPnL := 0.0, 0.0
	wins, losses := 0, 0
	for _, t := range sells {
		if t.HoldDays <= 2 {
			quick++
			quickPnL += t.PnL
		} else {
			slow++
			slowPnL += t.PnL
		}
		if t.PnL > 0 {
			wins++
		} else {
			losses++
		}
	}

	fmt.Printf("\n=== %s: %d round-trips (%d wins / %d losses) ===\n", label, len(sells), wins, losses)
	fmt.Printf("quick exits (<=2 bars held): %d trades, total PnL %.0f\n", quick, quickPnL)
	fmt.Printf("slower exits (>2 bars held):  %d trades, total PnL %.0f\n", slow, slowPnL)

	fmt.Println("\n-- 15 worst trades --")
	fmt.Printf("%-12s %-12s %10s  %-12s %10s  %5s  %10s\n", "symbol", "entry_date", "entry_px", "exit_date", "exit_px", "hold", "pnl")
	for i := 0; i < len(sells) && i < 15; i++ {
		t := sells[i]
		fmt.Printf("%-12s %-12s %10.2f  %-12s %10.2f  %5d  %10.0f\n",
			t.Symbol, t.EntryDate.Format("2006-01-02"), t.EntryPrice, t.Date.Format("2006-01-02"), t.Price, t.HoldDays, t.PnL)
	}

	fmt.Println("\n-- 10 best trades --")
	fmt.Printf("%-12s %-12s %10s  %-12s %10s  %5s  %10s\n", "symbol", "entry_date", "entry_px", "exit_date", "exit_px", "hold", "pnl")
	for i := len(sells) - 1; i >= 0 && i >= len(sells)-10; i-- {
		t := sells[i]
		fmt.Printf("%-12s %-12s %10.2f  %-12s %10.2f  %5d  %10.0f\n",
			t.Symbol, t.EntryDate.Format("2006-01-02"), t.EntryPrice, t.Date.Format("2006-01-02"), t.Price, t.HoldDays, t.PnL)
	}
}

func fmt1(r backtest.Result) string {
	a := r.Aggregate
	return fmt.Sprintf("%6.2f%% %6.2f  %6.2f%%  %5.1f%%  %6d  %6.1fd", a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades, a.AvgHoldDays)
}
