package risk

import (
	"fmt"
	"ruleforge/internal/marketdata"
)

// MaxAnnualizedVolatilityPct is the MVP volatility filter ceiling (Section
// 6.2's binary on/off gate, distinct from volatility-scaled sizing). Not yet
// exposed as a per-profile configurable field -- see the integration summary
// for why this is a reasonable MVP simplification rather than an oversight.
const MaxAnnualizedVolatilityPct = 80.0

// CheckVolatility implements Section 12.2 Step 9 (Section 6): a precondition
// that suppresses new entries once a symbol's trailing realized volatility
// exceeds a defined ceiling. Distinct from ATR/Volatility position SIZING
// (Section 2.6-2.7, Step 11) -- this is a binary gate, not a size adjustment.
//
// NOT implemented (Phase 2, Section 8/15.3): India VIX-based regime
// detection and a portfolio-wide risk-budget multiplier. This MVP version
// checks only the proposed symbol's own trailing volatility.
func CheckVolatility(req EvalRequest) (approved bool, annualizedVolPct float64, reason string) {
	if marketdata.IsAssetKey(req.Signal.Symbol) {
		return true, 0, "" // asset-class sleeves (e.g. gold, liquid funds) aren't subject to the equity volatility filter
	}
	candles, ok := req.UniverseCandles[req.Signal.Symbol]
	if !ok || len(candles) < 30 {
		return true, 0, "" // not enough history -- fail open
	}
	vol := marketdata.AnnualizedVolatility(marketdata.Closes(candles), 252)
	if vol > MaxAnnualizedVolatilityPct {
		return false, vol, fmt.Sprintf("%s's trailing annualized volatility of %.0f%% exceeds the %.0f%% ceiling for new entries", req.Signal.Symbol, vol, MaxAnnualizedVolatilityPct)
	}
	return true, vol, "Volatility within acceptable bounds"
}
