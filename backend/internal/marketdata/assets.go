package marketdata

import (
	"math"
	"time"
)

// -----------------------------------------------------------------------------
// ASSET-CLASS SERIES
// -----------------------------------------------------------------------------
// Two of the marketplace strategies (Dual Momentum / GEM, and the Permanent
// Portfolio) operate on broad asset classes -- domestic equity, international
// equity, gold, cash/debt -- not individual NSE stocks, and TrendFollowing200SMA
// switches between domestic equity and cash. Those aren't in NSESymbols, so each
// one maps to a real, NSE-listed ETF via FeedSymbol below; the collector fetches
// those tickers alongside the stock universe and the engine reads the resulting
// stored bars (see internal/marketfeed, engine.buildUniverseCandles).
//
// The GBM generator further down is the fallback for when no real bars have been
// collected yet (cold boot). It is NOT the primary path anymore -- a strategy
// evaluated against a fabricated random walk is worse than one that abstains.
// -----------------------------------------------------------------------------

type AssetClass struct {
	Key  string
	Name string
	// FeedSymbol is the real NSE-listed ETF whose bars stand in for this
	// asset class. Kept separate from Key so Key stays stable as the symbol
	// written into positions/trades even if the chosen proxy fund changes --
	// swapping the instrument must not rewrite historical rows.
	FeedSymbol string
	BasePrice  float64
	Vol        float64
	Drift      float64
}

const (
	AssetDomesticEquity = "NIFTYBEES"
	AssetIntlEquity     = "GLOBALEQ"
	AssetGold           = "GOLDBEES"
	AssetSilver         = "SILVERBEES"
	AssetCash           = "LIQUIDBEES"
	AssetGilt           = "GILT"
)

// FeedSymbol choices, all verified live against the chart feed as real,
// INR-denominated, NSE-listed ETFs with 2y+ of daily history:
//
//	NIFTYBEES   Nippon India ETF Nifty 50 BeES
//	MON100      Motilal Oswal Nasdaq 100 ETF -- the international-equity leg.
//	            Key stays "GLOBALEQ" because this is a US-large-cap-tech proxy,
//	            not a broad developed-markets index; it's the most liquid
//	            offshore-equity ETF on NSE, which matters more than label
//	            precision for a momentum comparison.
//	GOLDBEES    Nippon India ETF Gold BeES
//	SILVERBEES  Nippon India ETF Silver BeES -- launched Feb 2022, so its
//	            real history is short (~4.5y) next to GOLDBEES' ~17y. High
//	            AUM/liquidity on NSE regardless (see gold_silver_vol_target.go).
//	LIQUIDBEES  Nippon India ETF Liquid BeES. NOTE: its NAV is pinned at
//	            ~Rs.1000 and its yield is paid out as daily dividend UNITS, so
//	            its price return is ~0.00%/yr by construction (verified: 1000.00
//	            -> 999.99 over a year). That's right for holding cash, but it
//	            means any strategy comparing TRAILING RETURNS against this leg
//	            sees ~0% instead of the real ~6-7% short-rate -- see
//	            DualMomentumGEM in internal/engine/strategies.go.
//	GILT5YBEES  Nippon India ETF Nifty 5yr Benchmark G-Sec (price does accrete,
//	            unlike LIQUIDBEES: +4.86% over the same year).
var AssetClasses = []AssetClass{
	{Key: AssetDomesticEquity, Name: "Domestic Equity Index (Nifty 50 proxy)", FeedSymbol: "NIFTYBEES", BasePrice: 250, Vol: 0.15, Drift: 0.12},
	{Key: AssetIntlEquity, Name: "International Equity Index (Nasdaq 100 proxy)", FeedSymbol: "MON100", BasePrice: 340, Vol: 0.19, Drift: 0.11},
	{Key: AssetGold, Name: "Gold (INR)", FeedSymbol: "GOLDBEES", BasePrice: 117, Vol: 0.15, Drift: 0.12},
	{Key: AssetSilver, Name: "Silver (INR)", FeedSymbol: "SILVERBEES", BasePrice: 207, Vol: 0.28, Drift: 0.10},
	{Key: AssetCash, Name: "Liquid / Short-Duration Debt", FeedSymbol: "LIQUIDBEES", BasePrice: 1000, Vol: 0.01, Drift: 0.065},
	{Key: AssetGilt, Name: "Government Bonds (5yr G-Sec proxy)", FeedSymbol: "GILT5YBEES", BasePrice: 1200, Vol: 0.09, Drift: 0.075},
}

// AssetFeedSymbols returns the real ETF tickers backing the asset classes, for
// the collector's fetch universe (see internal/marketfeed).
func AssetFeedSymbols() []string {
	out := make([]string, 0, len(AssetClasses))
	for _, a := range AssetClasses {
		if a.FeedSymbol != "" {
			out = append(out, a.FeedSymbol)
		}
	}
	return out
}

var AssetClassMap map[string]AssetClass

// FeedSymbolToKey reverses AssetClassMap: real NSE ticker -> internal Key.
// Only needed for the two asset classes whose Key differs from its
// FeedSymbol (GILT -> GILT5YBEES, GLOBALEQ -> MON100) -- for the other four
// it's the identity, same as ResolveFeedSymbol/KeyForFeedSymbol below.
var FeedSymbolToKey map[string]string

