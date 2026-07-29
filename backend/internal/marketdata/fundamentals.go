package marketdata

// -----------------------------------------------------------------------------
// SIMULATED FUNDAMENTALS — READ THIS BEFORE TOUCHING PRODUCTION DATA
// -----------------------------------------------------------------------------
// FlowTrade's market data pipeline is entirely synthetic (see market.go) — there
// is no real broker or data-vendor connection yet. Two of the ten marketplace
// strategies (Magic Formula and Piotroski F-Score) are fundamentals-driven, not
// price-driven, so they cannot run at all without *some* set of financial-
// statement numbers to rank against.
//
// Rather than fake the strategies' OUTPUT (hardcoded CAGR/Sharpe on a card),
// this file generates a deterministic, internally-consistent set of INPUT
// numbers per symbol — plausible EBIT, enterprise value components, and the
// nine raw Piotroski signals — seeded so they're stable across restarts. The
// ranking math in strategies.go then runs for real against these numbers.
//
// This is still a simulation. Before this strategy touches real capital, the
// FundamentalsMap below must be replaced with an actual fundamental-data feed
// (e.g. screener.in / Tijori / a licensed data vendor, or the NSE/BSE corporate
// filings themselves) — see FlowTrade_Post_Validation_Roadmap.md, Phase 0.
// -----------------------------------------------------------------------------

type Fundamentals struct {
	Ticker string

	// Magic Formula inputs (Strategy 5)
	MarketCapCr         float64 // ₹ crore
	TotalDebtCr         float64
	CashCr              float64
	EBITCr              float64 // annual EBIT
	NetWorkingCapitalCr float64
	NetFixedAssetsCr    float64

	// Piotroski F-Score raw inputs (Strategy 6) — current year vs prior year
	NetIncomeCr                float64
	TotalAssetsCr              float64
	PriorTotalAssetsCr         float64
	OperatingCashFlowCr        float64
	ROAPrior                   float64 // prior-year Return on Assets, precomputed for the YoY comparison
	LongTermDebtCr             float64
	PriorLongTermDebtCr        float64
	CurrentAssetsCr            float64
	CurrentLiabilitiesCr       float64
	PriorCurrentRatio          float64
	SharesOutstandingChangePct float64 // >0 means dilution in the past year
	GrossMarginPct             float64
	PriorGrossMarginPct        float64
	AssetTurnover              float64
	PriorAssetTurnover         float64

	BookToMarket float64 // book value / market cap — higher = "cheaper"; drives the value-universe pre-filter for Piotroski
}

var FundamentalsMap map[string]Fundamentals

func init() {
	FundamentalsMap = make(map[string]Fundamentals)
	for _, s := range NSESymbols {
		if s.IsETF {
			// An ETF has no EBIT, book value, or Piotroski signals of its
			// own to fabricate -- MagicFormula and PiotroskiFScoreStrategy
			// already skip any ticker absent from this map, so simply not
			// generating an entry is what makes both correctly abstain on
			// it rather than ranking it against invented company financials.
			continue
		}
		FundamentalsMap[s.Ticker] = generateFundamentals(s)
	}
}

// rngFor gives each (ticker, field) pair its own independent, stable
// pseudo-random draw in [0,1) — reusing the mulberry32/hashStr generators
// already defined in market.go so no new PRNG dependency is introduced.
func rngFor(ticker, field string) float64 {
	gen := mulberry32(hashStr(ticker + "::" + field))
	return gen()
}

