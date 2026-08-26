package engine

import (
	"encoding/json"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------
// SHARED STRATEGY PLUMBING
// -----------------------------------------------------------------------------
// This replaces the old category-keyword EvaluateStrategy() function, which
// collapsed 14 marketed strategies into ~4 generic SMA/RSI buckets. Every
// strategy below is dispatched by an explicit EngineKey (see models.Strategy)
// rather than a fuzzy string match on category, and implements the exact rule
// set described in FlowTrade_Strategy_Marketplace_Research.md -- not a
// simplified stand-in for it.
//
// Deliberately NOT built in this pass (see chat response for why): a full
// Initialize/Validate/LoadData/.../Shutdown strategy lifecycle, a YAML/JSON
// strategy DSL, and a dedicated test suite. Each strategy here is a single,
// pure `Evaluate(ctx) -> targets` function -- simpler than the master prompt's
// full interface, but every rule it implements is real and running, which
// matters more at this stage than scaffolding for strategies that don't exist.
// -----------------------------------------------------------------------------

const dayMs int64 = 24 * 60 * 60 * 1000

// DefaultRiskFreeAnnualPct is the short-rate assumption used wherever a
// strategy or a performance statistic needs "what cash earns" -- the
// absolute-momentum hurdle in DualMomentumGEM, and the Sharpe ratio's excess
// return in internal/backtest.
//
// Roughly India's prevailing 91-day T-bill / overnight rate. It is a stated
// assumption rather than a live feed, and both consumers surface it: GEM puts
// it in its own trade explanation, and a backtest lists it in Assumptions.
// Override per strategy with config key "riskFreeAnnualPct".
const DefaultRiskFreeAnnualPct = 6.5

// StrategyConfig is a permissive key/value bag parsed from Strategy.Config
// (jsonb). Every tunable parameter mentioned in the research doc for a given
// strategy is read through here with a sane default, so nothing is hardcoded
// in a way that can't be overridden per-strategy from the database.
type StrategyConfig map[string]interface{}

func ParseStrategyConfig(raw string) StrategyConfig {
	cfg := StrategyConfig{}
	if raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	return cfg
}

func (c StrategyConfig) Float(key string, def float64) float64 {
	if v, ok := c[key]; ok {
		switch t := v.(type) {
		case float64:
			return t
		case int:
			return float64(t)
		}
	}
	return def
}

func (c StrategyConfig) Int(key string, def int) int {
	return int(c.Float(key, float64(def)))
}

func (c StrategyConfig) Bool(key string, def bool) bool {
	if v, ok := c[key]; ok {
		if b, ok2 := v.(bool); ok2 {
			return b
		}
	}
	return def
}

// String reads a string-valued parameter. Used by GlobalCueGap to pick which
// overnight reference series it reads (marketdata.RefUSLargeCap vs
// RefUSTech), which is the first tunable in this app that names something
// rather than sizing it. An empty stored value falls back to def rather than
// being returned as "" -- a blank config entry means "unset", not "look up
// the series named nothing".
func (c StrategyConfig) String(key, def string) string {
	if v, ok := c[key]; ok {
		if s, ok2 := v.(string); ok2 && s != "" {
			return s
		}
	}
	return def
}

// StrategyContext is everything a strategy function needs to make a decision.
// It's built ONCE per tick in engine.go (not once per automation) and reused
// across every automation running that strategy, so 200 users all running
// "Momentum Rotation" don't each recompute the same 30-symbol universe.
type StrategyContext struct {
	Universe         []marketdata.Symbol
	Candles          map[string][]marketdata.Candle // symbol/asset-key -> ~400 daily bars
	CurrentPositions map[string]models.Position
	// Exitable is the set of symbols this automation may CLOSE, which is not
	// the same set as Universe (which governs what it may OPEN). See
	// engine.exitableSymbols: a position stays exitable after the user removes
	// its symbol from the watchlist, because otherwise it becomes permanently
	// stranded -- no stop-loss, no rebalance-out, no way for the strategy that
	// opened it to ever close it.
	Exitable map[string]bool
	Config   StrategyConfig
	Capital  float64 // this automation's allocated capital
	Now      time.Time
}

// CanExit reports whether this strategy may close an existing position in
// symbol. Every exit-cleanup loop below goes through this rather than testing
// universe membership directly.
func (c StrategyContext) CanExit(symbol string) bool {
	if c.Exitable[symbol] {
		return true
	}
	// Fall back to universe membership for callers that don't populate
	// Exitable (the backtest harness, which has no automation to attribute
	// positions to and where every position in the book is by definition this
	// strategy's own).
	return c.Exitable == nil && inUniverse(c.Universe, symbol)
}

// TargetPosition is a strategy's opinion on what weight (0..1, as a fraction
// of the automation's allocated capital) a symbol should have. A weight of 0
// for a currently-held symbol means "exit this position." Symbols not
// mentioned at all are left untouched by the engine.
type TargetPosition struct {
	Symbol        string
	TargetWeight  float64
	StopLossPrice *float64 // set only when this strategy has a natural price-based stop (e.g. Donchian Breakout's ATR stop); read by the Risk Engine's Fixed Risk Per Trade / ATR sizing models (internal/risk/sizing.go), NOT computed against here
	Reason        string
	TriggeredRule string
	// Features are the numeric inputs behind this decision, journalled as-is
	// (see models.StrategyDecision.Features). Reason is prose for a human;
	// this is the same information in a form a later analysis can group and
	// regress on. Optional -- nil where a strategy doesn't report them yet.
	Features map[string]float64
}

// Rebalance cadences, in minutes, at their REAL calendar length.
//
// These were previously compressed-clock analogues from when the engine ran
// against a synthetic price series on an accelerated timeline: "annual"
// meant 480 minutes (8 hours) and "monthly" meant 60. The data underneath is
// now real daily bars, but the constants were never rebased -- so Magic
// Formula, whose own trade explanations say "at the annual rebalance",
// rebalanced three times a day, and every ranking strategy churned its book
// orders of magnitude more often than the research it implements calls for.
// Transaction costs and short-term capital gains are real; trading a
// monthly signal daily is a straightforward way to lose money to both.
//
// Event-driven strategies (RSI(2), the breakout family) keep an interval of
// 0 and are instead paced by pacing.go's defaultMinDecisionMinutes floor.
// That is intentional and not the same as "unbounded": the CURRENT day's
// daily bar keeps updating through the session as the collector refetches it,
// so re-evaluating a stop or an exit intraday genuinely does see new
// information, whereas re-running a monthly cross-sectional ranking does not.
const (
	RebalanceDaily     = 1 * 24 * 60
	RebalanceWeekly    = 7 * 24 * 60
	RebalanceMonthly   = 30 * 24 * 60
	RebalanceQuarterly = 91 * 24 * 60
	RebalanceAnnually  = 365 * 24 * 60
)

// StrategyResult also tells the engine how often this strategy actually wants
// to rebalance. RebalanceIntervalMinutes=0 means "event-driven, evaluate on
// every due evaluation" (RSI(2), the breakouts); a positive value gates how
// often new targets are applied. See the cadence constants above for why
// these are real calendar durations rather than compressed ones.
type StrategyResult struct {
	Targets                  []TargetPosition
	RebalanceIntervalMinutes int
}

type StrategyFunc func(ctx StrategyContext) StrategyResult

var StrategyRegistry = map[string]StrategyFunc{
	"momentum_12_1":       Momentum12_1,
	"trend_200sma":        TrendFollowing200SMA,
	"rsi2_mean_reversion": RSI2MeanReversion,
	"donchian_breakout":   DonchianBreakout,
	"magic_formula":       MagicFormula,
	"piotroski_fscore":    PiotroskiFScoreStrategy,
	"sector_rotation":     SectorRotation,
	"thematic_momentum":   ThematicMomentum,
	"low_volatility":      LowVolatilityFactor,
	"dual_momentum_gem":   DualMomentumGEM,
	"permanent_portfolio": PermanentPortfolio,
}

// lastClose returns the most recent close in a candle series, or 0 when the
// series is empty.
func lastClose(candles []marketdata.Candle) float64 {
	if n := len(candles); n > 0 {
		return candles[n-1].Close
	}
	return 0
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// inUniverse reports whether symbol is one this strategy was actually asked
// to consider this tick (ctx.Universe -- see ResolveUniverse, and
// StrategyContext's own doc comment).
//
// This replaces the old `!marketdata.IsAssetKey(sym)` guard every
// exit-cleanup loop below used to use. That guard happened to work only
// because the four asset-class sleeve keys (NIFTYBEES, GLOBALEQ,
// LIQUIDBEES, GILT5YBEES) were never reachable through ctx.Universe at all
// -- so "not an asset key" and "in my universe" were accidentally the same
// test. GOLDBEES broke that equivalence: it's now BOTH a real per-stock
// pick a user can watchlist (see NSESymbols' doc comment in market.go) AND
// still the literal key Permanent Portfolio/Dual Momentum GEM use for their
// fixed sleeve. A strategy holding its own GOLDBEES position needs to be
// able to exit it like any other pick when its own criteria say so; a
// strategy that merely happens to SHARE a portfolio with another
// automation's GOLDBEES sleeve position must not touch it. Testing universe
// membership directly gets both right: true for a symbol this strategy
// actually picked (in its universe, tradeable, exitable), false for
// anything it was never asked to consider (another automation's holding,
// whatever the underlying instrument).
func inUniverse(universe []marketdata.Symbol, symbol string) bool {
	for _, s := range universe {
		if s.Ticker == symbol {
			return true
		}
	}
	return false
}

// -----------------------------------------------------------------------------
// STRATEGY 1 -- Cross-Sectional Price Momentum ("12-1 Momentum")
// -----------------------------------------------------------------------------
func Momentum12_1(ctx StrategyContext) StrategyResult {
	holdings := ctx.Config.Int("holdings", 8)
	trendFilter := ctx.Config.Bool("trendFilter", true)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.20)

	type ranked struct {
		symbol string
		score  float64
	}
	var candidates []ranked
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < 260 {
			continue
		}
		closes := marketdata.Closes(c)
		score := marketdata.TrailingReturn(closes, 252, 21) // 12 months back, skip the most recent month
		if trendFilter {
			sma200 := marketdata.SMA(closes, 200)
			if closes[len(closes)-1] < sma200 {
				continue
			}
		}
		candidates = append(candidates, ranked{s.Ticker, score})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	if len(candidates) > holdings {
		candidates = candidates[:holdings]
	}

	weight := 1.0 / float64(maxInt(1, len(candidates)))
	if weight > maxSingleWeight {
		weight = maxSingleWeight
	}

	selected := map[string]bool{}
	var targets []TargetPosition
	for rank, r := range candidates {
		selected[r.symbol] = true
		targets = append(targets, TargetPosition{
			Symbol:        r.symbol,
			TargetWeight:  weight,
			Reason:        fmt.Sprintf("Ranked in the top %d of the tracked universe by 12-month return excluding the most recent month (%+.1f%%), trading above its 200-day average", holdings, r.score),
			TriggeredRule: "momentum_12_1_entry",
			Features: map[string]float64{
				"momentum_12_1": r.score,
				"rank":          float64(rank + 1),
				"candidates":    float64(len(candidates)),
			},
		})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "Fell out of the top-ranked momentum names at this rebalance", TriggeredRule: "momentum_12_1_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly)}
}

// -----------------------------------------------------------------------------
// STRATEGY 2 -- Moving Average Trend Following (200-Day SMA Timing Model)
// -----------------------------------------------------------------------------
func TrendFollowing200SMA(ctx StrategyContext) StrategyResult {
	smaLen := ctx.Config.Int("smaLength", 200)
	c := ctx.Candles[marketdata.AssetDomesticEquity]
	if len(c) < smaLen+1 {
		return StrategyResult{RebalanceIntervalMinutes: 240}
	}
	closes := marketdata.Closes(c)
	sma := marketdata.SMA(closes, smaLen)
	price := closes[len(closes)-1]

	var equityWeight, cashWeight float64
	var reason, rule string
	if price > sma {
		equityWeight, cashWeight = 1.0, 0.0
		reason = fmt.Sprintf("Domestic equity is trading above its %d-day moving average (%.2f vs %.2f) -- long-term trend is up", smaLen, price, sma)
		rule = "trend_200sma_on"
	} else {
		equityWeight, cashWeight = 0.0, 1.0
		reason = fmt.Sprintf("Domestic equity closed below its %d-day moving average (%.2f vs %.2f) -- moving to safety", smaLen, price, sma)
		rule = "trend_200sma_off"
	}

	features := map[string]float64{"price": price, "sma": sma, "sma_length": float64(smaLen)}
	return StrategyResult{
		Targets: []TargetPosition{
			{Symbol: marketdata.AssetDomesticEquity, TargetWeight: equityWeight, Reason: reason, TriggeredRule: rule, Features: features},
			{Symbol: marketdata.AssetCash, TargetWeight: cashWeight, Reason: reason, TriggeredRule: rule, Features: features},
		},
		RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly),
	}
}

// -----------------------------------------------------------------------------
// STRATEGY 3 -- RSI(2) Short-Term Mean Reversion (Connors)
// -----------------------------------------------------------------------------
func RSI2MeanReversion(ctx StrategyContext) StrategyResult {
	entryThresh := ctx.Config.Float("rsiEntry", 10)
	exitThresh := ctx.Config.Float("rsiExit", 70)
	posSize := ctx.Config.Float("positionSize", 0.08)
	maxPositions := ctx.Config.Int("maxPositions", 6)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < 205 {
			continue
		}
		closes := marketdata.Closes(c)
		sma200 := marketdata.SMA(closes, 200)
		sma5 := marketdata.SMA(closes, 5)
		price := closes[len(closes)-1]
		r2 := marketdata.RSI(closes, 2)

		if _, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if r2 > exitThresh || price > sma5 {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s's 2-day RSI reached %.1f or price reclaimed its 5-day average -- short-term dip has resolved", s.Ticker, r2),
					TriggeredRule: "rsi2_exit"})
			}
			continue
		}
		if heldCount >= maxPositions {
			continue
		}
		if price > sma200 && r2 < entryThresh {
			targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: posSize,
				Reason:        fmt.Sprintf("%s's 2-day RSI closed at %.1f, a sharp short-term oversold reading, while trading above its 200-day average", s.Ticker, r2),
				TriggeredRule: "rsi2_entry"})
			heldCount++
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 4 -- Donchian Channel Breakout ("Turtle" System 1)
// -----------------------------------------------------------------------------
func DonchianBreakout(ctx StrategyContext) StrategyResult {
	entryLen := ctx.Config.Int("entryChannel", 20)
	exitLen := ctx.Config.Int("exitChannel", 10)
	atrStopMult := ctx.Config.Float("atrStopMultiple", 2.0)
	maxSingleWeight := ctx.Config.Float("maxSingleWeight", 0.15)

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < entryLen+2 {
			continue
		}
		price := c[len(c)-1].Close
		atr := marketdata.ATR(c, 20)
		donchHigh := marketdata.DonchianHigh(c, entryLen)
		donchLow := marketdata.DonchianLow(c, exitLen)

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			stopPrice := pos.AvgCost - atrStopMult*atr
			if price < donchLow || price < stopPrice {
				targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its %d-day low (%.2f) or its %.1fxATR stop (%.2f)", s.Ticker, price, exitLen, donchLow, atrStopMult, stopPrice),
					TriggeredRule: "breakout_exit"})
			}
			continue
		}
		if atr <= 0 || price <= donchHigh {
			continue
		}
		// This strategy's job ends at "I want exposure to this breakout, and
		// here is where I'd want the stop." How much capital that becomes is
		// the Risk Engine's decision (internal/risk/sizing.go's Fixed Risk
		// Per Trade / ATR models use StopLossPrice below to size this for
		// real) -- TargetWeight here is only a fallback ceiling, used only if
		// no sizing model with a stop distance ends up being applied.
		stopPrice := price - atrStopMult*atr
		targets = append(targets, TargetPosition{Symbol: s.Ticker, TargetWeight: maxSingleWeight, StopLossPrice: &stopPrice,
			Reason:        fmt.Sprintf("%s closed at a new %d-day high (%.2f)", s.Ticker, entryLen, price),
			TriggeredRule: "breakout_entry"})
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

