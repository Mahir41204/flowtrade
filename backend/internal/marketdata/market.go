package marketdata

import (
	"math"
	"time"
)

type Symbol struct {
	Ticker    string
	Name      string
	Sector    string
	BasePrice float64
	Vol       float64 // annualized vol as fraction
	Drift     float64 // annual drift
	// IsETF marks a fund/proxy instrument rather than an individual company
	// -- currently just GOLDBEES below. fundamentals.go's init() reads this
	// to skip generating fake company financials (EBIT, book value, ...)
	// for something that has none; Magic Formula and Piotroski F-Score
	// already abstain on any symbol absent from FundamentalsMap, so this is
	// the one flag that keeps both correctly out of an ETF's candidate set
	// without hardcoding a symbol or sector exclusion in each strategy.
	IsETF bool
}

// NSESymbols is the tradable NSE universe: every real NIFTY 50 constituent,
// kept in sync with frontend/src/lib/nifty50.ts (that file is the source of
// truth, "confirmed with the user as of Dec 2025"; NSE rebalances the index
// roughly every 6 months, re-verify both lists together against
// nseindia.com/niftyindices.com if this ever looks stale) -- PLUS GOLDBEES,
// a real NSE-listed Gold ETF that isn't a NIFTY 50 constituent but is added
// here so gold is a first-class, watchlist-able, strategy-tradable
// instrument rather than something only reachable via the two allocation
// strategies (Permanent Portfolio, Dual Momentum GEM) that already touch it
// as a fixed asset-class sleeve (see marketdata.AssetGold in assets.go --
// same underlying ETF, same ticker string, kept as a SEPARATE concept:
// AssetGold's Key exists for those two strategies' fixed-weight sleeve
// logic, this NSESymbols entry is what makes GOLDBEES reachable by every
// OTHER per-stock strategy through the normal watchlist/ResolveUniverse
// path). See engine.buildUniverseCandles for how the candle-loading paths
// for these two concepts are kept from stepping on each other despite
// sharing a ticker, and engine/strategies.go's inUniverse helper for why
// the exit-cleanup logic in the per-stock strategies had to change
// alongside this rather than silently inheriting AssetGold's "never auto-
// exit" treatment.
//
// BasePrice/Vol/Drift only feed the synthetic fallback generator (see
// GetCandles/PriceAt below) for the brief window before the marketfeed
// collector (internal/marketfeed) has real bars for a symbol -- they're
// deliberately approximate, not a claim of current market price.
var NSESymbols = []Symbol{
	{Ticker: "ADANIENT", Name: "Adani Enterprises", Sector: "Conglomerate", BasePrice: 2980, Vol: 0.42, Drift: 0.15},
	{Ticker: "ADANIPORTS", Name: "Adani Ports & SEZ", Sector: "Infrastructure", BasePrice: 1350, Vol: 0.30, Drift: 0.13},
	{Ticker: "APOLLOHOSP", Name: "Apollo Hospitals", Sector: "Healthcare", BasePrice: 7100, Vol: 0.24, Drift: 0.12},
	{Ticker: "ASIANPAINT", Name: "Asian Paints", Sector: "Consumer", BasePrice: 2870, Vol: 0.22, Drift: 0.06},
	{Ticker: "AXISBANK", Name: "Axis Bank", Sector: "Financials", BasePrice: 1160, Vol: 0.26, Drift: 0.10},
	{Ticker: "BAJAJ-AUTO", Name: "Bajaj Auto", Sector: "Auto", BasePrice: 9000, Vol: 0.26, Drift: 0.12},
	{Ticker: "BAJFINANCE", Name: "Bajaj Finance", Sector: "Financials", BasePrice: 7180, Vol: 0.28, Drift: 0.09},
	{Ticker: "BAJAJFINSV", Name: "Bajaj Finserv", Sector: "Financials", BasePrice: 1950, Vol: 0.26, Drift: 0.10},
	{Ticker: "BEL", Name: "Bharat Electronics", Sector: "Industrials", BasePrice: 310, Vol: 0.30, Drift: 0.16},
	{Ticker: "BHARTIARTL", Name: "Bharti Airtel", Sector: "Telecom", BasePrice: 1560, Vol: 0.24, Drift: 0.15},
	{Ticker: "CIPLA", Name: "Cipla", Sector: "Pharma", BasePrice: 1500, Vol: 0.22, Drift: 0.09},
	{Ticker: "COALINDIA", Name: "Coal India", Sector: "Energy", BasePrice: 415, Vol: 0.28, Drift: 0.10},
	{Ticker: "DRREDDY", Name: "Dr. Reddy's Laboratories", Sector: "Pharma", BasePrice: 1250, Vol: 0.24, Drift: 0.09},
	{Ticker: "EICHERMOT", Name: "Eicher Motors", Sector: "Auto", BasePrice: 4900, Vol: 0.26, Drift: 0.12},
	{Ticker: "ETERNAL", Name: "Eternal", Sector: "Consumer Internet", BasePrice: 260, Vol: 0.40, Drift: 0.18},
	{Ticker: "GRASIM", Name: "Grasim Industries", Sector: "Materials", BasePrice: 2600, Vol: 0.24, Drift: 0.11},
	{Ticker: "HCLTECH", Name: "HCL Technologies", Sector: "IT", BasePrice: 1620, Vol: 0.24, Drift: 0.10},
	{Ticker: "HDFCBANK", Name: "HDFC Bank", Sector: "Financials", BasePrice: 1620, Vol: 0.20, Drift: 0.10},
	{Ticker: "HDFCLIFE", Name: "HDFC Life Insurance", Sector: "Financials", BasePrice: 685, Vol: 0.24, Drift: 0.09},
	{Ticker: "HINDALCO", Name: "Hindalco Industries", Sector: "Materials", BasePrice: 650, Vol: 0.30, Drift: 0.12},
	{Ticker: "HINDUNILVR", Name: "Hindustan Unilever", Sector: "FMCG", BasePrice: 2400, Vol: 0.18, Drift: 0.07},
	{Ticker: "ICICIBANK", Name: "ICICI Bank", Sector: "Financials", BasePrice: 1240, Vol: 0.22, Drift: 0.14},
	{Ticker: "INDIGO", Name: "IndiGo", Sector: "Aviation", BasePrice: 4200, Vol: 0.32, Drift: 0.13},
	{Ticker: "INFY", Name: "Infosys", Sector: "IT", BasePrice: 1780, Vol: 0.24, Drift: 0.08},
	{Ticker: "ITC", Name: "ITC Ltd.", Sector: "FMCG", BasePrice: 460, Vol: 0.18, Drift: 0.09},
	{Ticker: "JIOFIN", Name: "Jio Financial Services", Sector: "Financials", BasePrice: 330, Vol: 0.32, Drift: 0.10},
	{Ticker: "JSWSTEEL", Name: "JSW Steel", Sector: "Materials", BasePrice: 940, Vol: 0.32, Drift: 0.10},
	{Ticker: "KOTAKBANK", Name: "Kotak Mahindra Bank", Sector: "Financials", BasePrice: 1780, Vol: 0.22, Drift: 0.08},
	{Ticker: "LT", Name: "Larsen & Toubro", Sector: "Industrials", BasePrice: 3650, Vol: 0.26, Drift: 0.13},
	{Ticker: "M&M", Name: "Mahindra & Mahindra", Sector: "Auto", BasePrice: 2900, Vol: 0.28, Drift: 0.13},
	{Ticker: "MARUTI", Name: "Maruti Suzuki", Sector: "Auto", BasePrice: 12400, Vol: 0.28, Drift: 0.11},
	{Ticker: "MAXHEALTH", Name: "Max Healthcare", Sector: "Healthcare", BasePrice: 1100, Vol: 0.26, Drift: 0.14},
	{Ticker: "NESTLEIND", Name: "Nestle India", Sector: "FMCG", BasePrice: 2380, Vol: 0.18, Drift: 0.08},
	{Ticker: "NTPC", Name: "NTPC", Sector: "Utilities", BasePrice: 360, Vol: 0.24, Drift: 0.11},
	{Ticker: "ONGC", Name: "Oil & Natural Gas Corp", Sector: "Energy", BasePrice: 275, Vol: 0.30, Drift: 0.10},
	{Ticker: "POWERGRID", Name: "Power Grid Corp", Sector: "Utilities", BasePrice: 320, Vol: 0.22, Drift: 0.09},
	{Ticker: "RELIANCE", Name: "Reliance Industries", Sector: "Energy", BasePrice: 2890, Vol: 0.24, Drift: 0.11},
	{Ticker: "SBILIFE", Name: "SBI Life Insurance", Sector: "Financials", BasePrice: 1600, Vol: 0.22, Drift: 0.10},
	{Ticker: "SHRIRAMFIN", Name: "Shriram Finance", Sector: "Financials", BasePrice: 630, Vol: 0.28, Drift: 0.11},
	{Ticker: "SBIN", Name: "State Bank of India", Sector: "Financials", BasePrice: 820, Vol: 0.28, Drift: 0.12},
	{Ticker: "SUNPHARMA", Name: "Sun Pharma", Sector: "Pharma", BasePrice: 1720, Vol: 0.24, Drift: 0.11},
	{Ticker: "TCS", Name: "Tata Consultancy Services", Sector: "IT", BasePrice: 3980, Vol: 0.22, Drift: 0.09},
	{Ticker: "TATACONSUM", Name: "Tata Consumer Products", Sector: "FMCG", BasePrice: 1000, Vol: 0.24, Drift: 0.11},
	{Ticker: "TMPV", Name: "Tata Motors Passenger Vehicles", Sector: "Auto", BasePrice: 600, Vol: 0.34, Drift: 0.14},
	{Ticker: "TATASTEEL", Name: "Tata Steel", Sector: "Materials", BasePrice: 148, Vol: 0.34, Drift: 0.08},
	{Ticker: "TECHM", Name: "Tech Mahindra", Sector: "IT", BasePrice: 1600, Vol: 0.26, Drift: 0.09},
	{Ticker: "TITAN", Name: "Titan Company", Sector: "Consumer", BasePrice: 3420, Vol: 0.28, Drift: 0.14},
	{Ticker: "TRENT", Name: "Trent", Sector: "Consumer", BasePrice: 5500, Vol: 0.36, Drift: 0.20},
	{Ticker: "ULTRACEMCO", Name: "UltraTech Cement", Sector: "Materials", BasePrice: 11200, Vol: 0.24, Drift: 0.12},
	{Ticker: "WIPRO", Name: "Wipro", Sector: "IT", BasePrice: 540, Vol: 0.26, Drift: 0.06},

	// Not a NIFTY 50 constituent -- see this var's doc comment above for why
	// it's here anyway. BasePrice/Vol/Drift match AssetGold's entry in
	// assets.go exactly (same real instrument), so the synthetic fallback
	// agrees with itself regardless of which code path asks for it.
	{Ticker: AssetGold, Name: "Nippon India ETF Gold BeES", Sector: "Commodities", BasePrice: 117, Vol: 0.15, Drift: 0.12, IsETF: true},

	// Same reasoning as AssetGold immediately above, for the same reason:
	// this makes SILVERBEES reachable by any per-stock strategy's own
	// watchlist/ResolveUniverse path, not just the fixed asset-class sleeve
	// gold_silver_vol_target.go uses it for. BasePrice/Vol/Drift match
	// AssetSilver's entry in assets.go exactly.
	{Ticker: AssetSilver, Name: "Nippon India ETF Silver BeES", Sector: "Commodities", BasePrice: 207, Vol: 0.28, Drift: 0.10, IsETF: true},
}

