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
}

var NSESymbols = []Symbol{
	{Ticker: "RELIANCE", Name: "Reliance Industries", Sector: "Energy", BasePrice: 2890, Vol: 0.24, Drift: 0.11},
	{Ticker: "TCS", Name: "Tata Consultancy Services", Sector: "IT", BasePrice: 3980, Vol: 0.22, Drift: 0.09},
	{Ticker: "INFY", Name: "Infosys", Sector: "IT", BasePrice: 1780, Vol: 0.24, Drift: 0.08},
	{Ticker: "HDFCBANK", Name: "HDFC Bank", Sector: "Financials", BasePrice: 1620, Vol: 0.20, Drift: 0.10},
	{Ticker: "ICICIBANK", Name: "ICICI Bank", Sector: "Financials", BasePrice: 1240, Vol: 0.22, Drift: 0.14},
	{Ticker: "SBIN", Name: "State Bank of India", Sector: "Financials", BasePrice: 820, Vol: 0.28, Drift: 0.12},
	{Ticker: "ITC", Name: "ITC Ltd.", Sector: "FMCG", BasePrice: 460, Vol: 0.18, Drift: 0.09},
	{Ticker: "LT", Name: "Larsen & Toubro", Sector: "Industrials", BasePrice: 3650, Vol: 0.26, Drift: 0.13},
	{Ticker: "AXISBANK", Name: "Axis Bank", Sector: "Financials", BasePrice: 1160, Vol: 0.26, Drift: 0.10},
	{Ticker: "KOTAKBANK", Name: "Kotak Mahindra Bank", Sector: "Financials", BasePrice: 1780, Vol: 0.22, Drift: 0.08},
	{Ticker: "BHARTIARTL", Name: "Bharti Airtel", Sector: "Telecom", BasePrice: 1560, Vol: 0.24, Drift: 0.15},
	{Ticker: "ASIANPAINT", Name: "Asian Paints", Sector: "Consumer", BasePrice: 2870, Vol: 0.22, Drift: 0.06},
	{Ticker: "MARUTI", Name: "Maruti Suzuki", Sector: "Auto", BasePrice: 12400, Vol: 0.28, Drift: 0.11},
	{Ticker: "TITAN", Name: "Titan Company", Sector: "Consumer", BasePrice: 3420, Vol: 0.28, Drift: 0.14},
	{Ticker: "WIPRO", Name: "Wipro", Sector: "IT", BasePrice: 540, Vol: 0.26, Drift: 0.06},
	{Ticker: "HCLTECH", Name: "HCL Technologies", Sector: "IT", BasePrice: 1620, Vol: 0.24, Drift: 0.10},
	{Ticker: "ADANIENT", Name: "Adani Enterprises", Sector: "Conglomerate", BasePrice: 2980, Vol: 0.42, Drift: 0.15},
	{Ticker: "TATAMOTORS", Name: "Tata Motors", Sector: "Auto", BasePrice: 970, Vol: 0.34, Drift: 0.16},
	{Ticker: "SUNPHARMA", Name: "Sun Pharma", Sector: "Pharma", BasePrice: 1720, Vol: 0.24, Drift: 0.11},
	{Ticker: "BAJFINANCE", Name: "Bajaj Finance", Sector: "Financials", BasePrice: 7180, Vol: 0.28, Drift: 0.09},
	{Ticker: "NESTLEIND", Name: "Nestle India", Sector: "FMCG", BasePrice: 2380, Vol: 0.18, Drift: 0.08},
	{Ticker: "ULTRACEMCO", Name: "UltraTech Cement", Sector: "Materials", BasePrice: 11200, Vol: 0.24, Drift: 0.12},
	{Ticker: "ONGC", Name: "Oil & Natural Gas Corp", Sector: "Energy", BasePrice: 275, Vol: 0.30, Drift: 0.10},
	{Ticker: "POWERGRID", Name: "Power Grid Corp", Sector: "Utilities", BasePrice: 320, Vol: 0.22, Drift: 0.09},
	{Ticker: "NTPC", Name: "NTPC", Sector: "Utilities", BasePrice: 360, Vol: 0.24, Drift: 0.11},
	{Ticker: "JSWSTEEL", Name: "JSW Steel", Sector: "Materials", BasePrice: 940, Vol: 0.32, Drift: 0.10},
	{Ticker: "TATASTEEL", Name: "Tata Steel", Sector: "Materials", BasePrice: 148, Vol: 0.34, Drift: 0.08},
	{Ticker: "COALINDIA", Name: "Coal India", Sector: "Energy", BasePrice: 415, Vol: 0.28, Drift: 0.10},
	{Ticker: "HDFCLIFE", Name: "HDFC Life Insurance", Sector: "Financials", BasePrice: 685, Vol: 0.24, Drift: 0.09},
	{Ticker: "DIVISLAB", Name: "Divi's Laboratories", Sector: "Pharma", BasePrice: 5240, Vol: 0.26, Drift: 0.10},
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