// -----------------------------------------------------------------------------
// STRATEGY 5 -- Magic Formula Investing (Greenblatt)
// -----------------------------------------------------------------------------
func MagicFormula(ctx StrategyContext) StrategyResult {
	holdings := ctx.Config.Int("holdings", 10)

	type row struct {
		symbol          string
		ey, roc         float64
		eyRank, rocRank int
		combined        int
	}
	var rows []row
	for _, s := range ctx.Universe {
		if s.Sector == "Financials" || s.Sector == "Utilities" {
			continue
		}
		f, ok := marketdata.FundamentalsMap[s.Ticker]
		if !ok {
			continue
		}
		rows = append(rows, row{symbol: s.Ticker, ey: f.EarningsYield(), roc: f.ReturnOnCapital()})
	}

	eyOrder := append([]row{}, rows...)
	sort.Slice(eyOrder, func(i, j int) bool { return eyOrder[i].ey > eyOrder[j].ey })
	eyRank := map[string]int{}
	for i, r := range eyOrder {
		eyRank[r.symbol] = i + 1
	}
	rocOrder := append([]row{}, rows...)
	sort.Slice(rocOrder, func(i, j int) bool { return rocOrder[i].roc > rocOrder[j].roc })
	rocRank := map[string]int{}
	for i, r := range rocOrder {
		rocRank[r.symbol] = i + 1
	}
	for i := range rows {
		rows[i].eyRank = eyRank[rows[i].symbol]
		rows[i].rocRank = rocRank[rows[i].symbol]
		rows[i].combined = rows[i].eyRank + rows[i].rocRank
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].combined < rows[j].combined })
	if len(rows) > holdings {
		rows = rows[:holdings]
	}

	weight := 1.0 / float64(maxInt(1, len(rows)))
	selected := map[string]bool{}
	var targets []TargetPosition
	for _, r := range rows {
		selected[r.symbol] = true
		targets = append(targets, TargetPosition{Symbol: r.symbol, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s ranked #%d by earnings yield (%.1f%%) and #%d by return on capital (%.1f%%) -- combined rank %d, inside the top-%d cutoff", r.symbol, r.eyRank, r.ey*100, r.rocRank, r.roc*100, r.combined, holdings),
			TriggeredRule: "magic_formula_entry"})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "Fell out of the Magic Formula top ranking at the annual rebalance", TriggeredRule: "magic_formula_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceAnnually)}
}

