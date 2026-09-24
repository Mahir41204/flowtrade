package handlers

import (
	"flowtrade/internal/featureflags"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/risk"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type MarketHandler struct{}

// futuresVisibleTo reports whether this caller may see single-stock-futures
// series (quotes/charts). Admins always can; everyone else only once the
// FlagSingleStockFutures feature flag is flipped on. Trading is gated
// separately and harder -- this is read-only price data.
func futuresVisibleTo(c *gin.Context) bool {
	if role, _ := c.Get("role"); role == "admin" {
		return true
	}
	return featureflags.Enabled(featureflags.FlagSingleStockFutures)
}

// validSymbols also accepts an asset-class Key (e.g. "GILT") alongside
// ordinary NSESymbols tickers -- a held position in one of these is real and
// this app's own users can legitimately ask to see its price/chart, even
// though (unlike GOLDBEES/SILVERBEES) it isn't independently watchlistable
// or searchable (GetSymbols/marketApi.symbols still lists NSESymbols only).
//
// allowFutures additionally admits a catalogued "-FUT" ticker -- gated so a
// non-admin can't chart a futures series before the feature ships.
func validSymbols(raw []string, allowFutures bool) ([]string, []string) {
	var valid, invalid []string
	for _, s := range raw {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		switch {
		case marketdata.IsFuturesSymbol(s):
			if allowFutures {
				valid = append(valid, s)
			} else {
				invalid = append(invalid, s)
			}
		default:
			if _, ok := marketdata.SymbolMap[s]; ok || marketdata.IsAssetKey(s) {
				valid = append(valid, s)
			} else {
				invalid = append(invalid, s)
			}
		}
	}
	return valid, invalid
}

// GetSymbols handles GET /api/market/symbols -- static metadata (ticker,
// display name, sector) for the tracked NSE universe (NIFTY 50 + the Gold
// ETF, see marketdata.NSESymbols). No upstream call
// and no quote/price data on purpose: this is for UI lookups that need a
// name or sector without pulling a live price (sector allocation charts,
// watchlist/search labels), so it stays cheap and doesn't imply freshness it
// doesn't have.
func (h *MarketHandler) GetSymbols(c *gin.Context) {
	out := make([]gin.H, 0, len(marketdata.NSESymbols))
	for _, s := range marketdata.NSESymbols {
		out = append(out, gin.H{"ticker": s.Ticker, "name": s.Name, "sector": s.Sector})
	}
	c.JSON(http.StatusOK, out)
}

// GetFuturesSymbols handles GET /api/market/futures-symbols -- the catalog of
// tradeable NSE single-stock futures (continuous "-FUT" tickers), each with
// its lot size and underlying. Gated behind FlagSingleStockFutures (admin
// bypasses) so the picker stays hidden until the feature ships.
func (h *MarketHandler) GetFuturesSymbols(c *gin.Context) {
	if requirePhase2Gate(c, featureflags.FlagSingleStockFutures) {
		return
	}
	out := make([]gin.H, 0, len(marketdata.FUTSymbols))
	for _, s := range marketdata.FUTSymbols {
		ct := marketdata.FUTContractMap[s.Ticker]
		out = append(out, gin.H{
			"ticker":     s.Ticker,
			"name":       s.Name,
			"sector":     s.Sector,
			"underlying": ct.Underlying,
			"lot_size":   ct.LotSize,
		})
	}
	c.JSON(http.StatusOK, out)
}

// futuresQuoteFromStore builds a Quote for a catalogued "-FUT" ticker from its
// own continuous series in market_bars -- the same real data
// engine.futuresPriceOf trades against and GetCandles already charts.
// livemarket.Svc has no path to this at all: its live provider doesn't quote
// NSE F&O, and synthesizeQuote's fallback seeds a random walk from
// marketdata.SymbolMap, which deliberately excludes every "-FUT" key (see
// CLAUDE.md's "Reference series are inputs, never holdings" / futures
// exclusion rule) -- so every futures quote came back all-zero,
// "source":"synthetic", regardless of how much real data was on file. Found
// 2026-09-24 via a paper-trading futures position stuck at ₹0 value.
//
// Futures data is EOD-only by design (NSE bhavcopy publishes once a day, see
// marketfeed.SyncFuturesDay) so this reports "eod" rather than "live" --
// real, but not intraday-fresh, and the frontend labels it accordingly.
func futuresQuoteFromStore(ticker string) (livemarket.Quote, bool) {
	bars, err := marketfeed.LoadBars(ticker, "1day", 2)
	if err != nil || len(bars) == 0 {
		return livemarket.Quote{}, false
	}
	latest := bars[len(bars)-1]
	prevClose := latest.Close
	if len(bars) > 1 {
		prevClose = bars[0].Close
	}
	change := latest.Close - prevClose
	changePct := 0.0
	if prevClose > 0 {
		changePct = change / prevClose * 100
	}
	return livemarket.Quote{
		Symbol:        ticker,
		Price:         latest.Close,
		Change:        change,
		ChangePercent: changePct,
		Open:          latest.Open,
		High:          latest.High,
		Low:           latest.Low,
		PreviousClose: prevClose,
		Volume:        latest.Volume,
		Timestamp:     latest.TS,
		Source:        "eod",
	}, true
}

// GetQuote handles GET /api/market/quote?symbol=RELIANCE
func (h *MarketHandler) GetQuote(c *gin.Context) {
	symbol := c.Query("symbol")
	valid, invalid := validSymbols([]string{symbol}, futuresVisibleTo(c))
	if len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol", "symbol": invalid})
		return
	}

	// Futures never reach livemarket.Svc -- see futuresQuoteFromStore.
	if marketdata.IsFuturesSymbol(valid[0]) {
		if quote, ok := futuresQuoteFromStore(valid[0]); ok {
			c.JSON(http.StatusOK, quote)
			return
		}
		c.JSON(http.StatusOK, livemarket.Quote{Symbol: valid[0], Source: "synthetic"})
		return
	}

	// livemarket.Svc only knows real tickers -- resolve an asset-class Key to
	// its FeedSymbol before asking (see marketdata.ResolveFeedSymbol), then
	// present the result back under the Key the caller actually asked for.
	feedSymbol := marketdata.ResolveFeedSymbol(valid[0])
	quotes, err := livemarket.Svc.Quotes(c.Request.Context(), []string{feedSymbol})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch quote"})
		return
	}
	quote := quotes[feedSymbol]
	quote.Symbol = valid[0]
	c.JSON(http.StatusOK, quote)
}

