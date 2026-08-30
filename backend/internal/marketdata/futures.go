package marketdata

import (
	"sort"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------
// NSE SINGLE-STOCK FUTURES CATALOG
// -----------------------------------------------------------------------------
// This is the third kind of price series in this package, after NSESymbols (the
// tradeable cash-equity universe) and AssetClasses (the fixed ETF sleeves).
// A FUTContract is a *continuous* single-stock futures series: one internal
// ticker per underlying (e.g. "RELIANCE-FUT"), backed by a back-adjusted
// near-month price history that internal/marketfeed reconstructs from NSE's
// end-of-day F&O bhavcopy (see marketfeed.SyncFuturesDay / BuildContinuous).
//
// DELIBERATELY SEPARATE from NSESymbols/SymbolMap/CollectorSymbols():
//
//   - The Yahoo collector, DeepBackfill, engine.buildUniverseCandles's equity
//     loop, engine.checkDataGate's half-of-universe math, backtest.loadUniverse,
//     and the MarketFeedDailyCallBudget all size themselves off len(NSESymbols).
//     Appending ~190 futures tickers there would silently break every one of
//     those. Futures ride their own list, their own data-gate, and their own
//     (keyless, EOD) data source.
//   - A "-FUT" ticker is a distinct string from its underlying, so a blended
//     portfolio holds "RELIANCE" and "RELIANCE-FUT" as two independent rows
//     with no unique-index collision (models.Position idx_portfolio_symbol).
//
// LOT SIZES. NSE revises stock-futures lot sizes roughly quarterly. The LotSize
// on each seed entry below is a *bootstrap hint* only -- used for cold-start
// sizing before any bhavcopy sync has run. The authoritative, point-in-time lot
// size comes from the bhavcopy's own board-lot column, stored on
// models.FutureContractBar.LotSize and accumulated into LotHistory; LotSizeAsOf
// walks that history. The daily sync raises an OpsAlert (AlertSourceDataFeed)
// whenever a live bhavcopy row's lot size disagrees with FUTContractMap, and
// `cmd/futsync -regen-catalog` prints a refreshed FUTUnderlyings block from the
// latest bhavcopy for a human to paste here -- the same "re-derive, don't
// hand-maintain" convention NSESymbols already follows.
//
// The seed list below is the highly-liquid core of the F&O universe. It is
// intentionally not the full ~190 names: run `cmd/futsync -regen-catalog`
// against a real bhavcopy to emit the complete, current list.
// -----------------------------------------------------------------------------

// futuresTickerSuffix is appended to an equity ticker to form the internal
// continuous futures ticker. Kept as a constant so IsFuturesSymbol / UnderlyingOf
// and the marketfeed loader agree on exactly one spelling.
const futuresTickerSuffix = "-FUT"

// LotRevision is one point-in-time lot-size fact, newest-last. Populated by the
// bhavcopy sync from the exchange's own board-lot column, so a 10-year backtest
// sizes each period with the lot size that was actually in force then (lot
// sizes have moved materially -- e.g. RELIANCE has been 250, 500 and back).
type LotRevision struct {
	// EffectiveFrom is an IST calendar date, "2006-01-02".
	EffectiveFrom string
	LotSize       int
}

// FUTContract is one catalogued single-stock future, keyed by its continuous
// internal ticker.
type FUTContract struct {
	// Ticker is the internal continuous ticker, e.g. "RELIANCE-FUT". This is
	// what gets written into orders/trades/positions and looked up in
	// engine.StrategyContext.Candles.
	Ticker string
	// Underlying is the cash-equity ticker, e.g. "RELIANCE". Matches an
	// NSESymbols entry when one exists (it does for every F&O-eligible name).
	Underlying string
	// NSESymbol is the symbol as it appears in the NSE F&O bhavcopy's
	// TckrSymb / SYMBOL column, on the rare occasion it differs from
	// Underlying. Empty means "same as Underlying".
	NSESymbol string
	Name      string
	Sector    string
	// LotSize is the current board lot (units per lot) -- a bootstrap hint;
	// see this file's header. Runtime truth comes from LotHistory / the
	// stored FutureContractBar rows.
	LotSize    int
	LotHistory []LotRevision
}

// nseSymbol returns the symbol to match against a bhavcopy row.
func (c FUTContract) nseSymbol() string {
	if c.NSESymbol != "" {
		return c.NSESymbol
	}
	return c.Underlying
}

// FUTUnderlyings is the checked-in catalog. Seed set -- the liquid core of the
// F&O universe. Regenerate the full list with `cmd/futsync -regen-catalog`.
// LotSize values reflect the mid-2025 NSE revision and are bootstrap hints only.
var FUTUnderlyings = []FUTContract{
	{Underlying: "RELIANCE", Name: "Reliance Industries", Sector: "Energy", LotSize: 500},
	{Underlying: "TCS", Name: "Tata Consultancy Services", Sector: "Information Technology", LotSize: 175},
	{Underlying: "INFY", Name: "Infosys", Sector: "Information Technology", LotSize: 400},
	{Underlying: "HDFCBANK", Name: "HDFC Bank", Sector: "Financial Services", LotSize: 550},
	{Underlying: "ICICIBANK", Name: "ICICI Bank", Sector: "Financial Services", LotSize: 700},
	{Underlying: "SBIN", Name: "State Bank of India", Sector: "Financial Services", LotSize: 750},
	{Underlying: "AXISBANK", Name: "Axis Bank", Sector: "Financial Services", LotSize: 625},
	{Underlying: "KOTAKBANK", Name: "Kotak Mahindra Bank", Sector: "Financial Services", LotSize: 400},
	{Underlying: "BHARTIARTL", Name: "Bharti Airtel", Sector: "Telecommunication", LotSize: 475},
	{Underlying: "ITC", Name: "ITC", Sector: "FMCG", LotSize: 1600},
	{Underlying: "LT", Name: "Larsen & Toubro", Sector: "Construction", LotSize: 175},
	{Underlying: "HINDUNILVR", Name: "Hindustan Unilever", Sector: "FMCG", LotSize: 300},
	{Underlying: "BAJFINANCE", Name: "Bajaj Finance", Sector: "Financial Services", LotSize: 125},
	{Underlying: "MARUTI", Name: "Maruti Suzuki India", Sector: "Automobile and Auto Components", LotSize: 50},
	{Underlying: "SUNPHARMA", Name: "Sun Pharmaceutical Industries", Sector: "Healthcare", LotSize: 350},
	{Underlying: "TATAMOTORS", Name: "Tata Motors", Sector: "Automobile and Auto Components", LotSize: 550},
	{Underlying: "TATASTEEL", Name: "Tata Steel", Sector: "Metals & Mining", LotSize: 5500},
	{Underlying: "WIPRO", Name: "Wipro", Sector: "Information Technology", LotSize: 3000},
	{Underlying: "HCLTECH", Name: "HCL Technologies", Sector: "Information Technology", LotSize: 350},
	{Underlying: "ADANIENT", Name: "Adani Enterprises", Sector: "Metals & Mining", LotSize: 300},
	{Underlying: "ADANIPORTS", Name: "Adani Ports and SEZ", Sector: "Services", LotSize: 400},
	{Underlying: "ASIANPAINT", Name: "Asian Paints", Sector: "Consumer Durables", LotSize: 200},
	{Underlying: "AXISBANK", Name: "Axis Bank", Sector: "Financial Services", LotSize: 625},
	{Underlying: "BAJAJFINSV", Name: "Bajaj Finserv", Sector: "Financial Services", LotSize: 500},
	{Underlying: "BAJAJ-AUTO", Name: "Bajaj Auto", Sector: "Automobile and Auto Components", LotSize: 75},
	{Underlying: "BPCL", Name: "Bharat Petroleum Corporation", Sector: "Energy", LotSize: 1800},
	{Underlying: "BRITANNIA", Name: "Britannia Industries", Sector: "FMCG", LotSize: 200},
	{Underlying: "CIPLA", Name: "Cipla", Sector: "Healthcare", LotSize: 375},
	{Underlying: "COALINDIA", Name: "Coal India", Sector: "Metals & Mining", LotSize: 2100},
	{Underlying: "DIVISLAB", Name: "Divi's Laboratories", Sector: "Healthcare", LotSize: 100},
	{Underlying: "DRREDDY", Name: "Dr. Reddy's Laboratories", Sector: "Healthcare", LotSize: 625},
	{Underlying: "EICHERMOT", Name: "Eicher Motors", Sector: "Automobile and Auto Components", LotSize: 175},
	{Underlying: "GRASIM", Name: "Grasim Industries", Sector: "Construction Materials", LotSize: 250},
	{Underlying: "HDFCLIFE", Name: "HDFC Life Insurance", Sector: "Financial Services", LotSize: 1100},
	{Underlying: "HEROMOTOCO", Name: "Hero MotoCorp", Sector: "Automobile and Auto Components", LotSize: 150},
	{Underlying: "HINDALCO", Name: "Hindalco Industries", Sector: "Metals & Mining", LotSize: 1075},
	{Underlying: "INDUSINDBK", Name: "IndusInd Bank", Sector: "Financial Services", LotSize: 700},
	{Underlying: "JSWSTEEL", Name: "JSW Steel", Sector: "Metals & Mining", LotSize: 675},
	{Underlying: "M&M", Name: "Mahindra & Mahindra", Sector: "Automobile and Auto Components", LotSize: 175},
	{Underlying: "NESTLEIND", Name: "Nestle India", Sector: "FMCG", LotSize: 250},
	{Underlying: "NTPC", Name: "NTPC", Sector: "Power", LotSize: 1500},
	{Underlying: "ONGC", Name: "Oil & Natural Gas Corporation", Sector: "Energy", LotSize: 3850},
	{Underlying: "POWERGRID", Name: "Power Grid Corporation of India", Sector: "Power", LotSize: 3600},
	{Underlying: "SBILIFE", Name: "SBI Life Insurance", Sector: "Financial Services", LotSize: 375},
	{Underlying: "SHRIRAMFIN", Name: "Shriram Finance", Sector: "Financial Services", LotSize: 300},
	{Underlying: "TATACONSUM", Name: "Tata Consumer Products", Sector: "FMCG", LotSize: 550},
	{Underlying: "TECHM", Name: "Tech Mahindra", Sector: "Information Technology", LotSize: 600},
	{Underlying: "TITAN", Name: "Titan Company", Sector: "Consumer Durables", LotSize: 175},
	{Underlying: "ULTRACEMCO", Name: "UltraTech Cement", Sector: "Construction Materials", LotSize: 50},
	{Underlying: "APOLLOHOSP", Name: "Apollo Hospitals Enterprise", Sector: "Healthcare", LotSize: 125},
	{Underlying: "JIOFIN", Name: "Jio Financial Services", Sector: "Financial Services", LotSize: 2350},
}

var (
	// FUTSymbols is the futures universe expressed as []Symbol so the risk
	// engine's findSymbol / sectorNotionalHeld and engine's
	// filterKnownSymbols work over it unchanged. Ticker is the "-FUT" string;
	// Sector/BasePrice/Vol/Drift are copied from the underlying equity (they
	// only ever feed the synthetic generator, which futures never reach).
	FUTSymbols []Symbol
	// FUTSymbolMap indexes FUTSymbols by "-FUT" ticker.
	FUTSymbolMap map[string]Symbol
	// FUTContractMap indexes the catalog by "-FUT" ticker.
	FUTContractMap map[string]FUTContract
)

func init() {
	FUTSymbols = make([]Symbol, 0, len(FUTUnderlyings))
	FUTSymbolMap = make(map[string]Symbol, len(FUTUnderlyings))
	FUTContractMap = make(map[string]FUTContract, len(FUTUnderlyings))

	seen := make(map[string]bool, len(FUTUnderlyings))
	for _, c := range FUTUnderlyings {
		if c.Underlying == "" {
			continue
		}
		c.Ticker = c.Underlying + futuresTickerSuffix
		if seen[c.Ticker] {
			continue // dedupe -- the seed list has a couple of accidental repeats
		}
		seen[c.Ticker] = true

		sector := c.Sector
		base, vol, drift := 0.0, 0.0, 0.0
		if u, ok := SymbolMap[c.Underlying]; ok {
			if sector == "" {
				sector = u.Sector
			}
			base, vol, drift = u.BasePrice, u.Vol, u.Drift
		}
		c.Sector = sector

		FUTContractMap[c.Ticker] = c
		sym := Symbol{
			Ticker:    c.Ticker,
			Name:      c.Name + " (Futures)",
			Sector:    sector,
			BasePrice: base,
			Vol:       vol,
			Drift:     drift,
		}
		FUTSymbols = append(FUTSymbols, sym)
		FUTSymbolMap[c.Ticker] = sym
	}

	sort.Slice(FUTSymbols, func(i, j int) bool { return FUTSymbols[i].Ticker < FUTSymbols[j].Ticker })
}

// IsFuturesSymbol reports whether ticker is a catalogued single-stock future.
func IsFuturesSymbol(ticker string) bool {
	_, ok := FUTContractMap[ticker]
	return ok
}

// FuturesTickerFor returns the continuous futures ticker for an equity
// underlying ("RELIANCE" -> "RELIANCE-FUT"), and whether that future is
// catalogued.
func FuturesTickerFor(underlying string) (string, bool) {
	t := underlying + futuresTickerSuffix
	_, ok := FUTContractMap[t]
	return t, ok
}

// UnderlyingOf returns the cash-equity ticker for a futures ticker
// ("RELIANCE-FUT" -> "RELIANCE"), or "" if ticker is not a catalogued future.
func UnderlyingOf(ticker string) string {
	if c, ok := FUTContractMap[ticker]; ok {
		return c.Underlying
	}
	if strings.HasSuffix(ticker, futuresTickerSuffix) {
		// Not catalogued, but structurally a futures ticker -- strip the
		// suffix so callers matching bhavcopy rows still get the right key.
		return strings.TrimSuffix(ticker, futuresTickerSuffix)
	}
	return ""
}

// FuturesTickers returns every catalogued "-FUT" ticker, sorted.
func FuturesTickers() []string {
	out := make([]string, 0, len(FUTSymbols))
	for _, s := range FUTSymbols {
		out = append(out, s.Ticker)
	}
	return out
}

// LotSizeFor returns the current board lot (in units) for a futures ticker, or
// 1 for anything that is not a catalogued future -- so every existing
// whole-share caller keeps its exact behaviour by passing a symbol this
// returns 1 for.
func LotSizeFor(ticker string) float64 {
	if c, ok := FUTContractMap[ticker]; ok && c.LotSize > 0 {
		return float64(c.LotSize)
	}
	return 1
}

// LotSizeAsOf returns the lot size that was in force for ticker on the given
// date, walking LotHistory (newest-last). Falls back to LotSizeFor when the
// history has no entry at or before `when` (or none at all). Used by the
// backtest so a long replay sizes each period with a period-correct lot.
func LotSizeAsOf(ticker string, when time.Time) float64 {
	c, ok := FUTContractMap[ticker]
	if !ok {
		return 1
	}
	day := when.Format("2006-01-02")
	best := 0
	for _, r := range c.LotHistory {
		if r.LotSize <= 0 {
			continue
		}
		if r.EffectiveFrom <= day {
			best = r.LotSize // history is newest-last; keep the latest that qualifies
		}
	}
	if best > 0 {
		return float64(best)
	}
	return LotSizeFor(ticker)
}

// FuturesSectorFor returns the sector classification for a futures ticker
// (inherited from the underlying), or "" if unknown.
func FuturesSectorFor(ticker string) string {
	if c, ok := FUTContractMap[ticker]; ok {
		return c.Sector
	}
	return ""
}

// NSESymbolForFutures returns the NSE F&O bhavcopy symbol to match against for
// a catalogued futures ticker.
func NSESymbolForFutures(ticker string) string {
	if c, ok := FUTContractMap[ticker]; ok {
		return c.nseSymbol()
	}
	return UnderlyingOf(ticker)
}
