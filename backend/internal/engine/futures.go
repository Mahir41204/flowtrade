package engine

import (
	"fmt"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"

	"go.uber.org/zap"
)

// -----------------------------------------------------------------------------
// SINGLE-STOCK FUTURES -- engine-side support for InstrumentType == "futures"
// automations (paper only in this stage).
// -----------------------------------------------------------------------------
// A futures automation ranks over marketdata.FUTSymbols (the continuous
// "-FUT" series marketfeed builds from NSE's end-of-day F&O bhavcopy), sizes in
// whole exchange lots (handled inside risk.Validate via marketdata.LotSizeFor),
// and prices positions at full contract value (Qty is in units, so the ledger
// arithmetic is unchanged). It shares the same paper Portfolio as the user's
// equity automations -- a blended book -- so the tick's price lookup has to
// resolve both.

// futuresMaxBarAge bounds how stale a "-FUT" contract's last stored settlement
// bar may be and still size an order. NSE's F&O bhavcopy is published ~19:00
// IST, so a bar is never same-day fresh during a session -- barIsFresh's
// "dated today" rule can't apply. 4 calendar days covers a normal weekend plus
// one missed publish.
const futuresMaxBarAge = 4 * 24 * time.Hour

// buildFuturesUniverseCandles batch-loads the continuous "-FUT" daily series
// for the whole catalog once per tick, shared across every futures automation.
// Mirrors buildUniverseCandles but with no asset sleeves, no reference series,
// and NO synthetic fallback -- a fabricated futures price is worse than an
// abstention (same reasoning as the stock path).
func buildFuturesUniverseCandles() map[string][]marketdata.Candle {
	tickers := marketdata.FuturesTickers()
	out := make(map[string][]marketdata.Candle, len(tickers))
	if len(tickers) == 0 {
		return out
	}
	barsBySymbol, err := marketfeed.LoadBarsForSymbols(tickers, dailyBarInterval, 400)
	if err != nil {
		zap.L().Warn("engine: failed to batch-load stored bars for the futures universe", zap.Error(err))
	}
	var thin int
	for _, t := range tickers {
		bars := barsBySymbol[t]
		if len(bars) < minCandlesForSignal {
			thin++
		}
		out[t] = candlesFromBars(bars)
	}
	if thin > 0 {
		zap.L().Debug("engine: futures symbols with thin history this tick",
			zap.Int("thin", thin), zap.Int("universe", len(tickers)))
	}
	return out
}

// checkFuturesDataGate is checkDataGate for the futures universe: close a
// futures automation's evaluation this tick if fewer than half of FUTSymbols
// have usable history whose newest bar is within futuresMaxBarAge. Independent
// of the equity checkDataGate (which stays hard-coded to marketdata.NSESymbols).
func checkFuturesDataGate(fut map[string][]marketdata.Candle, now time.Time) (ok bool, reason string) {
	total := len(marketdata.FUTSymbols)
	if total == 0 {
		return false, "no single-stock futures are catalogued"
	}
	usable, fresh := 0, 0
	for _, sym := range marketdata.FUTSymbols {
		candles := fut[sym.Ticker]
		if len(candles) < minCandlesForSignal {
			continue
		}
		usable++
		newest := time.UnixMilli(candles[len(candles)-1].Ts).UTC()
		if now.Sub(newest) <= futuresMaxBarAge {
			fresh++
		}
	}
	if usable*2 < total {
		return false, fmt.Sprintf(
			"only %d of %d futures have at least %d daily bars -- run `cmd/futsync -full` or wait for the bhavcopy scheduler",
			usable, total, minCandlesForSignal)
	}
	if fresh*2 < total {
		return false, fmt.Sprintf(
			"only %d of %d futures have a settlement bar within the last %s -- treating this as a stalled bhavcopy feed",
			fresh, total, futuresMaxBarAge)
	}
	return true, ""
}

// futuresPriceOf builds a symbol->price lookup over the futures candle map for
// the ledger's mark-to-market. Unlike priceLookup it has no synthetic-key set:
// every "-FUT" price is either a real stored settlement close or 0 ("hold at
// cost"), never a random walk.
func futuresPriceOf(fut map[string][]marketdata.Candle) func(string) float64 {
	return func(symbol string) float64 {
		cs := fut[symbol]
		if len(cs) == 0 {
			return 0
		}
		return cs[len(cs)-1].Close
	}
}

// combinePriceOf returns a lookup that tries the equity price first and falls
// back to the futures price -- the blended paper Portfolio can hold both, and
// ledger.Revalue / ledger.ApplyFill need to value every row.
func combinePriceOf(equity, futures func(string) float64) func(string) float64 {
	if futures == nil {
		return equity
	}
	return func(symbol string) float64 {
		if v := equity(symbol); v > 0 {
			return v
		}
		return futures(symbol)
	}
}
