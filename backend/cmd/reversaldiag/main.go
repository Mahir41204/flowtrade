package main

// Temporary, not-committed diagnostic tool: same trade-level diagnostic
// approach cmd/breakoutdiag used for Breakout Rider, applied to Contrarian
// Rotation (short_term_reversal) -- a weekly cross-sectional mean-reversion
// rotation (buy the 6 worst 5-day performers, hold until they drop out of
// that ranking) with NO trend filter and NO price-based stop-loss at all,
// per its own doc comment: "will also catch names in genuine, deeper
// trouble". Computes win/loss distribution, hold-day distribution, and
// MAE/MFE per trade to ground improvement hypotheses in real data. Delete
// after use; never commit.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"fmt"
	"math"
	"sort"
	"time"
)

const engineKey = "short_term_reversal"

type diag struct {
	t           backtest.Trade
	maePct      float64
	mfePct      float64
	realizedPct float64
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", engineKey).First(&strat).Error; err != nil {
		panic(err)
	}
	fmt.Printf("Loaded %q  capital=%.0f  config=%s\n\n", strat.Name, strat.MinCapital, strat.Config)

	result, err := backtest.Run(backtest.Config{
		EngineKey:          engineKey,
		Capital:            strat.MinCapital,
		StrategyConfigJSON: strat.Config,
	})
	if err != nil {
		panic(err)
	}
	trades := result.Aggregate.Trades
	a := result.Aggregate
	fmt.Printf("=== Baseline backtest ===\n")
	fmt.Printf("Period: %s to %s (%d bars)\n", a.Start.Format("2 Jan 2006"), a.End.Format("2 Jan 2006"), a.TradingDays)
	fmt.Printf("CAGR: %.2f%%  Sharpe: %.2f  MaxDD: %.2f%%  WinRate: %.2f%%  Trades: %d  AvgHold: %.1fd\n\n",
		a.CAGRPct, a.Sharpe, a.MaxDrawdownPct, a.WinRatePct, a.TotalTrades, a.AvgHoldDays)
	fmt.Printf("Total fills: %d\n\n", len(trades))

	candleCache := map[string][]marketdata.Candle{}
	getCandles := func(sym string) []marketdata.Candle {
		if c, ok := candleCache[sym]; ok {
			return c
		}
		bars, err := marketfeed.LoadBars(sym, "1day", 5000)
		if err != nil || len(bars) == 0 {
			candleCache[sym] = nil
			return nil
		}
		c := make([]marketdata.Candle, 0, len(bars))
		for _, b := range bars {
			c = append(c, marketdata.Candle{Ts: b.TS.UnixMilli(), Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume})
		}
		candleCache[sym] = c
		return c
	}
	between := func(all []marketdata.Candle, from, to time.Time) []marketdata.Candle {
		fromMs, toMs := from.UnixMilli(), to.UnixMilli()
		start := sort.Search(len(all), func(i int) bool { return all[i].Ts >= fromMs })
		end := sort.Search(len(all), func(i int) bool { return all[i].Ts > toMs })
		if start >= end {
			return nil
		}
		return all[start:end]
	}

	var diags []diag
	skipped := 0
	for _, t := range trades {
		if t.Side != "sell" {
			continue
		}
		all := getCandles(t.Symbol)
		if len(all) == 0 || t.EntryPrice <= 0 {
			skipped++
			continue
		}
		holdSlice := between(all, t.EntryDate, t.Date)
		minLow, maxHigh := math.Inf(1), math.Inf(-1)
		for _, c := range holdSlice {
			if c.Low < minLow {
				minLow = c.Low
			}
			if c.High > maxHigh {
				maxHigh = c.High
			}
		}
		if math.IsInf(minLow, 1) {
			skipped++
			continue
		}
		diags = append(diags, diag{
			t:           t,
			maePct:      (t.EntryPrice - minLow) / t.EntryPrice * 100,
			mfePct:      (maxHigh - t.EntryPrice) / t.EntryPrice * 100,
			realizedPct: (t.Price - t.EntryPrice) / t.EntryPrice * 100,
		})
	}
	fmt.Printf("Analyzed %d closed trades (%d skipped)\n\n", len(diags), skipped)

	wins, sumRealized, sumMAE, sumMFE, sumHold := 0, 0.0, 0.0, 0.0, 0
	var winGiveback, winCount, loseMAE, loseCount float64
	for _, d := range diags {
		sumRealized += d.realizedPct
		sumMAE += d.maePct
		sumMFE += d.mfePct
		sumHold += d.t.HoldDays
		if d.realizedPct > 0 {
			wins++
			winGiveback += d.mfePct - d.realizedPct
			winCount++
		} else {
			loseMAE += d.maePct
			loseCount++
		}
	}
	n := float64(len(diags))
	fmt.Println("=== Overall ===")
	fmt.Printf("win_rate=%.1f%%  avg_pnl=%.2f%%  avg_MAE=%.2f%%  avg_MFE=%.2f%%  avg_hold=%.1fd\n",
		float64(wins)/n*100, sumRealized/n, sumMAE/n, sumMFE/n, float64(sumHold)/n)
	if winCount > 0 {
		fmt.Printf("Winners (n=%.0f): avg gain given back before exit = %.2f pts\n", winCount, winGiveback/winCount)
	}
	if loseCount > 0 {
		fmt.Printf("Losers  (n=%.0f): avg max adverse excursion = %.2f%%\n", loseCount, loseMAE/loseCount)
	}

	// hold-day distribution
	holdBuckets := map[string]int{}
	for _, d := range diags {
		switch {
		case d.t.HoldDays <= 3:
			holdBuckets["0-3d"]++
		case d.t.HoldDays <= 7:
			holdBuckets["4-7d"]++
		case d.t.HoldDays <= 14:
			holdBuckets["8-14d"]++
		default:
			holdBuckets["15d+"]++
		}
	}
	fmt.Println("\n=== Hold-day distribution ===")
	for _, k := range []string{"0-3d", "4-7d", "8-14d", "15d+"} {
		fmt.Printf("%-6s %d\n", k, holdBuckets[k])
	}

	sortable := append([]diag{}, diags...)
	sort.Slice(sortable, func(i, j int) bool { return sortable[i].realizedPct < sortable[j].realizedPct })
	fmt.Println("\n=== 10 worst trades ===")
	for i := 0; i < 10 && i < len(sortable); i++ {
		d := sortable[i]
		fmt.Printf("%-12s %s  entry=%.2f exit=%.2f  pnl=%.1f%%  hold=%dd  MAE=%.1f%%\n",
			d.t.Symbol, d.t.Date.Format("2006-01-02"), d.t.EntryPrice, d.t.Price, d.realizedPct, d.t.HoldDays, d.maePct)
	}
	fmt.Println("\n=== 10 best trades ===")
	for i := len(sortable) - 1; i >= 0 && i >= len(sortable)-10; i-- {
		d := sortable[i]
		fmt.Printf("%-12s %s  entry=%.2f exit=%.2f  pnl=%.1f%%  hold=%dd  MFE=%.1f%%\n",
			d.t.Symbol, d.t.Date.Format("2006-01-02"), d.t.EntryPrice, d.t.Price, d.realizedPct, d.t.HoldDays, d.mfePct)
	}
}
