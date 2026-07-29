package risk

import (
	"flowtrade/internal/marketdata"
)

// PriceFor returns the price this evaluation should reason about: the most
// recent real close carried in req.UniverseCandles for the symbol.
//
// Every stage in this package used to call marketdata.PriceAtAny, which is
// the synthetic GBM generator (see internal/marketdata/market.go) -- so
// position sizing, exposure headroom and the stop-loss sanity check were all
// computed against fabricated prices even once the candles feeding the
// strategies became real. That mismatch matters most in sizing.go: a
// quantity derived from an invented price, then filled at a real one, is
// wrong by whatever the two happen to differ by.
//
// The candles are already threaded through EvalRequest for the correlation
// and volatility stages, so this needs no new plumbing. The synthetic
// fallback remains only for symbols with no stored bars at all (asset-class
// proxies on a cold boot); when that happens the caller still gets a usable
// number rather than a hard zero that would reject the signal outright.
func PriceFor(req EvalRequest) float64 {
	return priceForSymbol(req, req.Signal.Symbol)
}

// priceForSymbol is the same lookup for a symbol other than the one being
// evaluated -- used when totalling exposure across every held position.
func priceForSymbol(req EvalRequest, symbol string) float64 {
	if candles, ok := req.UniverseCandles[symbol]; ok && len(candles) > 0 {
		if close := candles[len(candles)-1].Close; close > 0 {
			return close
		}
	}
	return marketdata.PriceAtAny(symbol, req.Now.UnixMilli())
}
