package backtest

import (
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"math"
	"sort"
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
	for i := len(candles) - 1; i >= 0; i-- {
		close := candles[i].Close
		if close > 0 && !math.IsNaN(close) && !math.IsInf(close, 0) {
			return close
		}
	}
	return 0
}

// openOnDay returns the next bar's opening price only when that bar exists
// for the requested replay day. Signals are formed after a bar is complete,
// so using its close for a fill would give the strategy information that was
// not available when the order could have been submitted.
func openOnDay(candles []marketdata.Candle, day time.Time) float64 {
	bar, ok := candleOnDay(candles, day)
	if !ok || bar.Open <= 0 || math.IsNaN(bar.Open) || math.IsInf(bar.Open, 0) {
		return 0
	}
	return bar.Open
}

func candleOnDay(candles []marketdata.Candle, day time.Time) (marketdata.Candle, bool) {
	dayMs := day.UnixMilli()
	i := sort.Search(len(candles), func(i int) bool { return candles[i].Ts >= dayMs })
	if i == len(candles) || candles[i].Ts != dayMs {
		return marketdata.Candle{}, false
	}
	return candles[i], true
}

// canonicalizeTargets gives identical strategy decisions the same execution
// order on every run. Target order can otherwise inherit Go map iteration
// order from strategies that enumerate current positions; when cash is
// constrained, that changes which assets get filled first.
func canonicalizeTargets(targets []engine.TargetPosition) {
	floatBits := func(value float64) uint64 { return math.Float64bits(value) }
	sort.Slice(targets, func(i, j int) bool {
		a, b := targets[i], targets[j]
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		if floatBits(a.TargetWeight) != floatBits(b.TargetWeight) {
			return floatBits(a.TargetWeight) < floatBits(b.TargetWeight)
		}
		if (a.StopLossPrice == nil) != (b.StopLossPrice == nil) {
			return a.StopLossPrice == nil
		}
		if a.StopLossPrice != nil && floatBits(*a.StopLossPrice) != floatBits(*b.StopLossPrice) {
			return floatBits(*a.StopLossPrice) < floatBits(*b.StopLossPrice)
		}
		if a.TriggeredRule != b.TriggeredRule {
			return a.TriggeredRule < b.TriggeredRule
		}
		return a.Reason < b.Reason
	})
}

// stopFillPrice applies a conservative daily-bar stop-market assumption for
// long positions: a gap through the stop fills at the open; otherwise an
// intraday touch fills at the stop. Invalid OHLC bars cannot trigger a fill.
func stopFillPrice(bar marketdata.Candle, stop float64) (float64, bool) {
	values := []float64{bar.Open, bar.High, bar.Low, bar.Close, stop}
	for _, value := range values {
		if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, false
		}
	}
	if bar.Low > bar.Open || bar.Open > bar.High || bar.Low > bar.Close || bar.Close > bar.High {
		return 0, false
	}
	if bar.Open <= stop {
		return bar.Open, true
	}
	if bar.Low <= stop {
		return stop, true
	}
	return 0, false
}

