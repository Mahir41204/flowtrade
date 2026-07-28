package backtest

import (
	"math"
	"ruleforge/internal/engine"
	"ruleforge/internal/marketdata"
	"ruleforge/internal/models"
	"time"
)

// minNotional skips a rebalance too small to matter (float rounding noise
// in TargetWeight producing a delta worth a few rupees) -- mirrors
// risk.reduceEpsilonFraction's purpose in the live engine, simplified since
// there's no risk pipeline here to host the real constant.
const minNotional = 1.0

// tradingDaysPerYear annualizes daily statistics.
const tradingDaysPerYear = 252.0

// riskFreeAnnualRate is the hurdle Sharpe measures excess return against,
// as a fraction. Sourced from engine.DefaultRiskFreeAnnualPct so the
// backtest's assumption and the live strategies' assumption cannot diverge,
// and reported to the user in Result.Assumptions.
const riskFreeAnnualRate = engine.DefaultRiskFreeAnnualPct / 100.0

func lastClose(candles []marketdata.Candle) float64 {
	if n := len(candles); n > 0 {
		return candles[n-1].Close
	}
	return 0
}

// simulate runs one independent P&L period over days[startIdx:endIdx],
// using dayCandles for full-history signal generation at every step (see
// backtest.go's snapshotPerDay) regardless of where this period starts.
func simulate(
	stratFn engine.StrategyFunc,
	strategyCfg engine.StrategyConfig,
	universe []marketdata.Symbol,
	dayCandles []map[string][]marketdata.Candle,
	days []time.Time,
	startIdx, endIdx int,
	capital float64,
) PeriodResult {
	cash := capital
	positions := map[string]models.Position{}
	openedAt := map[string]time.Time{}
	var trades []Trade
	equityCurve := make([]float64, 0, endIdx-startIdx)

	for i := startIdx; i < endIdx; i++ {
		day := days[i]
		candles := dayCandles[i]

		ctx := engine.StrategyContext{
			Universe:         universe,
			Candles:          candles,
			CurrentPositions: positions,
			Config:           strategyCfg,
			Capital:          capital,
			Now:              day,
		}
		res := stratFn(ctx)

		// Sells before buys, in two passes over the SAME tick's targets --
		// not just cleaner, but required for correctness. A strategy that
		// switches its entire allocation from one symbol to another in one
		// tick (e.g. TrendFollowing200SMA/DualMomentumGEM's cash<->equity
		// switch) emits both a sell and a buy in the same res.Targets; if
		// the buy happened to come first in that slice, it would try to
		// spend cash the sell hasn't freed up yet, get capped by the
		// affordability check below to whatever scraps were left over
		// (often near-zero, silently dropped by minNotional), and only
		// catch up a day late -- or never, if the regime kept flipping
		// before it could. Processing every sell in the tick first means
		// the freed cash is always there for that same tick's buys.
		for _, target := range res.Targets {
			price := lastClose(candles[target.Symbol])
			if price <= 0 {
				continue
			}
			targetQty := (target.TargetWeight * capital) / price
			current := positions[target.Symbol]
			delta := targetQty - current.Qty
			if delta >= 0 || math.Abs(delta*price) < minNotional {
				continue
			}

			qtySold := -delta
			proceeds := qtySold * price
			cost := proceeds * transactionCostBps / 10000
			pnl := (price-current.AvgCost)*qtySold - cost
			cash += proceeds - cost

			holdDays := 0
			if opened, ok := openedAt[target.Symbol]; ok {
				holdDays = int(day.Sub(opened).Hours() / 24)
			}

			remaining := current.Qty - qtySold
			if remaining <= 1e-6 {
				delete(positions, target.Symbol)
				delete(openedAt, target.Symbol)
			} else {
				positions[target.Symbol] = models.Position{Symbol: target.Symbol, Qty: remaining, AvgCost: current.AvgCost}
			}
			trades = append(trades, Trade{
				Symbol: target.Symbol, Side: "sell", Qty: qtySold, Price: price, Date: day,
				PnL: pnl, HoldDays: holdDays,
			})
		}

		for _, target := range res.Targets {
			price := lastClose(candles[target.Symbol])
			if price <= 0 {
				continue
			}
			targetQty := (target.TargetWeight * capital) / price
			current := positions[target.Symbol]
			delta := targetQty - current.Qty
			if delta <= 0 || math.Abs(delta*price) < minNotional {
				continue
			}

			notional := delta * price
			cost := notional * transactionCostBps / 10000
			if notional+cost > cash {
				// Scale down to whatever cash actually covers, rather than
				// refusing the rebalance outright. Without this, a strategy
				// that targets exactly 100% of capital in one symbol can
				// never buy anything at all: its first attempt already asks
				// for slightly MORE than the available cash once the
				// transaction cost is added on top, cash never moves
				// because nothing fills, and every later attempt hits the
				// identical shortfall forever. A real broker fills "buy
				// with all available cash" for slightly less than the
				// naive 100% target, not zero.
				affordableNotional := cash / (1 + transactionCostBps/10000)
				if affordableNotional < minNotional {
					continue // truly can't afford even a minimal position
				}
				delta = affordableNotional / price
				notional = delta * price
				cost = notional * transactionCostBps / 10000
			}
			cash -= notional + cost

			newQty := current.Qty + delta
			newAvg := current.AvgCost
			if newQty > 0 {
				newAvg = (current.Qty*current.AvgCost + delta*price) / newQty
			}
			positions[target.Symbol] = models.Position{Symbol: target.Symbol, Qty: newQty, AvgCost: newAvg}
			if current.Qty <= 0 {
				openedAt[target.Symbol] = day
			}
			trades = append(trades, Trade{Symbol: target.Symbol, Side: "buy", Qty: delta, Price: price, Date: day})
		}

		equity := cash
		for symbol, pos := range positions {
			equity += pos.Qty * lastClose(candles[symbol])
		}
		equityCurve = append(equityCurve, equity)
	}

	return summarize(days[startIdx], days[endIdx-1], capital, equityCurve, trades)
}