var SymbolMap map[string]Symbol

func init() {
	SymbolMap = make(map[string]Symbol)
	for _, s := range NSESymbols {
		SymbolMap[s.Ticker] = s
	}
}

// Tickers returns just the ticker strings, in declaration order -- the
// universe the market data collector keeps current (see internal/marketfeed).
func Tickers() []string {
	out := make([]string, 0, len(NSESymbols))
	for _, s := range NSESymbols {
		out = append(out, s.Ticker)
	}
	return out
}

// CollectorSymbols is the full set of tickers the background feed
// (internal/marketfeed) should poll: every NSESymbols ticker, every
// asset-class FeedSymbol, and every signal-only ReferenceSeries key,
// deduplicated. Kept as one function rather than letting each caller in
// cmd/api/main.go concatenate Tickers() and AssetFeedSymbols() itself,
// because as of GOLDBEES those two lists now overlap (AssetGold's Key and one
// NSESymbols ticker are the same real instrument -- see NSESymbols' doc
// comment) -- an un-deduplicated concatenation would poll it twice every
// cycle for identical data, wasting a call against the collector's fixed
// daily budget for nothing.
//
// The reference keys being in here is what gets them collected AND deep-
// backfilled (cmd/api/main.go feeds this same list to marketfeed.DeepBackfill),
// which matters because GlobalCueGap wants years of US history to be worth
// deploying, not the ~300-bar rolling window the routine poll keeps. Note the
// collector only runs during NSE hours, when the US cash session is shut --
// that's harmless and in fact exactly right: it means the US bar on hand
// during an Indian session is always the previous US session's COMPLETED one.
func CollectorSymbols() []string {
	seen := make(map[string]bool, len(NSESymbols)+len(AssetClasses)+len(ReferenceSeriesList))
	out := make([]string, 0, len(NSESymbols)+len(AssetClasses)+len(ReferenceSeriesList))
	add := func(sym string) {
		if sym == "" || seen[sym] {
			return
		}
		seen[sym] = true
		out = append(out, sym)
	}
	for _, s := range NSESymbols {
		add(s.Ticker)
	}
	for _, sym := range AssetFeedSymbols() {
		add(sym)
	}
	for _, key := range ReferenceSeriesKeys() {
		add(key)
	}
	return out
}