func init() {
	AssetClassMap = make(map[string]AssetClass)
	FeedSymbolToKey = make(map[string]string, len(AssetClasses))
	for _, a := range AssetClasses {
		AssetClassMap[a.Key] = a
		if a.FeedSymbol != "" {
			FeedSymbolToKey[a.FeedSymbol] = a.Key
		}
	}
}

// ResolveFeedSymbol translates an internal asset-class Key into the real,
// broker/feed-resolvable NSE ticker it's backed by (e.g. "GILT" ->
// "GILT5YBEES"). Anything that isn't an asset-class key -- an ordinary stock
// ticker -- passes through unchanged. Use this at every boundary that hands a
// symbol to something outside this app's own bookkeeping: a broker order, a
// live quote/candle fetch. Everything INSIDE this app's own bookkeeping
// (positions, trades, risk, strategy targets) must keep using the Key, never
// this -- see AssetClass's own doc comment for why Key stays stable.
func ResolveFeedSymbol(symbol string) string {
	if a, ok := AssetClassMap[symbol]; ok && a.FeedSymbol != "" {
		return a.FeedSymbol
	}
	return symbol
}

// KeyForFeedSymbol reverses ResolveFeedSymbol: given a real ticker a broker
// or feed handed back (e.g. in a Positions() response or a stored bar's
// symbol), returns the internal Key this app's own records use for it (e.g.
// "GILT5YBEES" -> "GILT"). Anything not a known asset-class FeedSymbol passes
// through unchanged. Use this whenever matching externally-reported data
// (broker positions/holdings) back against locally-stored symbols.
func KeyForFeedSymbol(feedSymbol string) string {
	if k, ok := FeedSymbolToKey[feedSymbol]; ok {
		return k
	}
	return feedSymbol
}

// IsAssetKey reports whether a symbol string refers to one of the synthetic
// asset-class proxies rather than an individual NSE stock.
func IsAssetKey(symbol string) bool {
	_, ok := AssetClassMap[symbol]
	return ok
}

// AssetPriceAt mirrors PriceAt (market.go) exactly, but reads from
// AssetClassMap instead of SymbolMap. Kept as a near-duplicate rather than a
// generalized shared function so each can evolve independently once real
// data feeds replace one but not necessarily the other.
func AssetPriceAt(key string, ts int64) float64 {
	a, ok := AssetClassMap[key]
	if !ok {
		return 0
	}

	epoch := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano() / int64(time.Millisecond)
	dt := float64(ts-epoch) / (1000 * 60 * 60 * 24)
	if dt < 0 {
		dt = 0
	}

	regime := math.Sin((dt/120)*math.Pi*2) * 0.3
	drift := a.Drift * (1 + regime)

	rand1 := mulberry32(hashStr(key) ^ uint32(ts/(1000*60*5)))
	steps := int(math.Min(2000, math.Max(1, math.Floor(dt*4))))
	logp := math.Log(a.BasePrice)
	stepDays := dt / float64(steps)
	stepYear := stepDays / 252
	rand2 := mulberry32(hashStr(key))

	for i := 0; i < steps; i++ {
		u1 := math.Max(1e-9, rand2())
		u2 := rand2()
		z := math.Sqrt(-2*math.Log(u1)) * math.Cos(2*math.Pi*u2)
		logp += (drift-0.5*a.Vol*a.Vol)*stepYear + a.Vol*math.Sqrt(stepYear)*z
	}

	jitter := (rand1() - 0.5) * a.Vol * 0.03
	price := math.Exp(logp) * (1 + jitter)

	return math.Max(0.01, price)
}

func GetAssetCandles(key string, count int, intervalMs int64) []Candle {
	now := time.Now().UnixNano() / int64(time.Millisecond)
	out := make([]Candle, 0, count)
	randVol := mulberry32(hashStr(key) ^ uint32(now/(1000*60*60*24)))

	for i := count - 1; i >= 0; i-- {
		ts := now - int64(i)*intervalMs
		closePrice := AssetPriceAt(key, ts)
		openPrice := AssetPriceAt(key, ts-intervalMs)
		highPrice := math.Max(openPrice, closePrice) * (1 + randVol()*0.002)
		lowPrice := math.Min(openPrice, closePrice) * (1 - randVol()*0.002)

		out = append(out, Candle{
			Ts:    ts,
			Open:  openPrice,
			High:  highPrice,
			Low:   lowPrice,
			Close: closePrice,
		})
	}
	return out
}

// GetCandlesAny dispatches to the stock or asset-class generator depending on
// the symbol -- this is the single entry point engine.go and strategies.go
// should use so callers never need to know which universe a symbol belongs to.
func GetCandlesAny(symbol string, count int, intervalMs int64) []Candle {
	if IsAssetKey(symbol) {
		return GetAssetCandles(symbol, count, intervalMs)
	}
	return GetCandles(symbol, count, intervalMs)
}

// PriceAtAny is the equivalent single-price dispatch helper.
func PriceAtAny(symbol string, ts int64) float64 {
	if IsAssetKey(symbol) {
		return AssetPriceAt(symbol, ts)
	}
	return PriceAt(symbol, ts)
}
