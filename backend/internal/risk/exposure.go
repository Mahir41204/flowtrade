package risk

import (
	"fmt"
	"ruleforge/internal/marketdata"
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
		return false, ExposureHeadroom{}, "Account is carrying negative cash (implied leverage) -- blocked; RuleForge does not permit borrowed capital"
	}

	// Cash reserve floor.
	cashFloor := portfolioValue * (rs.CashReservePct / 100)
	availableAboveFloor := req.Portfolio.Cash - cashFloor
	if availableAboveFloor <= 0 {
		return false, ExposureHeadroom{}, fmt.Sprintf("Cash reserve floor of %.1f%% would be breached -- no capital available for new positions", rs.CashReservePct)
	}

	// Max open positions (only relevant when this would be a brand-new symbol).
	_, alreadyHeld := req.CurrentPositions[req.Signal.Symbol]
	if !alreadyHeld && rs.MaxOpenPositions > 0 {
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
	price := marketdata.PriceAtAny(req.Signal.Symbol, req.Now.UnixMilli())
	return pos.Qty * price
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
		price := marketdata.PriceAtAny(symbol, req.Now.UnixMilli())
		total += pos.Qty * price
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
