package engine

import (
	"encoding/json"
	"flowtrade/internal/marketdata"
	"fmt"
	"strings"
)

// -----------------------------------------------------------------------------
// CUSTOM RULE STRATEGY -- Phase 2 Custom Strategy Builder, rule-based tier.
// -----------------------------------------------------------------------------
// A user composes entry/exit condition trees out of indicator expressions
// (see RuleExpr) through the frontend builder (marketplace/build.tsx) rather
// than writing code. The result is stored as a normal models.Strategy row
// with EngineKey "custom_rule_v1" and the rule tree as its Config -- the
// exact same shape blend.go's "blended" EngineKey already uses for a
// user-composed strategy (see that file's own doc comment). This is
// deliberate: CustomRuleStrategy is just one more StrategyFunc dispatched
// through StrategyRegistry, so it gets risk.Validate gating, paper/live
// execution, and backtesting for free -- zero changes needed to engine.go,
// live.go, risk/*, broker/*, or internal/backtest.
//
// The next tier of the Custom Strategy Builder (sandboxed dynamic execution
// for arbitrary user code, e.g. WASM via wazero per SPEC.md §4) is a
// separate, later piece of work -- this file only covers the rule-based
// tier: fixed indicator primitives, no user-supplied code ever executed.
// -----------------------------------------------------------------------------

// RuleExpr is one indicator (or a constant) evaluated against a symbol's
// candle series. Period/Period2/Period3 are generic numeric slots
// interpreted per-indicator (Period2/Period3 are only meaningful for
// MACD_LINE/MACD_SIGNAL's slow/signal periods); Multiplier is only read by
// the Bollinger Band indicators. Unused fields are simply ignored, the same
// permissive-bag spirit as StrategyConfig itself.
type RuleExpr struct {
	Indicator  string  `json:"indicator"`
	Period     int     `json:"period,omitempty"`
	Period2    int     `json:"period2,omitempty"`
	Period3    int     `json:"period3,omitempty"`
	Multiplier float64 `json:"multiplier,omitempty"`
	Value      float64 `json:"value,omitempty"`
}

// RuleCondition compares two indicator expressions. crossed_above/
// crossed_below are direction-change comparators evaluated over two
// consecutive bars (today vs. yesterday), not a static threshold test.
type RuleCondition struct {
	Left       RuleExpr `json:"left"`
	Comparator string   `json:"comparator"`
	Right      RuleExpr `json:"right"`
}

// RuleGroup is a list of conditions combined with AND (all must hold) or OR
// (any must hold). An empty condition list never fires.
type RuleGroup struct {
	Operator   string          `json:"operator"`
	Conditions []RuleCondition `json:"conditions"`
}

// CustomRuleDefinition is the full rule tree a user-authored strategy is
// built from -- stored verbatim as models.Strategy.Config (jsonb).
type CustomRuleDefinition struct {
	Entry               RuleGroup `json:"entry"`
	Exit                RuleGroup `json:"exit"`
	MaxPositions        int       `json:"maxPositions,omitempty"`
	PositionSizePct     float64   `json:"positionSizePct,omitempty"`
	StopLossType        string    `json:"stopLossType,omitempty"` // "" | "atr" | "percent"
	StopLossATRMultiple float64   `json:"stopLossAtrMultiple,omitempty"`
	StopLossPct         float64   `json:"stopLossPct,omitempty"`
}

const (
	ruleOpAND = "AND"
	ruleOpOR  = "OR"
)

var validRuleIndicators = map[string]bool{
	"PRICE": true, "CONST": true,
	"SMA": true, "EMA": true, "RSI": true, "ATR": true,
	"MACD_LINE": true, "MACD_SIGNAL": true,
	"BB_UPPER": true, "BB_MIDDLE": true, "BB_LOWER": true,
	"VOLUME_SMA": true, "VOLUME_RATIO": true,
	"DONCHIAN_HIGH": true, "DONCHIAN_LOW": true,
	"ADX": true,
}

var validRuleComparators = map[string]bool{
	"<": true, "<=": true, ">": true, ">=": true, "==": true,
	"crossed_above": true, "crossed_below": true,
}