// GetQuotes handles GET /api/market/quotes?symbols=RELIANCE,TCS,INFY
func (h *MarketHandler) GetQuotes(c *gin.Context) {
	raw := strings.Split(c.Query("symbols"), ",")
	valid, invalid := validSymbols(raw, futuresVisibleTo(c))
	if len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no valid symbols given", "invalid": invalid})
		return
	}
	if len(valid) > 30 {
		valid = valid[:30]
	}

	// Futures are priced from their own stored series, never livemarket.Svc
	// (see futuresQuoteFromStore); everything else batches through the feed
	// as before. Splitting here keeps one bad/missing futures symbol from
	// affecting the Svc.Quotes batch call for the rest.
	var equitySymbols []string
	quotes := make(map[string]livemarket.Quote, len(valid))
	for _, s := range valid {
		if !marketdata.IsFuturesSymbol(s) {
			equitySymbols = append(equitySymbols, s)
			continue
		}
		if quote, ok := futuresQuoteFromStore(s); ok {
			quotes[s] = quote
		} else {
			quotes[s] = livemarket.Quote{Symbol: s, Source: "synthetic"}
		}
	}

	if len(equitySymbols) > 0 {
		// Same FeedSymbol resolution as GetQuote above, batched: ask upstream
		// by real ticker, key the response back by the symbol each caller
		// asked for.
		feedSymbols := make([]string, len(equitySymbols))
		for i, s := range equitySymbols {
			feedSymbols[i] = marketdata.ResolveFeedSymbol(s)
		}
		fetched, err := livemarket.Svc.Quotes(c.Request.Context(), feedSymbols)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch quotes"})
			return
		}
		for i, s := range equitySymbols {
			q := fetched[feedSymbols[i]]
			q.Symbol = s
			quotes[s] = q
		}
	}
	c.JSON(http.StatusOK, quotes)
}

// intradayIntervals are fetched live/stored per-bar as-is -- Yahoo serves
// these directly, and their history is inherently capped by what Yahoo
// retains for that granularity (see yahoo.go's yahooInterval).
var intradayIntervals = map[string]bool{
	"1min": true, "5min": true, "15min": true, "30min": true, "1h": true,
}

// resampledIntervals are derived from stored daily bars (see
// marketfeed.ResampleDaily) rather than fetched from Yahoo directly -- once
// DeepBackfill has a symbol's full daily history, every one of these is
// just a different grouping of the same rows, computed on the fly rather
// than fetched and stored separately per granularity.
var resampledIntervals = map[string]bool{
	"1week": true, "1month": true, "3month": true, "6month": true, "1year": true,
}