// -----------------------------------------------------------------------------
// STRATEGY 6 -- Piotroski F-Score Quality Screening
// -----------------------------------------------------------------------------
func PiotroskiFScoreStrategy(ctx StrategyContext) StrategyResult {
	minScore := ctx.Config.Int("minFScore", 8)

	type row struct {
		symbol string
		score  int
		passed []string
		btm    float64
	}
	var all []row
	for _, s := range ctx.Universe {
		f, ok := marketdata.FundamentalsMap[s.Ticker]
		if !ok {
			continue
		}
		score, passed := f.PiotroskiFScore()
		all = append(all, row{s.Ticker, score, passed, f.BookToMarket})
	}
	// Cheapest quintile by book-to-market (higher B/M = cheaper) is the value
	// universe pre-filter; the F-Score is then used to separate quality from
	// junk *within* it, per Piotroski's original design.
	sort.Slice(all, func(i, j int) bool { return all[i].btm > all[j].btm })
	quintileCut := maxInt(1, len(all)/5)
	valueUniverse := all
	if len(all) > quintileCut {
		valueUniverse = all[:quintileCut]
	}

	var qualifying []row
	for _, r := range valueUniverse {
		if r.score >= minScore {
			qualifying = append(qualifying, r)
		}
	}

	weight := 1.0 / float64(maxInt(1, len(qualifying)))
	selected := map[string]bool{}
	var targets []TargetPosition
	for _, r := range qualifying {
		selected[r.symbol] = true
		targets = append(targets, TargetPosition{Symbol: r.symbol, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s scored %d/9 on the Piotroski quality checklist (%s) while trading in the cheapest quintile by book-to-market", r.symbol, r.score, strings.Join(r.passed, ", ")),
			TriggeredRule: "piotroski_entry"})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "No longer in the cheap-and-improving value+quality universe at the annual rebalance", TriggeredRule: "piotroski_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceAnnually)}
}

// -----------------------------------------------------------------------------
// STRATEGY 7 -- Relative Strength Sector Rotation
// -----------------------------------------------------------------------------
func SectorRotation(ctx StrategyContext) StrategyResult {
	topK := ctx.Config.Int("sectorsHeld", 3)
	// Per-sector stock cap. Without it this strategy bought EVERY stock in
	// each leading sector -- with Financials alone carrying 9 NIFTY names,
	// picking 3 sectors could mean 20+ simultaneous positions, which spreads
	// the account so thin that most orders get rejected for want of capital
	// and reads as the engine buying indiscriminately. Leadership at the
	// sector level is this strategy's thesis; which names express it is still
	// a selection decision, made here on the same relative-strength measure
	// the sector ranking uses.
	perSectorCap := ctx.Config.Int("stocksPerSector", 2)

	bySector := map[string][]marketdata.Symbol{}
	for _, s := range ctx.Universe {
		bySector[s.Sector] = append(bySector[s.Sector], s)
	}

	// relStrength is the same combined 3-/6-month trailing return used to
	// rank sectors, evaluated per stock. Returns ok=false when the symbol has
	// too little history to score, so it can be skipped rather than ranked
	// against a zero it didn't earn.
	relStrength := func(ticker string) (score float64, ok bool) {
		c := ctx.Candles[ticker]
		if len(c) < 130 {
			return 0, false
		}
		closes := marketdata.Closes(c)
		return (marketdata.TrailingReturn(closes, 63, 0) + marketdata.TrailingReturn(closes, 126, 0)) / 2, true
	}

	// Sectors, in a fixed order -- Go randomizes map iteration order on
	// every single range over bySector, which used to feed directly into
	// the loop below and made `scores`' PRE-sort order (and therefore which
	// sector wins a tie for the topK cutoff, or a tie's position relative to
	// other ties) different on every call, sort.Slice being unstable. Same
	// backtest, same strategy, same data -- different result on rerun,
	// exactly when two sectors' average relative strength tied or nearly
	// tied. Sorting the keys first makes every downstream step, including
	// the tie-break, deterministic.
	sectorNames := make([]string, 0, len(bySector))
	for sector := range bySector {
		sectorNames = append(sectorNames, sector)
	}
	sort.Strings(sectorNames)

	type sectorScore struct {
		sector string
		score  float64
	}
	var scores []sectorScore
	for _, sector := range sectorNames {
		var total float64
		var n int
		for _, s := range bySector[sector] {
			score, ok := relStrength(s.Ticker)
			if !ok {
				continue
			}
			total += score
			n++
		}
		if n == 0 {
			continue
		}
		scores = append(scores, sectorScore{sector, total / float64(n)})
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i].score > scores[j].score })
	if len(scores) > topK {
		scores = scores[:topK]
	}

	sectorWeight := 1.0 / float64(maxInt(1, len(scores)))
	selected := map[string]bool{}
	var targets []TargetPosition
	for _, sc := range scores {
		type stockScore struct {
			ticker string
			score  float64
		}
		var ranked []stockScore
		for _, s := range bySector[sc.sector] {
			score, ok := relStrength(s.Ticker)
			if !ok {
				continue
			}
			ranked = append(ranked, stockScore{s.Ticker, score})
		}
		sort.Slice(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
		if perSectorCap > 0 && len(ranked) > perSectorCap {
			ranked = ranked[:perSectorCap]
		}
		if len(ranked) == 0 {
			continue
		}

		perStock := sectorWeight / float64(len(ranked))
		for rank, r := range ranked {
			selected[r.ticker] = true
			targets = append(targets, TargetPosition{Symbol: r.ticker, TargetWeight: perStock,
				Reason: fmt.Sprintf("%s sector ranked in the top %d by combined 3-/6-month relative return (avg %+.1f%%), and %s is the #%d strongest name within it (%+.1f%%)",
					sc.sector, topK, sc.score, r.ticker, rank+1, r.score),
				TriggeredRule: "sector_rotation_entry",
				Features: map[string]float64{
					"sector_score":     sc.score,
					"stock_score":      r.score,
					"rank_in_sector":   float64(rank + 1),
					"stocks_in_sector": float64(len(ranked)),
				}})
		}
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "This position's sector fell out of the top-ranked leadership group at this month's rebalance", TriggeredRule: "sector_rotation_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly)}
}

// -----------------------------------------------------------------------------
// STRATEGY 8 -- Low-Volatility Factor Investing
// -----------------------------------------------------------------------------
func LowVolatilityFactor(ctx StrategyContext) StrategyResult {
	holdings := ctx.Config.Int("holdings", 10)
	invVolWeight := ctx.Config.Bool("inverseVolWeighting", true)

	type row struct {
		symbol string
		vol    float64
	}
	var rows []row
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < 253 {
			continue
		}
		vol := marketdata.AnnualizedVolatility(marketdata.Closes(c), 252)
		if vol <= 0 {
			continue
		}
		rows = append(rows, row{s.Ticker, vol})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].vol < rows[j].vol })
	if len(rows) > holdings {
		rows = rows[:holdings]
	}

	var totalInvVol float64
	for _, r := range rows {
		totalInvVol += 1.0 / r.vol
	}

	selected := map[string]bool{}
	var targets []TargetPosition
	for _, r := range rows {
		weight := 1.0 / float64(maxInt(1, len(rows)))
		if invVolWeight && totalInvVol > 0 {
			weight = (1.0 / r.vol) / totalInvVol
		}
		selected[r.symbol] = true
		targets = append(targets, TargetPosition{Symbol: r.symbol, TargetWeight: weight,
			Reason:        fmt.Sprintf("%s's trailing 12-month volatility of %.1f%% places it among the calmest names in the tracked universe", r.symbol, r.vol),
			TriggeredRule: "low_vol_entry"})
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "No longer in the low-volatility basket at this rebalance", TriggeredRule: "low_vol_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceQuarterly)}
}