// ValidateCustomRuleDefinition is the single source of truth for what a
// user-submitted rule tree may contain -- called by
// handlers.CreateCustomStrategy before anything is persisted. The
// interpreter below (evalIndicator/evalCondition) is deliberately ALSO
// defensive on its own (unknown indicator -> 0, zero/negative period ->
// clamped default) so a row that somehow reaches the engine with a stale or
// hand-edited Config can never panic the shared tick loop -- this function
// is what keeps that path from being reached in the first place.
// maxRuleConditionsPerGroup bounds how large one Entry or Exit condition
// list may be. CustomRuleStrategy evaluates every condition in the fired
// group for every candidate symbol in the universe, on the shared 8s tick
// loop every other automation (this user's and every other customer's)
// also runs on -- with no upper bound here, one strategy with an
// unreasonably large condition list could make a single evaluation
// noticeably slower and, at the limit, degrade that shared loop for
// everyone. 16 is generous for anything a rule-builder UI would produce by
// hand while keeping worst-case cost bounded regardless of how the tree
// was built.
const maxRuleConditionsPerGroup = 16

func ValidateCustomRuleDefinition(def CustomRuleDefinition) error {
	if len(def.Entry.Conditions) == 0 {
		return fmt.Errorf("at least one entry condition is required")
	}
	if len(def.Entry.Conditions) > maxRuleConditionsPerGroup {
		return fmt.Errorf("entry conditions must be %d or fewer", maxRuleConditionsPerGroup)
	}
	if len(def.Exit.Conditions) > maxRuleConditionsPerGroup {
		return fmt.Errorf("exit conditions must be %d or fewer", maxRuleConditionsPerGroup)
	}
	if def.Entry.Operator != "" && def.Entry.Operator != ruleOpAND && def.Entry.Operator != ruleOpOR {
		return fmt.Errorf("entry operator must be AND or OR")
	}
	if def.Exit.Operator != "" && def.Exit.Operator != ruleOpAND && def.Exit.Operator != ruleOpOR {
		return fmt.Errorf("exit operator must be AND or OR")
	}
	if len(def.Exit.Conditions) == 0 && def.StopLossType == "" {
		return fmt.Errorf("add at least one exit condition or a stop-loss, so a position always has a way to close")
	}

	all := make([]RuleCondition, 0, len(def.Entry.Conditions)+len(def.Exit.Conditions))
	all = append(all, def.Entry.Conditions...)
	all = append(all, def.Exit.Conditions...)
	for _, cond := range all {
		if !validRuleComparators[cond.Comparator] {
			return fmt.Errorf("unknown comparator %q", cond.Comparator)
		}
		if err := validateRuleExpr(cond.Left); err != nil {
			return err
		}
		if err := validateRuleExpr(cond.Right); err != nil {
			return err
		}
	}

	if def.MaxPositions < 0 || def.MaxPositions > 50 {
		return fmt.Errorf("maxPositions must be between 1 and 50")
	}
	if def.PositionSizePct < 0 || def.PositionSizePct > 1 {
		return fmt.Errorf("positionSizePct must be between 0 and 1 (a fraction, not a percent)")
	}
	switch def.StopLossType {
	case "", "atr", "percent":
	default:
		return fmt.Errorf(`stopLossType must be "atr", "percent", or omitted`)
	}
	if def.StopLossType == "atr" && (def.StopLossATRMultiple <= 0 || def.StopLossATRMultiple > 10) {
		return fmt.Errorf("stopLossAtrMultiple must be between 0 and 10")
	}
	if def.StopLossType == "percent" && (def.StopLossPct <= 0 || def.StopLossPct > 50) {
		return fmt.Errorf("stopLossPct must be between 0 and 50")
	}
	return nil
}

func validateRuleExpr(e RuleExpr) error {
	if !validRuleIndicators[e.Indicator] {
		return fmt.Errorf("unknown indicator %q", e.Indicator)
	}
	if e.Indicator == "CONST" || e.Indicator == "PRICE" {
		return nil
	}
	for _, p := range []int{e.Period, e.Period2, e.Period3} {
		if p != 0 && (p < 2 || p > 250) {
			return fmt.Errorf("period must be between 2 and 250")
		}
	}
	isBollinger := e.Indicator == "BB_UPPER" || e.Indicator == "BB_MIDDLE" || e.Indicator == "BB_LOWER"
	if isBollinger && e.Multiplier != 0 && (e.Multiplier < 0.5 || e.Multiplier > 5) {
		return fmt.Errorf("bollinger band multiplier must be between 0.5 and 5")
	}
	return nil
}

// parseCustomRuleDefinition round-trips ctx.Config (a permissive
// map[string]interface{}) into the typed CustomRuleDefinition it actually
// represents for this EngineKey -- the same technique used throughout this
// codebase for a config bag with real nested structure (see
// database/backfill.go's own use of marshal/unmarshal round-trips), simpler
// and less error-prone here than blend.go's manual map-walking since this
// tree nests arrays of structs several levels deep.
func parseCustomRuleDefinition(cfg StrategyConfig) (CustomRuleDefinition, error) {
	raw, err := json.Marshal(map[string]interface{}(cfg))
	if err != nil {
		return CustomRuleDefinition{}, err
	}
	var def CustomRuleDefinition
	if err := json.Unmarshal(raw, &def); err != nil {
		return CustomRuleDefinition{}, err
	}
	return def, nil
}

