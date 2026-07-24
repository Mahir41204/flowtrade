package marketdata

import (
	"math"
	"time"
)

// -----------------------------------------------------------------------------
// SYNTHETIC ASSET-CLASS SERIES
// -----------------------------------------------------------------------------
// Two of the ten marketplace strategies (Dual Momentum / GEM, and the Permanent
// Portfolio) operate on broad asset classes -- domestic equity, international
// equity, gold, cash/debt -- not individual NSE stocks. Those don't exist in
// NSESymbols, so this file extends the same deterministic GBM approach already
// used for single stocks (see market.go: PriceAt/GetCandles) to four asset-class
// proxies. Tickers are named after real, well-known NSE-listed ETF categories
// (Nifty 50 ETF, Gold ETF, Liquid ETF) so the product reads honestly, but the
// price series themselves are simulated, exactly like every other price in this
// codebase today -- this is not a claim that these track any specific real fund.
//
// Before Strategies 9/10 touch real capital, replace GetAssetCandles with a
// real index/ETF NAV feed (see RuleForge_Post_Validation_Roadmap.md, Phase 0/2).
// -----------------------------------------------------------------------------

type AssetClass struct {
	Key       string
	Name      string
	BasePrice float64
	Vol       float64
	Drift     float64
}

const (
	AssetDomesticEquity = "NIFTYBEES"
	AssetIntlEquity     = "GLOBALEQ"
	AssetGold           = "GOLDBEES"
	AssetCash           = "LIQUIDBEES"
	AssetGilt           = "GILT"
)

var AssetClasses = []AssetClass{
	{Key: AssetDomesticEquity, Name: "Domestic Equity Index (Nifty 50 proxy)", BasePrice: 250, Vol: 0.15, Drift: 0.12},
	{Key: AssetIntlEquity, Name: "International Equity Index (developed-markets proxy)", BasePrice: 340, Vol: 0.19, Drift: 0.11},
	{Key: AssetGold, Name: "Gold (INR)", BasePrice: 62, Vol: 0.13, Drift: 0.09},
	{Key: AssetCash, Name: "Liquid / Short-Duration Debt", BasePrice: 1000, Vol: 0.01, Drift: 0.065},
	{Key: AssetGilt, Name: "Long-Duration Government Bonds (Gilt proxy)", BasePrice: 1200, Vol: 0.09, Drift: 0.075},
}

var AssetClassMap map[string]AssetClass

func init() {
	AssetClassMap = make(map[string]AssetClass)
	for _, a := range AssetClasses {
		AssetClassMap[a.Key] = a
	}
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
