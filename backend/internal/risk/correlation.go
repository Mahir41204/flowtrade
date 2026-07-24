package risk

import (
	"fmt"
	"ruleforge/internal/marketdata"
)

// CheckCorrelation implements Section 12.2 Step 8 (Section 7): the
// pairwise-correlation-threshold approach the doc recommends as the
// MVP/Phase-1-appropriate simplification of full covariance-based portfolio
// construction (Section 7.4) -- rejects a new position if it would push the
// count of already-held positions above rs.CorrelationThreshold pairwise
// correlation with the proposed symbol beyond rs.MaxCorrelatedPositions.
//
// Officially Section 15.2 (Phase 1), not Section 15.1 (MVP) -- included here
// anyway because the correlation math is cheap given candle data the engine
// already holds in memory for this tick, and it's one of the master
// prompt's explicitly named validator categories. NOT implemented: PCA-based
// factor decomposition (genuinely Phase 3, Section 7.3/7.4).
func CheckCorrelation(req EvalRequest) (approved bool, reason string) {
	rs := req.RiskSettings
	threshold := rs.CorrelationThreshold
	maxCorrelated := rs.MaxCorrelatedPositions
	if threshold <= 0 || maxCorrelated <= 0 {
		return true, "" // not configured -- fail open rather than block on a missing setting
	}
	if marketdata.IsAssetKey(req.Signal.Symbol) {
		return true, "" // correlation limits are scoped to the equity universe, not the multi-asset-class sleeves
	}

	candidateCandles, ok := req.UniverseCandles[req.Signal.Symbol]
	if !ok {
		return true, ""
	}
	candidateReturns := marketdata.DailyReturns(marketdata.Closes(candidateCandles), 90)
	if len(candidateReturns) < 10 {
		return true, "" // not enough history to estimate correlation reliably -- fail open, don't block on a data gap
	}

	correlatedCount := 0
	for symbol := range req.CurrentPositions {
		if symbol == req.Signal.Symbol || marketdata.IsAssetKey(symbol) {
			continue
		}
		heldCandles, ok := req.UniverseCandles[symbol]
		if !ok {
			continue
		}
		heldReturns := marketdata.DailyReturns(marketdata.Closes(heldCandles), 90)
		corr := marketdata.PearsonCorrelation(candidateReturns, heldReturns)
		if corr >= threshold {
			correlatedCount++
		}
	}

	if correlatedCount >= maxCorrelated {
		return false, fmt.Sprintf("Adding %s would bring the number of positions correlated above %.2f to %d, exceeding the limit of %d simultaneously-held correlated positions", req.Signal.Symbol, threshold, correlatedCount+1, maxCorrelated)
	}
	return true, "Correlation exposure within limits"
}