func clampPeriod(p int) int {
	switch {
	case p <= 0:
		return 14
	case p < 2:
		return 2
	case p > 250:
		return 250
	default:
		return p
	}
}

func macdParam(p, def int) int {
	if p <= 0 {
		return def
	}
	return p
}

func bbMultiplier(m float64) float64 {
	if m <= 0 {
		return 2.0
	}
	return m
}

// evalIndicator computes expr's value from the LAST candle in c -- every
// indicator function it calls into (marketdata package) already degrades
// gracefully (returns 0, or an average of whatever's available) rather than
// panicking on short history, which this inherits for free.
func evalIndicator(expr RuleExpr, c []marketdata.Candle) float64 {
	if expr.Indicator == "CONST" {
		return expr.Value
	}
	if len(c) == 0 {
		return 0
	}
	switch expr.Indicator {
	case "PRICE":
		return lastClose(c)
	case "SMA":
		return marketdata.SMA(marketdata.Closes(c), clampPeriod(expr.Period))
	case "EMA":
		return marketdata.EMA(marketdata.Closes(c), clampPeriod(expr.Period))
	case "RSI":
		return marketdata.RSI(marketdata.Closes(c), clampPeriod(expr.Period))
	case "ATR":
		return marketdata.ATR(c, clampPeriod(expr.Period))
	case "MACD_LINE":
		macd, _ := marketdata.MACD(marketdata.Closes(c), macdParam(expr.Period, 12), macdParam(expr.Period2, 26), macdParam(expr.Period3, 9))
		return macd
	case "MACD_SIGNAL":
		_, signal := marketdata.MACD(marketdata.Closes(c), macdParam(expr.Period, 12), macdParam(expr.Period2, 26), macdParam(expr.Period3, 9))
		return signal
	case "BB_UPPER":
		_, upper, _ := marketdata.BollingerBands(marketdata.Closes(c), clampPeriod(expr.Period), bbMultiplier(expr.Multiplier))
		return upper
	case "BB_MIDDLE":
		middle, _, _ := marketdata.BollingerBands(marketdata.Closes(c), clampPeriod(expr.Period), bbMultiplier(expr.Multiplier))
		return middle
	case "BB_LOWER":
		_, _, lower := marketdata.BollingerBands(marketdata.Closes(c), clampPeriod(expr.Period), bbMultiplier(expr.Multiplier))
		return lower
	case "VOLUME_SMA":
		return marketdata.VolumeSMA(c, clampPeriod(expr.Period))
	case "VOLUME_RATIO":
		if len(c) < 2 {
			return 0
		}
		avg := marketdata.VolumeSMA(c[:len(c)-1], clampPeriod(expr.Period))
		if avg <= 0 {
			return 0
		}
		return float64(c[len(c)-1].Volume) / avg
	case "DONCHIAN_HIGH":
		return marketdata.DonchianHigh(c, clampPeriod(expr.Period))
	case "DONCHIAN_LOW":
		return marketdata.DonchianLow(c, clampPeriod(expr.Period))
	case "ADX":
		adx, _, _ := marketdata.ADX(c, clampPeriod(expr.Period))
		return adx
	default:
		return 0
	}
}

// describeExpr renders a short human label for a Reason string, e.g.
// "RSI(14)" or "12.5".
func describeExpr(e RuleExpr) string {
	switch e.Indicator {
	case "CONST":
		return fmt.Sprintf("%.2f", e.Value)
	case "PRICE":
		return "price"
	case "MACD_LINE", "MACD_SIGNAL":
		return fmt.Sprintf("%s(%d,%d,%d)", e.Indicator, macdParam(e.Period, 12), macdParam(e.Period2, 26), macdParam(e.Period3, 9))
	default:
		return fmt.Sprintf("%s(%d)", e.Indicator, clampPeriod(e.Period))
	}
}

// indicatorMemoKey identifies one indicator's value at one point in the
// candle history -- RuleExpr's fields (string/int/int/int/float64/float64)
// are all comparable, so the struct can be used directly as a map key with
// no serialization step.
type indicatorMemoKey struct {
	expr      RuleExpr
	yesterday bool
}