// simulate runs one independent P&L period over days[startIdx:endIdx], using
// full-history signal generation at every step regardless of where this
// period starts -- a window starting on day 200 still sees days 1-200 of
// price history, it just only starts COUNTING P&L from day 200 (see Run's
// own doc comment on Windows).
//
// "As of this day" per-symbol candle slices used to be precomputed for
// EVERY day up front (one map per day, ~500 symbols each, up to ~3800 days)
// so the aggregate run and every window could all reuse identical history
// without recomputing cursors -- cheap in CPU (re-slicing shares the
// underlying array) but not in memory: holding all of them alive at once on
// a free-tier 512MB deployment was enough to OOM-kill the process partway
// through a canonical sweep (see backtest.Scheduler.sweep), silently
// dropping whatever strategies hadn't been reached yet. This walks its own
// cursor forward through fullCandles instead, holding only the current
// day's snapshot at a time -- a bit more repeated cursor-advancing work
// across the 4 calls Run makes (aggregate + 3 windows), but O(symbols) of
// live memory instead of O(days x symbols).
func simulate(
	stratFn engine.StrategyFunc,
	strategyCfg engine.StrategyConfig,
	universe []marketdata.Symbol,
	fullCandles map[string][]marketdata.Candle,
	days []time.Time,
	startIdx, endIdx int,
	capital float64,
	periodsPerYear float64,
	lotSizeOf func(symbol string, day time.Time) float64,
) PeriodResult {
	// floorLot is the identity for an equity run (lotSizeOf == nil), so
	// equity output is byte-identical to before this parameter existed. For a
	// futures run it floors a target quantity to a whole exchange lot.
	floorLot := func(q float64, symbol string, day time.Time) float64 {
		if lotSizeOf == nil {
			return q
		}
		ls := lotSizeOf(symbol, day)
		if ls < 1 {
			ls = 1
		}
		lots := math.Floor(q/ls + 1e-9)
		if lots <= 0 {
			return 0
		}
		return lots * ls
	}
	cash := capital
	positions := map[string]models.Position{}
	openedAt := map[string]time.Time{}
	stopPrices := map[string]float64{}
	var trades []Trade
	equityCurve := make([]float64, 0, endIdx-startIdx)

	// lastRebalanceAt mirrors engine.go/live.go's auto.LastRebalanceAt gate
	// (engine.go:850, live.go:389): a strategy that declares a non-zero
	// RebalanceIntervalMinutes (weekly/monthly/quarterly/annual -- anything
	// that isn't the event-driven RebalanceIntervalMinutes=0 strategies) is
	// only allowed to ACT on a fresh set of targets once that interval has
	// elapsed since it last actually traded, in both the live engine and
	// here. Before this, simulate() called stratFn every single day and
	// applied whatever it returned immediately regardless of this field --
	// silently re-ranking/re-rebalancing a WEEKLY strategy like Contrarian
	// Rotation (short_term_reversal) DAILY, ~7x its real turnover, which
	// alone was enough to turn a strategy with a genuinely positive
	// per-trade edge (65% win rate, +6.3% avg P&L) into a -35% CAGR / 98%
	// max-drawdown backtest result purely from paying the transaction cost
	// thousands of extra times. Zero value (time.Time{}) means "never
	// rebalanced yet" -- matches auto.LastRebalanceAt == nil, always due.
	var lastRebalanceAt time.Time
	var pendingTargets []engine.TargetPosition

	// cursor[symbol] is how many of that symbol's bars (from the start) are
	// "as of" the current day -- candles[symbol] == fullCandles[symbol][:cursor[symbol]],
	// and a symbol absent from candles has cursor 0 (no bars yet). Seeded via
	// binary search to just before startIdx rather than walking from day 0:
	// a window partway through history still needs every earlier bar for
	// signal generation, it just doesn't need to walk there one day at a
	// time to get it.
	cursor := make(map[string]int, len(fullCandles))
	candles := make(map[string][]marketdata.Candle, len(fullCandles))
	if startIdx > 0 {
		beforeMs := days[startIdx-1].UnixMilli()
		for symbol, cs := range fullCandles {
			c := sort.Search(len(cs), func(i int) bool { return cs[i].Ts > beforeMs })
			if c > 0 {
				cursor[symbol] = c
				candles[symbol] = cs[:c]
			}
		}
	}

	for i := startIdx; i < endIdx; i++ {
		day := days[i]
		dayMs := day.UnixMilli()
		for symbol, cs := range fullCandles {
			c := cursor[symbol]
			for c < len(cs) && cs[c].Ts <= dayMs {
				c++
			}
			if c != cursor[symbol] {
				cursor[symbol] = c
				candles[symbol] = cs[:c]
			}
		}

		// Apply only targets formed after the prior completed bar. The current
		// day's open is the earliest executable price represented by this bar.
		// A missing/invalid bar consumes no order and cannot create a fill.
		actedThisTick := false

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
		for _, target := range pendingTargets {
			price := openOnDay(fullCandles[target.Symbol], day)
			if price <= 0 {
				continue
			}
			if target.StopLossPrice != nil && *target.StopLossPrice > 0 && !math.IsNaN(*target.StopLossPrice) && !math.IsInf(*target.StopLossPrice, 0) {
				stopPrices[target.Symbol] = *target.StopLossPrice
			}
			targetQty := floorLot((target.TargetWeight*capital)/price, target.Symbol, day)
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
			entryDate := time.Time{}
			if opened, ok := openedAt[target.Symbol]; ok {
				holdDays = int(day.Sub(opened).Hours() / 24)
				entryDate = opened
			}

			remaining := current.Qty - qtySold
			if remaining <= 1e-6 {
				delete(positions, target.Symbol)
				delete(openedAt, target.Symbol)
				delete(stopPrices, target.Symbol)
			} else {
				positions[target.Symbol] = models.Position{Symbol: target.Symbol, Qty: remaining, AvgCost: current.AvgCost}
			}
			trades = append(trades, Trade{
				Symbol: target.Symbol, Side: "sell", Qty: qtySold, Price: price, Date: day,
				PnL: pnl, HoldDays: holdDays,
				EntryDate: entryDate, EntryPrice: current.AvgCost,
			})
			actedThisTick = true
		}

		for _, target := range pendingTargets {
			price := openOnDay(fullCandles[target.Symbol], day)
			if price <= 0 {
				continue
			}
			targetQty := floorLot((target.TargetWeight*capital)/price, target.Symbol, day)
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
				if lotSizeOf != nil {
					// Keep a cash-constrained futures buy on a whole-lot
					// boundary; if it can't afford a single lot, skip.
					delta = floorLot(current.Qty+delta, target.Symbol, day) - current.Qty
					if delta <= 0 {
						continue
					}
				}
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
			actedThisTick = true
		}

		// Evaluate active long-position stops against the full daily OHLC bar.
		// A stop uses the opening price after a gap, otherwise the stop level
		// when the low touches it. Process symbols in a stable order so trade
		// output is reproducible across runs.
		stoppedSymbols := make([]string, 0, len(stopPrices))
		for symbol := range stopPrices {
			if positions[symbol].Qty > 0 {
				stoppedSymbols = append(stoppedSymbols, symbol)
			}
		}
		sort.Strings(stoppedSymbols)
		for _, symbol := range stoppedSymbols {
			bar, ok := candleOnDay(fullCandles[symbol], day)
			if !ok {
				continue
			}
			fillPrice, triggered := stopFillPrice(bar, stopPrices[symbol])
			if !triggered {
				continue
			}
			current := positions[symbol]
			qtySold := current.Qty
			proceeds := qtySold * fillPrice
			cost := proceeds * transactionCostBps / 10000
			pnl := (fillPrice-current.AvgCost)*qtySold - cost
			cash += proceeds - cost
			holdDays := 0
			entryDate := time.Time{}
			if opened, exists := openedAt[symbol]; exists {
				holdDays = int(day.Sub(opened).Hours() / 24)
				entryDate = opened
			}
			trades = append(trades, Trade{
				Symbol: symbol, Side: "sell", Qty: qtySold, Price: fillPrice, Date: day,
				PnL: pnl, HoldDays: holdDays, EntryDate: entryDate, EntryPrice: current.AvgCost,
			})
			delete(positions, symbol)
			delete(openedAt, symbol)
			delete(stopPrices, symbol)
			actedThisTick = true
		}

		if actedThisTick {
			lastRebalanceAt = day
		}
		pendingTargets = nil

		// Decide after the current bar is complete. Any new target is queued
		// for the next bar; it cannot fill at information from this close.
		ctx := engine.StrategyContext{
			Universe:         universe,
			Candles:          candles,
			CurrentPositions: positions,
			Config:           strategyCfg,
			Capital:          capital,
			Now:              day,
		}
		res := stratFn(ctx)
		targets := append([]engine.TargetPosition(nil), res.Targets...)
		canonicalizeTargets(targets)
		if res.RebalanceIntervalMinutes <= 0 || lastRebalanceAt.IsZero() ||
			day.Sub(lastRebalanceAt) >= time.Duration(res.RebalanceIntervalMinutes)*time.Minute {
			pendingTargets = targets
		}

		equity := cash
		for symbol, pos := range positions {
			mark := lastClose(candles[symbol])
			if mark <= 0 {
				mark = pos.AvgCost
			}
			equity += pos.Qty * mark
		}
		equityCurve = append(equityCurve, equity)
	}

	return summarize(days[startIdx], days[endIdx-1], capital, equityCurve, trades, periodsPerYear)
}

func summarize(start, end time.Time, startingEquity float64, equity []float64, trades []Trade, periodsPerYear float64) PeriodResult {
	r := PeriodResult{
		Start: start, End: end, StartingEquity: startingEquity, TradingDays: len(equity), Trades: trades,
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
		annualizedReturn := mean * periodsPerYear
		annualizedStdDev := stddev * math.Sqrt(periodsPerYear)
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
	// TotalTrades counts completed round trips (closing sells) -- the same
	// set WinRatePct and AvgHoldDays are computed over. It used to be
	// len(trades), every individual fill (opening buys AND closing sells),
	// so it could read e.g. "Trades: 16" next to "Win rate: 62.5%" for what
	// was actually 8 round trips with 5 winners -- two numbers in the same
	// table row describing different, mismatched trade sets. Found
	// 2026-09-21.
	r.TotalTrades = closed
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