func generateFundamentals(s Symbol) Fundamentals {
	t := s.Ticker

	// Rough market cap tier derived from the existing simulated share price,
	// so bigger/more expensive "stocks" don't randomly end up with tiny caps.
	shares := 150 + rngFor(t, "shares")*350 // crore shares outstanding, illustrative
	marketCap := s.BasePrice * shares

	// Financials/utilities get a distinct capital-structure profile (higher
	// leverage is normal for banks/NBFCs) so the Magic Formula's explicit
	// sector exclusion has a real reason to exist rather than being cosmetic.
	isFinancial := s.Sector == "Financials"
	isUtility := s.Sector == "Utilities"

	debtToCapRatio := 0.15 + rngFor(t, "debt")*0.35
	if isFinancial || isUtility {
		debtToCapRatio = 0.55 + rngFor(t, "debt")*0.35
	}
	totalDebt := marketCap * debtToCapRatio
	cash := marketCap * (0.03 + rngFor(t, "cash")*0.12)

	ebitMargin := 0.10 + rngFor(t, "ebitmargin")*0.22
	revenue := marketCap * (0.35 + rngFor(t, "revmult")*0.9)
	ebit := revenue * ebitMargin

	nwc := revenue * (0.08 + rngFor(t, "nwc")*0.18)
	nfa := revenue * (0.25 + rngFor(t, "nfa")*0.45)

	totalAssets := marketCap * (0.6 + rngFor(t, "assets")*0.8)
	priorTotalAssets := totalAssets * (0.88 + rngFor(t, "assetgrowth")*0.2)
	netIncome := ebit * (0.55 + rngFor(t, "niratio")*0.3)
	roaPrior := (netIncome * (0.85 + rngFor(t, "roaprior")*0.3)) / priorTotalAssets

	ltDebt := totalDebt * (0.5 + rngFor(t, "ltdebtshare")*0.4)
	priorLtDebt := ltDebt * (0.9 + rngFor(t, "ltdebtchg")*0.25) // >1.0 prior means debt has come down YoY

	currentAssets := totalAssets * (0.3 + rngFor(t, "ca")*0.25)
	currentLiabilities := currentAssets / (1.1 + rngFor(t, "clratio")*0.6)
	priorCurrentRatio := (currentAssets / currentLiabilities) * (0.85 + rngFor(t, "priorcr")*0.3)

	sharesChangePct := (rngFor(t, "dilution") - 0.6) * 10 // skewed toward small/no dilution, occasionally negative (buybacks)

	grossMargin := ebitMargin + 0.08 + rngFor(t, "gm")*0.15
	priorGrossMargin := grossMargin * (0.9 + rngFor(t, "priorgm")*0.2)

	assetTurnover := revenue / totalAssets
	priorAssetTurnover := (revenue * (0.9 + rngFor(t, "priorrev")*0.15)) / priorTotalAssets

	bookValue := totalAssets - totalDebt - (totalAssets * 0.1) // crude equity proxy
	bookToMarket := bookValue / marketCap

	return Fundamentals{
		Ticker:                     t,
		MarketCapCr:                marketCap,
		TotalDebtCr:                totalDebt,
		CashCr:                     cash,
		EBITCr:                     ebit,
		NetWorkingCapitalCr:        nwc,
		NetFixedAssetsCr:           nfa,
		NetIncomeCr:                netIncome,
		TotalAssetsCr:              totalAssets,
		PriorTotalAssetsCr:         priorTotalAssets,
		OperatingCashFlowCr:        netIncome * (1.05 + rngFor(t, "ocf")*0.35), // >NI on average: mild quality tilt, still varies per ticker
		ROAPrior:                   roaPrior,
		LongTermDebtCr:             ltDebt,
		PriorLongTermDebtCr:        priorLtDebt,
		CurrentAssetsCr:            currentAssets,
		CurrentLiabilitiesCr:       currentLiabilities,
		PriorCurrentRatio:          priorCurrentRatio,
		SharesOutstandingChangePct: sharesChangePct,
		GrossMarginPct:             grossMargin * 100,
		PriorGrossMarginPct:        priorGrossMargin * 100,
		AssetTurnover:              assetTurnover,
		PriorAssetTurnover:         priorAssetTurnover,
		BookToMarket:               bookToMarket,
	}
}

func (f Fundamentals) EnterpriseValue() float64 {
	return f.MarketCapCr + f.TotalDebtCr - f.CashCr
}

// EarningsYield = EBIT / EV — Magic Formula factor 1 ("how cheap").
func (f Fundamentals) EarningsYield() float64 {
	ev := f.EnterpriseValue()
	if ev <= 0 {
		return 0
	}
	return f.EBITCr / ev
}

// ReturnOnCapital = EBIT / (Net Working Capital + Net Fixed Assets) —
// Magic Formula factor 2 ("how good the business is").
func (f Fundamentals) ReturnOnCapital() float64 {
	capitalEmployed := f.NetWorkingCapitalCr + f.NetFixedAssetsCr
	if capitalEmployed <= 0 {
		return 0
	}
	return f.EBITCr / capitalEmployed
}

// PiotroskiFScore computes the classic 0-9 accounting health score from the
// nine binary signals described in the research doc. Returns the score plus
// a human-readable breakdown for the explainability requirement.
func (f Fundamentals) PiotroskiFScore() (int, []string) {
	score := 0
	var passed []string

	roa := f.NetIncomeCr / f.TotalAssetsCr
	if roa > 0 {
		score++
		passed = append(passed, "Positive ROA")
	}
	if f.OperatingCashFlowCr > 0 {
		score++
		passed = append(passed, "Positive operating cash flow")
	}
	if roa > f.ROAPrior {
		score++
		passed = append(passed, "ROA improving YoY")
	}
	if f.OperatingCashFlowCr > f.NetIncomeCr {
		score++
		passed = append(passed, "Cash flow exceeds net income (quality of earnings)")
	}
	ltDebtToAssets := f.LongTermDebtCr / f.TotalAssetsCr
	priorLtDebtToAssets := f.PriorLongTermDebtCr / f.PriorTotalAssetsCr
	if ltDebtToAssets < priorLtDebtToAssets {
		score++
		passed = append(passed, "Deleveraging (lower LT debt/assets YoY)")
	}
	currentRatio := f.CurrentAssetsCr / f.CurrentLiabilitiesCr
	if currentRatio > f.PriorCurrentRatio {
		score++
		passed = append(passed, "Improving current ratio")
	}
	if f.SharesOutstandingChangePct <= 0 {
		score++
		passed = append(passed, "No dilution in the past year")
	}
	if f.GrossMarginPct > f.PriorGrossMarginPct {
		score++
		passed = append(passed, "Improving gross margin")
	}
	if f.AssetTurnover > f.PriorAssetTurnover {
		score++
		passed = append(passed, "Improving asset turnover")
	}

	return score, passed
}