// evalIndicatorMemo is evalIndicator with a per-evalGroup-call cache. The
// same expression commonly appears more than once within one rule tree --
// the same indicator referenced by two different conditions, or by both
// the "today" and the crossed_above/crossed_below "yesterday" check within
// a single condition -- and without this, each repeat recomputed the full
// indicator from scratch (SMA/EMA/RSI/MACD/BB/ADX are all O(period) or
// O(n) over the whole candle series). evalGroup creates one fresh memo per
// call, so caching never leaks across different symbols or different
// evaluations -- only within the one group evaluation it was built for.
func evalIndicatorMemo(expr RuleExpr, c []marketdata.Candle, yesterday bool, memo map[indicatorMemoKey]float64) float64 {
	key := indicatorMemoKey{expr: expr, yesterday: yesterday}
	if v, ok := memo[key]; ok {
		return v
	}
	slice := c
	if yesterday {
		if len(c) < 2 {
			slice = nil // evalIndicator already returns 0 for an empty slice
		} else {
			slice = c[:len(c)-1]
		}
	}
	v := evalIndicator(expr, slice)
	memo[key] = v
	return v
}

// evalCondition reports whether cond holds against the last bar of c, and a
// human-readable explanation. crossed_above/crossed_below recompute both
// sides one bar earlier (c[:len(c)-1]) and compare the sign flip -- the same
// "recompute on yesterday's slice" technique GoldenCross/MACDCrossover
// (strategies2.go) and maStack (strategies4.go) already use for a crossover
// EVENT rather than a persisting state.
func evalCondition(cond RuleCondition, c []marketdata.Candle, memo map[indicatorMemoKey]float64) (bool, string) {
	left := evalIndicatorMemo(cond.Left, c, false, memo)
	right := evalIndicatorMemo(cond.Right, c, false, memo)

	switch cond.Comparator {
	case "crossed_above", "crossed_below":
		if len(c) < 2 {
			return false, ""
		}
		leftYest := evalIndicatorMemo(cond.Left, c, true, memo)
		rightYest := evalIndicatorMemo(cond.Right, c, true, memo)
		var fired bool
		if cond.Comparator == "crossed_above" {
			fired = leftYest <= rightYest && left > right
		} else {
			fired = leftYest >= rightYest && left < right
		}
		return fired, fmt.Sprintf("%s %s %s (%.2f vs %.2f)", describeExpr(cond.Left), cond.Comparator, describeExpr(cond.Right), left, right)
	case "<":
		return left < right, fmt.Sprintf("%s (%.2f) < %s (%.2f)", describeExpr(cond.Left), left, describeExpr(cond.Right), right)
	case "<=":
		return left <= right, fmt.Sprintf("%s (%.2f) <= %s (%.2f)", describeExpr(cond.Left), left, describeExpr(cond.Right), right)
	case ">":
		return left > right, fmt.Sprintf("%s (%.2f) > %s (%.2f)", describeExpr(cond.Left), left, describeExpr(cond.Right), right)
	case ">=":
		return left >= right, fmt.Sprintf("%s (%.2f) >= %s (%.2f)", describeExpr(cond.Left), left, describeExpr(cond.Right), right)
	case "==":
		return left == right, fmt.Sprintf("%s (%.2f) == %s (%.2f)", describeExpr(cond.Left), left, describeExpr(cond.Right), right)
	default:
		return false, ""
	}
}

func joinWordFor(operator string) string {
	if operator == ruleOpOR {
		return " OR "
	}
	return " AND "
}

// evalGroup combines every condition in group per its operator. AND requires
// all to hold; OR requires at least one. The returned reasons are only the
// conditions that actually contributed to the group firing (for AND, that's
// every condition, since all must hold; for OR, only the ones that did).
func evalGroup(group RuleGroup, c []marketdata.Candle) (fired bool, reasons []string) {
	if len(group.Conditions) == 0 {
		return false, nil
	}
	// One memo per call -- see evalIndicatorMemo's own doc comment. Sized
	// for the common case of each condition contributing two distinct
	// indicator values (left/right); it grows past that harmlessly if a
	// crossover comparator or a repeated expression needs more entries.
	memo := make(map[indicatorMemoKey]float64, len(group.Conditions)*2)
	if group.Operator == ruleOpOR {
		for _, cond := range group.Conditions {
			ok, reason := evalCondition(cond, c, memo)
			if ok {
				fired = true
				reasons = append(reasons, reason)
			}
		}
		return fired, reasons
	}
	fired = true
	for _, cond := range group.Conditions {
		ok, reason := evalCondition(cond, c, memo)
		reasons = append(reasons, reason)
		if !ok {
			fired = false
		}
	}
	return fired, reasons
}