// maxOutputSize caps how many bars a single request can ask for --
// generous for daily-and-above (DeepBackfill can mean decades of daily
// bars for an old listing), tighter for intraday where Yahoo's own
// retention already bounds it far below this anyway.
func maxOutputSize(interval string) int {
	if intradayIntervals[interval] {
		return 500
	}
	return 10000
}

// GetCandles handles GET /api/market/candles?symbol=RELIANCE&interval=1min&outputsize=30
//
// interval is one of: 1min, 5min, 15min, 30min, 1h, 1day, 1week, 1month,
// 3month, 6month, 1year, all. The last six are candle GRANULARITIES (one
// bar per week/month/quarter/half-year/year), not lookback windows --
// matching how a real charting platform's timeframe selector works, e.g. a
// "1M" chart shows decades of history compactly as one candle per month.
// "all" means every stored daily bar, uncapped.
func (h *MarketHandler) GetCandles(c *gin.Context) {
	valid, invalid := validSymbols([]string{c.Query("symbol")}, futuresVisibleTo(c))
	if len(valid) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol", "symbol": invalid})
		return
	}
	// Stored bars and the live-fetch fallback below both key by the real
	// ticker, never an asset-class Key -- see marketdata.ResolveFeedSymbol.
	symbol := marketdata.ResolveFeedSymbol(valid[0])

	interval := c.DefaultQuery("interval", "1min")
	if !intradayIntervals[interval] && interval != "1day" && interval != "all" && !resampledIntervals[interval] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported interval"})
		return
	}

	outputSize := 30
	if raw := c.Query("outputsize"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= maxOutputSize(interval) {
			outputSize = parsed
		}
	} else if !intradayIntervals[interval] {
		outputSize = maxOutputSize(interval) // daily-and-above default to "everything stored"
	}

	// Week/month/quarter/half-year/year candles are always derived from
	// stored daily bars -- there's no live-fetch fallback for these (see
	// resampledIntervals' doc comment): if DeepBackfill hasn't reached this
	// symbol yet, this returns whatever daily history IS stored (possibly
	// just the regular collector's ~300-bar window) rather than blocking
	// the request on a slow, on-demand full-history vendor call.
	if resampledIntervals[interval] {
		dailyBars, err := marketfeed.LoadBars(symbol, "1day", maxOutputSize("1day"))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load daily history"})
			return
		}
		candles := marketfeed.ResampleDaily(dailyBars, interval)
		if len(candles) > outputSize {
			candles = candles[len(candles)-outputSize:]
		}
		c.JSON(http.StatusOK, candles)
		return
	}

	// Stored bars first (see internal/marketfeed): the collector keeps these
	// current through the session and stops writing at the 15:30 IST close,
	// so outside market hours this serves the closing picture unchanged
	// rather than re-querying a vendor for data that cannot have moved.
	// "all" reads the same stored "1day" rows as "1day" itself, just with a
	// much larger effective outputSize (see the default above).
	storedInterval := interval
	if storedInterval == "all" {
		storedInterval = "1day"
	}
	if bars, err := marketfeed.LoadBars(symbol, storedInterval, outputSize); err == nil && len(bars) > 0 {
		out := make([]livemarket.Candle, 0, len(bars))
		for _, b := range bars {
			out = append(out, livemarket.Candle{
				Time:   b.TS,
				Open:   b.Open,
				High:   b.High,
				Low:    b.Low,
				Close:  b.Close,
				Volume: b.Volume,
			})
		}
		c.JSON(http.StatusOK, out)
		return
	}

	// Nothing stored for this symbol/interval yet (first boot, a newly added
	// symbol, or an interval the collector doesn't track) -- fall through to
	// a live fetch so the chart isn't empty while history accumulates. "all"
	// has no direct Provider equivalent (it's a stored-data concept), so it
	// falls back to a regular daily fetch instead.
	candles, err := livemarket.Svc.Candles(c.Request.Context(), symbol, storedInterval, outputSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch candles"})
		return
	}
	c.JSON(http.StatusOK, candles)
}

// GetStatus handles GET /api/market/status -- NSE's real-time session
// state (open/closed, and why), available to any authenticated user.
//
// Before this, "is the market open" was computed the exact same way
// (risk.IsMarketOpen, the same check that gates every automation's tick)
// but only ever surfaced on the admin System tab. A user watching their
// dashboard on a weekend or a trading holiday had no way to tell "nothing
// happened because the market is closed" from "something is silently
// broken" -- every automation correctly does nothing on a non-trading day,
// but nothing on the dashboard said so. This is the fix: the same fact,
// shown to the person it actually matters to.
func (h *MarketHandler) GetStatus(c *gin.Context) {
	open, reason := risk.IsMarketOpen(time.Now())
	c.JSON(http.StatusOK, gin.H{"open": open, "reason": reason})
}
