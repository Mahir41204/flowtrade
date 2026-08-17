package risk

import (
	"encoding/json"
	"flowtrade/internal/marketdata"
	"math"
)

// SizingModel names the four position-sizing models this MVP implements,
// covering Section 2.11's rank #1-4 (the entire MVP + Phase-1 sizing
// recommendation). Kelly/Fractional Kelly, Equal Risk Contribution, and full
// covariance Risk Parity are Section 2's Phase 2/3/Enterprise models and are
// deliberately not implemented -- see Section 2.4's own conclusion that
// Kelly is "essentially never" appropriate as a direct end-user sizing rule.
type SizingModel string

const (
	SizingFixedRiskPerTrade SizingModel = "fixed_risk_per_trade" // Section 2.3 -- the doc's recommended MVP default (2.12)
	SizingFixedFractional   SizingModel = "fixed_fractional"     // Section 2.2 -- default for no-stop strategies (e.g. Permanent Portfolio)
	SizingATR               SizingModel = "atr"                  // Section 2.6 -- trend/breakout strategies
	SizingVolatility        SizingModel = "volatility"           // Section 2.7 -- diversified multi-instrument strategies
)

// strategyConfig is a minimal, local JSON key/value reader. This duplicates
// the shape (not the business logic) of engine.StrategyConfig -- it can't
// import that package without creating an import cycle (engine imports
// risk), and the Risk Engine being independent of the Strategy Engine is a
// master-prompt requirement, not an accident to route around.
type strategyConfig map[string]interface{}

func parseConfig(raw string) strategyConfig {
	cfg := strategyConfig{}
	if raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	return cfg
}

func (c strategyConfig) str(key, def string) string {
	if v, ok := c[key]; ok {
		if s, ok2 := v.(string); ok2 {
			return s
		}
	}
	return def
}

// ResolveSizingModel reads the strategy's configured sizing model
// (Strategy.Config["sizingModel"]), falling back to Section 2.12's
// recommendation when unset: Fixed Risk Per Trade when the signal carries a
// stop-loss price, Fixed Fractional/Equal-Weight otherwise (the doc's
// explicit guidance for no-stop strategies like Permanent Portfolio).
func ResolveSizingModel(req EvalRequest) SizingModel {
	cfg := parseConfig(req.Automation.Strategy.Config)
	if configured := cfg.str("sizingModel", ""); configured != "" {
		return SizingModel(configured)
	}
	if req.Signal.StopLossPrice != nil {
		return SizingFixedRiskPerTrade
	}
	return SizingFixedFractional
}

// ComputeSize implements Section 12.2 Step 11: computes the position's
// desired TOTAL notional under its resolved sizing model. It does NOT know
// about (or cap against) exposure headroom -- that's deliberate. Headroom
// (Steps 6-10) bounds the INCREMENTAL change needed to reach this total
// (total minus whatever's already held), not the total itself, since a
// position already at 8% moving to a 10% target only needs headroom for the
// extra 2%, not for the full 10%. The pipeline (Validate) computes that
// incremental delta and applies the headroom cap to it.
//
// equity is scoped to THIS AUTOMATION's own allocated capital
// (req.Automation.Capital), not the user's whole-account portfolio value.
// Every sizing model below used to size against
// req.Portfolio.Cash+EquityValue -- the user's entire account across every
// automation they run. For a user whose total account is large relative to
// one automation's capital slice, that computed a risk/ATR/volatility
// budget far bigger than the automation could actually spend: a strategy
// configured for maxSingleWeight/max_position_pct=15% (meant to spread
// ~6-7 positions across ITS OWN capital) could size a single position at
// 50%+ of that automation's allocation, only trimmed down by CheckExposure's
// account-wide headroom (also computed against the whole portfolio, and
// deliberately so -- see pipeline.go's doc comment on Steps 6-10 being
// correctly account-wide for cross-automation concentration limits) and by
// CheckRiskBudget's coarse "don't exceed 100% of my own capital" ceiling,
// neither of which enforces per-trade diversification within one
// automation. Capital is the right substitute: it's the same "this
// automation's own slice" figure CheckRiskBudget/DeployedCapital already
// use, and CreditAutomationCapital already keeps it current with realized
// P&L (a losing automation sizes smaller, a winning one sizes larger, same
// as a trader managing their own sub-account would).
func ComputeSize(req EvalRequest) (totalNotional float64, reason string, model SizingModel) {
	model = ResolveSizingModel(req)
	rs := req.RiskSettings
	equity := req.Automation.Capital
	price := PriceFor(req)
	if price <= 0 || equity <= 0 {
		return 0, "No price or equity available to size against", model
	}

	riskPct := rs.RiskPerTradePct
	if riskPct <= 0 {
		riskPct = 1.0 // Balanced-profile midpoint (Section 13.1) if unset
	}

	var raw float64
	switch model {
	case SizingFixedRiskPerTrade:
		if req.Signal.StopLossPrice == nil {
			// This model needs a stop distance; none was provided. Rather
			// than size against an undefined/zero distance, fall back to
			// Fixed Fractional using the strategy's own suggested weight.
			raw = equity * req.Signal.PreliminaryWeight
			model = SizingFixedFractional
			reason = "No stop-loss price was provided for Fixed Risk Per Trade sizing; used Fixed Fractional instead"
		} else {
			stopDistance := price - *req.Signal.StopLossPrice
			if stopDistance < 0 {
				stopDistance = -stopDistance
			}
			if stopDistance <= 0 {
				raw, reason = 0, "Stop-loss price equals entry price; cannot size a position with zero risk distance"
			} else {
				riskBudget := equity * (riskPct / 100)
				units := riskBudget / stopDistance
				raw = units * price
				reason = "Sized so a move to the stop-loss level equals the configured risk-per-trade percentage of equity"
			}
		}
	case SizingFixedFractional:
		raw = equity * req.Signal.PreliminaryWeight
		reason = "Sized as a fixed fraction of equity per the strategy's own allocation weighting"
	case SizingATR:
		candles := req.UniverseCandles[req.Signal.Symbol]
		atr := marketdata.ATR(candles, 20)
		if atr <= 0 {
			raw, reason = 0, "No ATR available to size against"
		} else {
			const atrStopMultiple = 2.0 // Section 5's standard Turtle-style multiple
			riskBudget := equity * (riskPct / 100)
			units := riskBudget / (atr * atrStopMultiple)
			raw = units * price
			reason = "Sized so a 2xATR adverse move equals the configured risk-per-trade percentage of equity"
		}
	case SizingVolatility:
		candles := req.UniverseCandles[req.Signal.Symbol]
		annualizedVol := marketdata.AnnualizedVolatility(marketdata.Closes(candles), 252)
		if annualizedVol <= 0 {
			raw, reason = 0, "No volatility estimate available to size against"
		} else {
			dailyVolFraction := (annualizedVol / 100) / math.Sqrt(252)
			targetDailyDollarVol := equity * (riskPct / 100)
			raw = targetDailyDollarVol / dailyVolFraction
			reason = "Sized so this position's typical daily P&L swing equals the configured risk-per-trade percentage of equity"
		}
	default:
		raw = equity * req.Signal.PreliminaryWeight
		reason = "Unrecognized sizing model; used Fixed Fractional as a safe default"
		model = SizingFixedFractional
	}

	if raw < 0 {
		raw = 0
	}
	return raw, reason, model
}