// -----------------------------------------------------------------------------
// STRATEGY 9 -- Dual Momentum Asset Allocation (India-adapted GEM)
// -----------------------------------------------------------------------------
func DualMomentumGEM(ctx StrategyContext) StrategyResult {
	domestic := ctx.Candles[marketdata.AssetDomesticEquity]
	intl := ctx.Candles[marketdata.AssetIntlEquity]
	if len(domestic) < 253 || len(intl) < 253 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly)}
	}

	domRet := marketdata.TrailingReturn(marketdata.Closes(domestic), 252, 0)
	intlRet := marketdata.TrailingReturn(marketdata.Closes(intl), 252, 0)

	// The absolute-momentum hurdle is an explicit short-rate assumption, NOT
	// the cash sleeve's own trailing price return.
	//
	// AssetCash maps to LIQUIDBEES, whose NAV is pinned near Rs.1000 and
	// which pays its yield out as additional dividend UNITS rather than price
	// appreciation -- so its trailing 12-month PRICE return is approximately
	// 0.00% by construction (marketdata/assets.go documents this, verified at
	// 1000.00 -> 999.99 over a year). Comparing equity returns against that
	// meant the risk-off filter was effectively "is equity beating zero"
	// rather than "is equity beating cash", so GEM stayed invested through
	// any period where equities merely underperformed the ~6-7% short rate --
	// which is precisely the regime the absolute-momentum leg exists to sit
	// out. Antonacci's own formulation compares against T-bills, i.e. a real
	// short rate, which is what this now does.
	hurdlePct := ctx.Config.Float("riskFreeAnnualPct", DefaultRiskFreeAnnualPct)

	var chosen, reason, rule string
	switch {
	case domRet <= hurdlePct && intlRet <= hurdlePct:
		chosen = marketdata.AssetCash
		reason = fmt.Sprintf("Neither domestic (%+.1f%%) nor international equity (%+.1f%%) beat the %.1f%% cash hurdle over the trailing 12 months -- absolute momentum filter says risk off", domRet, intlRet, hurdlePct)
		rule = "gem_risk_off"
	case domRet >= intlRet:
		chosen = marketdata.AssetDomesticEquity
		reason = fmt.Sprintf("Domestic equity's trailing 12-month return (%+.1f%%) leads international equity (%+.1f%%) and clears the %.1f%% cash hurdle", domRet, intlRet, hurdlePct)
		rule = "gem_domestic"
	default:
		chosen = marketdata.AssetIntlEquity
		reason = fmt.Sprintf("International equity's trailing 12-month return (%+.1f%%) leads domestic equity (%+.1f%%) and clears the %.1f%% cash hurdle", intlRet, domRet, hurdlePct)
		rule = "gem_international"
	}

	var targets []TargetPosition
	for _, key := range []string{marketdata.AssetDomesticEquity, marketdata.AssetIntlEquity, marketdata.AssetCash} {
		w := 0.0
		if key == chosen {
			w = 1.0
		}
		targets = append(targets, TargetPosition{Symbol: key, TargetWeight: w, Reason: reason, TriggeredRule: rule})
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly)}
}