func mulberry32(seed uint32) func() float64 {
	return func() float64 {
		seed = seed + 0x6d2b79f5
		var t uint32 = seed
		t = (t ^ (t >> 15)) * (t | 1)
		t ^= t + (t^(t>>7))*(t|61)
		return float64((t ^ (t >> 14))) / 4294967296.0
	}
}

func hashStr(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return h
}

func PriceAt(ticker string, ts int64) float64 {
	sym, ok := SymbolMap[ticker]
	if !ok {
		return 0
	}

	epoch := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano() / int64(time.Millisecond)
	dt := float64(ts-epoch) / (1000 * 60 * 60 * 24)
	if dt < 0 {
		dt = 0
	}

	regime := math.Sin((dt/90)*math.Pi*2) * 0.4
	drift := sym.Drift * (1 + regime)

	rand1 := mulberry32(hashStr(ticker) ^ uint32(ts/(1000*60*5)))
	steps := int(math.Min(2000, math.Max(1, math.Floor(dt*4))))
	logp := math.Log(sym.BasePrice)
	stepDays := dt / float64(steps)
	stepYear := stepDays / 252
	rand2 := mulberry32(hashStr(ticker))

	for i := 0; i < steps; i++ {
		u1 := math.Max(1e-9, rand2())
		u2 := rand2()
		z := math.Sqrt(-2*math.Log(u1)) * math.Cos(2*math.Pi*u2)
		logp += (drift-0.5*sym.Vol*sym.Vol)*stepYear + sym.Vol*math.Sqrt(stepYear)*z
	}

	jitter := (rand1() - 0.5) * sym.Vol * 0.05
	price := math.Exp(logp) * (1 + jitter)

	return math.Max(1, price)
}

type Candle struct {
	Ts     int64   `json:"ts"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume int64   `json:"volume"`
}

func GetCandles(ticker string, count int, intervalMs int64) []Candle {
	now := time.Now().UnixNano() / int64(time.Millisecond)
	out := make([]Candle, 0, count)

	randVol := mulberry32(hashStr(ticker) ^ uint32(now/(1000*60*60*24)))

	for i := count - 1; i >= 0; i-- {
		ts := now - int64(i)*intervalMs
		closePrice := PriceAt(ticker, ts)
		openPrice := PriceAt(ticker, ts-intervalMs)

		highPrice := math.Max(openPrice, closePrice) * (1 + randVol()*0.003)
		lowPrice := math.Min(openPrice, closePrice) * (1 - randVol()*0.003)
		vol := int64(500000 + randVol()*500000)

		out = append(out, Candle{
			Ts:     ts,
			Open:   openPrice,
			High:   highPrice,
			Low:    lowPrice,
			Close:  closePrice,
			Volume: vol,
		})
	}
	return out
}
