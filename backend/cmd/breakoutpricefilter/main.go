package main

// Temporary, not-committed research tool: tests a minimum-price entry
// filter on Breakout Rider. Several of BOTH the best and worst trades in
// cmd/breakoutdiag's output were sub-Rs50 micro-caps (AQYLON, COMPUSOFT,
// AAKASH, ARIHANT, BLUECOAST, BOHRAIND) -- classic thin/volatile penny-stock
// territory prone to both outsized wins and gap-risk disasters (AQYLON
// alone produced the single best AND single worst trade in the whole
// backtest). Whether excluding them nets out positive or negative isn't
// obvious from that alone -- worth testing empirically rather than assuming
// either direction. Exit rule and everything else stays byte-for-byte
// identical to the live strategy. Delete after use; never commit.

import (
	"encoding/json"
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
)

const keyPriceFilter = "donchian_breakout_pricefilter_temp"

func priceFilterVariant(ctx engine.StrategyContext) engine.StrategyResult {
	entryLen := ctx.Config.Int("entryChannel", 20)
	exitLen := ctx.Config.Int("exitChannel", 10)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 2.0)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.15)
	minPrice := ctx.Config.Float("minPrice", 0)

	var targets []engine.TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < entryLen+2 {
			continue
		}
		price := c[len(c)-1].Close
		atr := marketdata.ATR(c, 20)
		donchHigh := marketdata.DonchianHigh(c, entryLen)
		donchLow := marketdata.DonchianLow(c, exitLen)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			stopPrice := pos.AvgCost - atrStopMult*atr
			if price < donchLow || price < stopPrice {
				targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low (%.2f) or its %.1fxATR stop (%.2f)", s.Ticker, price, exitLen, donchLow, atrStopMult, stopPrice),
					TriggeredRule: "breakout_exit"})
			}
			continue
		}
		if atr <= 0 || price <= donchHigh {
			continue
		}
		if price < minPrice {
			continue // below the minimum-price filter -- skip
		}
		stopPrice := price - atrStopMult*atr
		targets = append(targets, engine.TargetPosition{Symbol: s.Ticker, TargetWeight: maxSingleWeight, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f)", s.Ticker, entryLen, price),
			TriggeredRule: "breakout_entry"})
	}
	return engine.StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

func main() {
	config.LoadConfig()
	database.Connect()
	database.ConnectMarketData()

	engine.StrategyRegistry[keyPriceFilter] = priceFilterVariant

	var strat models.Strategy
	if err := database.DB.Where("engine_key = ?", "donchian_breakout").First(&strat).Error; err != nil {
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
