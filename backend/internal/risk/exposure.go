package risk

import (
	"flowtrade/internal/config"
	"flowtrade/internal/marketdata"
	"fmt"
)

// ExposureHeadroom is what Steps 6-7 actually compute: not a pass/fail on a
// specific trade size (sizing hasn't happened yet -- it's Step 11), but how
// much MORE notional could legitimately be added right now, given current
// portfolio state. The sizing stage then caps its own output to whatever
// headroom survives all of Steps 6-10, and Step 12 re-checks the final,
// sized number as a backstop. This mirrors the research doc's own stated
// reason for ordering sizing last (Section 12.3, point 5).
type ExposureHeadroom struct {
	MaxAdditionalNotional float64
	Reason                string
}

// CheckExposure implements Section 12.2 Steps 6-7: portfolio-wide capital
// allocation, cash reserve floor, 0x leverage, single-position limit, max
// open positions (Step 6, account-wide/broadest scope first), then sector
// exposure (Step 7, narrower). Returns approved=false only when there is
// currently zero room for ANY additional exposure to this symbol/sector --
// not a specific proposed size, which is deliberately not known yet.
func CheckExposure(req EvalRequest, universe []marketdata.Symbol) (approved bool, headroom ExposureHeadroom, stageReason string) {
	rs := req.RiskSettings
	portfolioValue := req.Portfolio.Cash + req.Portfolio.EquityValue
	if portfolioValue <= 0 {
		return false, ExposureHeadroom{}, "Portfolio has no capital allocated"
	}

	// 0x leverage, hard: cash should never go negative under correct sizing,
	// but this is checked explicitly and independently rather than only
	// emerging as a side effect of the other checks (Section 3/13's
	// governing rule: leverage defaults to 0x and is never silently enabled).
	if req.Portfolio.Cash < 0 {
		return false, ExposureHeadroom{}, "Account is carrying negative cash (implied leverage) -- blocked; FlowTrade does not permit borrowed capital"
	}

	// Cash reserve floor.
	cashFloor := portfolioValue * (rs.CashReservePct / 100)
	availableAboveFloor := req.Portfolio.Cash - cashFloor
	if availableAboveFloor <= 0 {
		return false, ExposureHeadroom{}, fmt.Sprintf("Cash reserve floor of %.1f%% would be breached -- no capital available for new positions", rs.CashReservePct)
	}

	// Max open positions (only relevant when this would be a brand-new symbol).
	// See config.RiskUnlimitedOpenPositions's doc comment for why this gate
	// is currently disabled platform-wide rather than raised per profile.
	_, alreadyHeld := req.CurrentPositions[req.Signal.Symbol]
	if !alreadyHeld && !config.AppConfig.RiskUnlimitedOpenPositions && rs.MaxOpenPositions > 0 {
		openCount := len(req.CurrentPositions)
		if openCount >= rs.MaxOpenPositions {
			return false, ExposureHeadroom{}, fmt.Sprintf("Maximum open positions (%d) already reached", rs.MaxOpenPositions)
		}
	}

	// Single-position limit (headroom for MORE of this specific symbol).
	maxPositionNotional := portfolioValue * (rs.MaxPositionPct / 100)
	currentSymbolNotional := currentNotional(req)
	positionHeadroom := maxPositionNotional - currentSymbolNotional
	if positionHeadroom <= 0 {
		return false, ExposureHeadroom{}, fmt.Sprintf("Single-position limit of %.1f%% of portfolio already reached for %s", rs.MaxPositionPct, req.Signal.Symbol)
	}

	// Per-automation single-position limit (added 2026-09-12) -- see
	// MaxPositionPctOfCapital's own doc comment on models.RiskSetting for
	// why this exists ALONGSIDE the whole-account check above rather than
	// instead of it: that one is deliberately account-wide (stops the same
	// symbol being stacked past a real limit across several automations),
	// which means on its own it does nothing to stop ONE automation sizing
	// past its own stated risk_config when the user's total account is
	// larger than that automation's capital slice. Disabled (0, the
	// default) leaves this exactly as it was. Scoped to THIS automation's
	// own notional in the symbol (automationNotional), not the blended
	// cross-automation figure currentSymbolNotional uses above -- the whole
	// point is bounding what THIS automation itself has committed.
	if rs.MaxPositionPctOfCapital > 0 {
		maxPositionOfCapital := req.Automation.Capital * (rs.MaxPositionPctOfCapital / 100)
		ownSymbolNotional := automationNotional(req)
		ownHeadroom := maxPositionOfCapital - ownSymbolNotional
		if ownHeadroom <= 0 {
			return false, ExposureHeadroom{}, fmt.Sprintf("Per-automation single-position limit of %.1f%% of this automation's own capital already reached for %s", rs.MaxPositionPctOfCapital, req.Signal.Symbol)
		}
		if ownHeadroom < positionHeadroom {
			positionHeadroom = ownHeadroom
		}
	}

	// Max capital allocation headroom (account-wide).
	maxDeployable := portfolioValue * 0.95 // 5% minimum always reserved above any configured floor, as an absolute backstop
	if rs.CashReservePct > 5 {
		maxDeployable = portfolioValue * (1 - rs.CashReservePct/100)
	}
	currentlyDeployed := portfolioValue - req.Portfolio.Cash
	allocationHeadroom := maxDeployable - currentlyDeployed
	if allocationHeadroom <= 0 {
		return false, ExposureHeadroom{}, "Maximum portfolio capital allocation already reached"
	}

	// Sector exposure (Step 7 -- narrower than the account-wide checks above).
	sectorHeadroom := allocationHeadroom // no additional cap unless we can classify the symbol's sector
	sym := findSymbol(universe, req.Signal.Symbol)
	if sym != nil && sym.Sector != "" {
		sectorNotional := sectorNotionalHeld(req, universe, sym.Sector)
		maxSectorNotional := portfolioValue * (rs.MaxSectorPct / 100)
		room := maxSectorNotional - sectorNotional
		if room <= 0 {
			return false, ExposureHeadroom{}, fmt.Sprintf("Maximum sector allocation of %.1f%% already reached for %s", rs.MaxSectorPct, sym.Sector)
		}
		sectorHeadroom = room
	}

	final := min4(positionHeadroom, allocationHeadroom, sectorHeadroom, availableAboveFloor)
	return true, ExposureHeadroom{MaxAdditionalNotional: final, Reason: "Portfolio, position, and sector exposure within limits"}, "Portfolio, position, and sector exposure within limits"
}

