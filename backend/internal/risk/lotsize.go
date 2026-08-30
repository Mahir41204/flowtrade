package risk

import "flowtrade/internal/marketdata"

// lotSizeFor resolves the exchange lot size (in units) for the symbol an
// EvalRequest is about. marketdata.LotSizeFor returns 1 for any cash-equity or
// asset-class symbol, so every non-futures caller of the lot-aware quantity
// helpers behaves exactly as it did with the whole-share helpers.
//
// LotSizeOverride is honoured first, but it is a test-only hook (see its doc
// comment on EvalRequest) -- production requests never set it.
func lotSizeFor(req EvalRequest) float64 {
	if req.LotSizeOverride > 0 {
		return req.LotSizeOverride
	}
	return marketdata.LotSizeFor(req.Signal.Symbol)
}

// lotSizeForManual is the ManualRequest equivalent.
func lotSizeForManual(req ManualRequest) float64 {
	if req.LotSizeOverride > 0 {
		return req.LotSizeOverride
	}
	return marketdata.LotSizeFor(req.Symbol)
}
