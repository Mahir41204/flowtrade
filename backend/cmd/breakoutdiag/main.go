package main

// Temporary, not-committed diagnostic tool: pulls the ACTUAL trade-by-trade
// history from a real Breakout Rider (donchian_breakout) backtest and
// computes, per closed trade: which exit condition fired (the 10-day
// Donchian low or the 2xATR stop), max adverse excursion (how far price
// moved against the position before it was stopped out), and max favorable
// excursion (how much unrealized profit winners gave back before exiting).
// Grounds strategy-improvement hypotheses in real trade data instead of
// guessing at parameter changes. Delete after use; never commit.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"fmt"
	"math"
	"sort"
	"time"
)

type diag struct {
	t           backtest.Trade
	exitRule    string
	maePct      float64 // max drop below entry during the hold
	mfePct      float64 // max rise above entry during the hold
	realizedPct float64
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "donchian_breakout").First(&strat).Error; err != nil {
		panic(err)
	}
	cfg := engine.ParseStrategyConfig(strat.Config)
	entryLen := cfg.Int("entryChannel", 20)
	exitLen := cfg.Int("exitChannel", 10)
	atrMult := cfg.Float("atrStopMultiple", 2.0)
	_ = entryLen

	result, err := backtest.Run(backtest.Config{
		EngineKey:          "donchian_breakout",
		Capital:            strat.MinCapital,
		StrategyConfigJSON: strat.Config,
	})
	if err != nil {
		panic(err)
	}
	trades := result.Aggregate.Trades
	fmt.Printf("Total fills: %d over %s to %s\n\n", len(trades),
		result.Aggregate.Start.Format("2 Jan 2006"), result.Aggregate.End.Format("2 Jan 2006"))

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

	upTo := func(all []marketdata.Candle, when time.Time) []marketdata.Candle {
		target := when.UnixMilli()
		idx := sort.Search(len(all), func(i int) bool { return all[i].Ts >= target })
		if idx < len(all) && all[idx].Ts == target {
			return all[:idx+1]
		}
		return all[:idx]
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
		if len(all) == 0 {
			skipped++
			continue
		}
		exitSlice := upTo(all, t.Date)
		if len(exitSlice) == 0 {
			skipped++
			continue
		}
		donchLow := marketdata.DonchianLow(exitSlice, exitLen)
		atr := marketdata.ATR(exitSlice, 20)
		stopPrice := t.EntryPrice - atrMult*atr

		rule := "unknown"
		switch {
		case t.Price <= donchLow+1e-6:
			rule = "donchian_low"
		case t.Price <= stopPrice+1e-6:
			rule = "atr_stop"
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
		if math.IsInf(minLow, 1) || t.EntryPrice <= 0 {
			skipped++
			continue
		}

		d := diag{
			t:           t,
			exitRule:    rule,
			maePct:      (t.EntryPrice - minLow) / t.EntryPrice * 100,
			mfePct:      (maxHigh - t.EntryPrice) / t.EntryPrice * 100,
			realizedPct: (t.Price - t.EntryPrice) / t.EntryPrice * 100,
		}
		diags = append(diags, d)
	}

	fmt.Printf("Analyzed %d closed trades (%d skipped: missing/misaligned candle data)\n\n", len(diags), skipped)

	// --- exit-rule breakdown ---
	byRule := map[string][]diag{}
	for _, d := range diags {
		byRule[d.exitRule] = append(byRule[d.exitRule], d)
	}
	fmt.Println("=== Exit rule attribution ===")
	for _, rule := range []string{"donchian_low", "atr_stop", "unknown"} {
		ds := byRule[rule]
		if len(ds) == 0 {
			continue
		}
		wins, sumRealized, sumMAE, sumMFE, sumHold := 0, 0.0, 0.0, 0.0, 0
		for _, d := range ds {
			if d.realizedPct > 0 {
				wins++
			}
			sumRealized += d.realizedPct
			sumMAE += d.maePct
			sumMFE += d.mfePct
			sumHold += d.t.HoldDays
		}
		n := float64(len(ds))
		fmt.Printf("%-14s  n=%-5d  win_rate=%.1f%%  avg_pnl=%.2f%%  avg_MAE=%.2f%%  avg_MFE=%.2f%%  avg_hold=%.1fd\n",
			rule, len(ds), float64(wins)/n*100, sumRealized/n, sumMAE/n, sumMFE/n, float64(sumHold)/n)
	}

	// --- winners vs losers: how much of the peak gain was given back ---
	var winGiveback, winCount, loseMAE, loseCount float64
	for _, d := range diags {
		if d.realizedPct > 0 {
			winGiveback += d.mfePct - d.realizedPct
			winCount++
		} else {
			loseMAE += d.maePct
			loseCount++
		}
	}
	fmt.Println("\n=== Winner give-back / loser adverse excursion ===")
	if winCount > 0 {
		fmt.Printf("Winners (n=%.0f): avg gain given back before exit = %.2f pts (MFE minus realized)\n", winCount, winGiveback/winCount)
	}
	if loseCount > 0 {
		fmt.Printf("Losers  (n=%.0f): avg max adverse excursion before stop = %.2f%%\n", loseCount, loseMAE/loseCount)
	}

	// --- worst and best 10 ---
	sortable := append([]diag{}, diags...)
	sort.Slice(sortable, func(i, j int) bool { return sortable[i].realizedPct < sortable[j].realizedPct })
	fmt.Println("\n=== 10 worst trades ===")
	for i := 0; i < 10 && i < len(sortable); i++ {
		d := sortable[i]
		fmt.Printf("%-12s %s  entry=%.2f exit=%.2f  pnl=%.1f%%  hold=%dd  rule=%s  MAE=%.1f%%\n",
			d.t.Symbol, d.t.Date.Format("2006-01-02"), d.t.EntryPrice, d.t.Price, d.realizedPct, d.t.HoldDays, d.exitRule, d.maePct)
	}
	fmt.Println("\n=== 10 best trades ===")
	for i := len(sortable) - 1; i >= 0 && i >= len(sortable)-10; i-- {
		d := sortable[i]
		fmt.Printf("%-12s %s  entry=%.2f exit=%.2f  pnl=%.1f%%  hold=%dd  rule=%s  MFE=%.1f%% given_back=%.1fpts\n",
			d.t.Symbol, d.t.Date.Format("2006-01-02"), d.t.EntryPrice, d.t.Price, d.realizedPct, d.t.HoldDays, d.exitRule, d.mfePct, d.mfePct-d.realizedPct)
	}
}