// -----------------------------------------------------------------------------
// STRATEGY 10 -- Permanent Portfolio / All-Weather Static Allocation
// -----------------------------------------------------------------------------
func PermanentPortfolio(ctx StrategyContext) StrategyResult {
	band := ctx.Config.Float("rebalanceBandPct", 5.0) / 100.0
	// A fixed-order slice, not a map -- Go randomizes map iteration order on
	// every range, which used to pick a different sleeve as `driftedSleeve`
	// on every otherwise-identical call (cosmetic: it only ever named the
	// reason string, since ALL four sleeves are rebalanced together once
	// any one trips the band) AND emitted the four rebalance targets in a
	// different order on every call. That second part isn't cosmetic: a
	// rebalance that needs to BUY more than one sleeve at once can be cash-
	// constrained (see backtest.simulate's affordableNotional scaling), and
	// which buy lands first decides which sleeve gets scaled down when that
	// happens -- a same-strategy, same-data backtest producing different
	// trades (and therefore different P&L/Sharpe/drawdown) on rerun.
	sleeves := []struct {
		symbol string
		weight float64
	}{
		{marketdata.AssetDomesticEquity, 0.25},
		{marketdata.AssetGilt, 0.25},
		{marketdata.AssetGold, 0.25},
		{marketdata.AssetCash, 0.25},
	}

	driftedSleeve := ""
	driftDetected := false
	for _, sleeve := range sleeves {
		sym, target := sleeve.symbol, sleeve.weight
		// Latest real close, not marketdata.PriceAtAny's synthetic series --
		// weighing a real holding against an invented price would report
		// drift that isn't there (and miss drift that is).
		price := lastClose(ctx.Candles[sym])
		if price <= 0 {
			price = marketdata.PriceAtAny(sym, ctx.Now.UnixMilli())
		}
		pos, ok := ctx.CurrentPositions[sym]
		currentWeight := 0.0
		if ok && ctx.Capital > 0 {
			currentWeight = (pos.Qty * price) / ctx.Capital
		}
		if !ok || math.Abs(currentWeight-target) > band {
			driftDetected = true
			driftedSleeve = sym
			break
		}
	}

	var targets []TargetPosition
	if driftDetected {
		reason := fmt.Sprintf("Rebalancing back to the fixed 25/25/25/25 all-weather allocation (%s sleeve drifted beyond the %.0f%% band)", driftedSleeve, band*100)
		for _, sleeve := range sleeves {
			sym, w := sleeve.symbol, sleeve.weight
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: w, Reason: reason, TriggeredRule: "permanent_portfolio_rebalance"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceQuarterly)}
}