// requiredHistory returns the minimum candle count this rule definition
// needs to evaluate safely -- the largest configured period across every
// condition, plus a buffer for the crossover comparators' extra
// yesterday-lookback. Dynamic rather than a fixed constant so a strategy
// built entirely from short-period indicators (e.g. RSI(2)) isn't held to
// the same 260-bar floor several of the fixed marketplace strategies use,
// while one that configures a 200+ day SMA is still guarded correctly --
// the tracked universe carries up to 400 daily bars per symbol (see
// engine.buildUniverseCandles), comfortably above either case.
func requiredHistory(def CustomRuleDefinition) int {
	max := 30
	consider := func(e RuleExpr) {
		for _, p := range []int{e.Period, e.Period2, e.Period3} {
			if p > max {
				max = p
			}
		}
	}
	for _, cond := range def.Entry.Conditions {
		consider(cond.Left)
		consider(cond.Right)
	}
	for _, cond := range def.Exit.Conditions {
		consider(cond.Left)
		consider(cond.Right)
	}
	return max + 10
}

// customRuleStopPrice computes a stop-loss price from basisPrice (entry
// price for a new position, avgCost for an existing one) per def's
// configured stop type, or nil when no stop is configured / computable.
func customRuleStopPrice(def CustomRuleDefinition, c []marketdata.Candle, basisPrice float64) *float64 {
	switch def.StopLossType {
	case "atr":
		mult := def.StopLossATRMultiple
		if mult <= 0 {
			mult = 2.0
		}
		atr := marketdata.ATR(c, atrStopPeriod)
		if atr <= 0 {
			return nil
		}
		sp := basisPrice - mult*atr
		return &sp
	case "percent":
		pct := def.StopLossPct
		if pct <= 0 {
			return nil
		}
		if pct > 1 {
			pct = pct / 100 // tolerate "5" (meaning 5%) as well as "0.05"
		}
		sp := basisPrice * (1 - pct)
		return &sp
	default:
		return nil
	}
}

// CustomRuleStrategy interprets a user-built rule tree (Strategy.Config,
// see CustomRuleDefinition) the same way every fixed marketplace strategy
// interprets its own StrategyConfig -- registered below under EngineKey
// "custom_rule_v1".
func CustomRuleStrategy(ctx StrategyContext) StrategyResult {
	def, err := parseCustomRuleDefinition(ctx.Config)
	if err != nil || len(def.Entry.Conditions) == 0 {
		return StrategyResult{}
	}

	maxPositions := def.MaxPositions
	if maxPositions <= 0 {
		maxPositions = 10
	}
	if maxPositions > 50 {
		maxPositions = 50
	}
	posSize := def.PositionSizePct
	if posSize <= 0 {
		posSize = 1.0 / float64(maxPositions)
	}
	if posSize > 1.0 {
		posSize = 1.0
	}
	minBars := requiredHistory(def)

	heldCount := 0
	for sym := range ctx.CurrentPositions {
		if ctx.CanExit(sym) {
			heldCount++
		}
	}

	var targets []TargetPosition
	for _, s := range ctx.Universe {
		c := ctx.Candles[s.Ticker]
		if len(c) < minBars {
			continue
		}

		if pos, isHeld := ctx.CurrentPositions[s.Ticker]; isHeld {
			if exitFired, exitReasons := evalGroup(def.Exit, c); exitFired {
				targets = append(targets, TargetPosition{
					Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("Exit rule triggered: %s", strings.Join(exitReasons, joinWordFor(def.Exit.Operator))),
					TriggeredRule: "custom_rule_exit",
				})
				continue
			}
			if sp := customRuleStopPrice(def, c, pos.AvgCost); sp != nil && lastClose(c) < *sp {
				targets = append(targets, TargetPosition{
					Symbol: s.Ticker, TargetWeight: 0,
					Reason:        fmt.Sprintf("%s closed at %.2f, below its stop of %.2f", s.Ticker, lastClose(c), *sp),
					TriggeredRule: "custom_rule_stop",
				})
			}
			continue
		}

		if heldCount >= maxPositions {
			continue
		}
		entryFired, entryReasons := evalGroup(def.Entry, c)
		if !entryFired {
			continue
		}

		targets = append(targets, TargetPosition{
			Symbol: s.Ticker, TargetWeight: posSize,
			StopLossPrice: customRuleStopPrice(def, c, lastClose(c)),
			Reason:        strings.Join(entryReasons, joinWordFor(def.Entry.Operator)),
			TriggeredRule: "custom_rule_entry",
		})
		heldCount++
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: 0}
}

func init() {
	StrategyRegistry["custom_rule_v1"] = CustomRuleStrategy
}