func summarize(start, end time.Time, startingEquity float64, equity []float64, trades []Trade) PeriodResult {
	r := PeriodResult{
		Start: start, End: end, StartingEquity: startingEquity, TradingDays: len(equity),
	}
	if len(equity) == 0 {
		r.EndingEquity = startingEquity
		return r
	}
	r.EndingEquity = equity[len(equity)-1]

	years := end.Sub(start).Hours() / 24 / 365.25
	if years > 0 && r.EndingEquity > 0 && startingEquity > 0 {
		r.CAGRPct = (math.Pow(r.EndingEquity/startingEquity, 1/years) - 1) * 100
	}

	returns := make([]float64, 0, len(equity))
	prev := startingEquity
	for _, e := range equity {
		if prev > 0 {
			returns = append(returns, e/prev-1)
		}
		prev = e
	}
	// Sharpe is EXCESS return per unit of volatility -- return above the
	// risk-free rate, not raw return. This omitted the risk-free term
	// entirely, which in a market whose short rate is ~6.5% inflates every
	// reported Sharpe by roughly (6.5 / annualized volatility): for a
	// strategy running at 15% vol that is +0.43 of pure arithmetic, on a
	// number the marketplace displays as evidence of strategy quality.
	if mean, stddev := meanStddev(returns); stddev > 0 {
		annualizedReturn := mean * tradingDaysPerYear
		annualizedStdDev := stddev * math.Sqrt(tradingDaysPerYear)
		r.Sharpe = (annualizedReturn - riskFreeAnnualRate) / annualizedStdDev
	}

	peak := startingEquity
	maxDD := 0.0
	for _, e := range equity {
		if e > peak {
			peak = e
		}
		if peak > 0 {
			if dd := (peak - e) / peak * 100; dd > maxDD {
				maxDD = dd
			}
		}
	}
	r.MaxDrawdownPct = maxDD

	var closed, wins int
	var holdDaysSum int
	for _, t := range trades {
		if t.Side != "sell" {
			continue
		}
		closed++
		holdDaysSum += t.HoldDays
		if t.PnL > 0 {
			wins++
		}
	}
	r.TotalTrades = len(trades)
	if closed > 0 {
		r.WinRatePct = float64(wins) / float64(closed) * 100
		r.AvgHoldDays = float64(holdDaysSum) / float64(closed)
	}

	return r
}

func meanStddev(xs []float64) (mean, stddev float64) {
	if len(xs) == 0 {
		return 0, 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	mean = sum / float64(len(xs))

	variance := 0.0
	for _, x := range xs {
		variance += (x - mean) * (x - mean)
	}
	variance /= float64(len(xs))
	return mean, math.Sqrt(variance)
}