func currentNotional(req EvalRequest) float64 {
	pos, ok := req.CurrentPositions[req.Signal.Symbol]
	if !ok {
		return 0
	}
	return pos.Qty * PriceFor(req)
}

// automationNotional is currentNotional scoped to what THIS automation
// itself bought, reconstructed from its own trade history (see HeldLots),
// rather than the blended position a symbol held by more than one
// automation actually has on record.
//
// Positions are shared per (portfolio, symbol) by design -- one row, one
// blended qty, however many automations have traded it (see
// engine.exitableSymbols' own doc comment). That's the right model for the
// exposure/correlation/volatility/budget checks in validateIncrease, which
// are about how much risk the WHOLE account is carrying and must see every
// automation's contribution. It is the WRONG number for deciding whether
// THIS signal is even a buy or a sell, or how much to sell: comparing this
// automation's own target weight against a position inflated by another
// automation's shares can flip a genuine "add to my own position" signal
// into a spurious "sell" one, and -- the reported symptom this exists to
// fix -- can size an exit larger than what this automation ever bought,
// closing out shares a different automation is still holding. See
// Validate's use of this vs currentNotional for exactly where each belongs.
func automationNotional(req EvalRequest) float64 {
	lots := req.heldLots
	if !req.heldLotsLoaded {
		lots = HeldLots(req.Automation.ID)
	}
	lot, ok := lots[req.Signal.Symbol]
	if !ok {
		return 0
	}
	return lot.Qty * PriceFor(req)
}

func sectorNotionalHeld(req EvalRequest, universe []marketdata.Symbol, sector string) float64 {
	bySymbol := map[string]string{}
	for _, s := range universe {
		bySymbol[s.Ticker] = s.Sector
	}
	var total float64
	for symbol, pos := range req.CurrentPositions {
		if bySymbol[symbol] != sector {
			continue
		}
		total += pos.Qty * priceForSymbol(req, symbol)
	}
	return total
}

func findSymbol(universe []marketdata.Symbol, ticker string) *marketdata.Symbol {
	for i := range universe {
		if universe[i].Ticker == ticker {
			return &universe[i]
		}
	}
	return nil
}

func min4(a, b, c, d float64) float64 {
	m := a
	if b < m {
		m = b
	}
	if c < m {
		m = c
	}
	if d < m {
		m = d
	}
	return m
}
