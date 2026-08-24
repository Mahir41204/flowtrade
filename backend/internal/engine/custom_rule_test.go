package engine

import (
	"encoding/json"
	"testing"
	"time"

	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
)

// candlesFromCloses builds one daily bar per close, High=Low=Open=Close and
// a flat volume unless overridden by the caller afterward -- enough for
// every indicator these tests exercise, which only read Close/Volume.
func candlesFromCloses(closes []float64) []marketdata.Candle {
	out := make([]marketdata.Candle, len(closes))
	ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, price := range closes {
		out[i] = marketdata.Candle{
			Ts: ts.AddDate(0, 0, i).UnixMilli(), Open: price, High: price, Low: price, Close: price, Volume: 1000,
		}
	}
	return out
}

// decliningCloses returns n closes falling steadily -- enough bars of pure
// losses that RSI(2) reads near 0 on the last bar.
func decliningCloses(n int) []float64 {
	out := make([]float64, n)
	price := 200.0
	for i := 0; i < n; i++ {
		price -= 0.5
		out[i] = price
	}
	return out
}

// risingCloses is decliningCloses's mirror -- RSI(2) reads near 100.
func risingCloses(n int) []float64 {
	out := make([]float64, n)
	price := 100.0
	for i := 0; i < n; i++ {
		price += 0.5
		out[i] = price
	}
	return out
}

func rsi2Below30() CustomRuleDefinition {
	return CustomRuleDefinition{
		Entry: RuleGroup{Conditions: []RuleCondition{
			{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "<", Right: RuleExpr{Indicator: "CONST", Value: 30}},
		}},
		Exit: RuleGroup{Conditions: []RuleCondition{
			{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: ">", Right: RuleExpr{Indicator: "CONST", Value: 80}},
		}},
		MaxPositions: 10,
	}
}

func baseCtx(universe []marketdata.Symbol, candles map[string][]marketdata.Candle, positions map[string]models.Position, def CustomRuleDefinition) StrategyContext {
	raw, _ := jsonRoundTrip(def)
	return StrategyContext{
		Universe: universe, Candles: candles, CurrentPositions: positions,
		Exitable: nil, Config: raw, Capital: 100000, Now: time.Now(),
	}
}

// jsonRoundTrip mirrors how a real Strategy.Config round-trips: the
// definition is marshaled the same way the handler persists it, then parsed
// back into the same StrategyConfig map[string]interface{} shape
// CustomRuleStrategy actually receives from engine.go/live.go/backtest.go.
func jsonRoundTrip(def CustomRuleDefinition) (StrategyConfig, error) {
	b, err := json.Marshal(def)
	if err != nil {
		return nil, err
	}
	return ParseStrategyConfig(string(b)), nil
}

func TestCustomRuleStrategyEntryFiresOnThreshold(t *testing.T) {
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(decliningCloses(40))}
	ctx := baseCtx(universe, candles, map[string]models.Position{}, rsi2Below30())

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(result.Targets))
	}
	if result.Targets[0].Symbol != "AAA" || result.Targets[0].TargetWeight <= 0 {
		t.Errorf("unexpected target: %+v", result.Targets[0])
	}
	if result.Targets[0].TriggeredRule != "custom_rule_entry" {
		t.Errorf("TriggeredRule = %q, want custom_rule_entry", result.Targets[0].TriggeredRule)
	}
}

func TestCustomRuleStrategyNoEntryWhenConditionFalse(t *testing.T) {
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(risingCloses(40))}
	ctx := baseCtx(universe, candles, map[string]models.Position{}, rsi2Below30())

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 0 {
		t.Fatalf("expected no targets for a strongly rising series (RSI(2) should be high, not < 30), got %d", len(result.Targets))
	}
}

func TestCustomRuleStrategyCrossedAbove(t *testing.T) {
	closes := make([]float64, 40)
	for i := 0; i < 38; i++ {
		closes[i] = 100
	}
	closes[38] = 100 // yesterday: fast(3)=100 <= slow(5)=100
	closes[39] = 130 // today: fast(3)=110 > slow(5)=106

	def := CustomRuleDefinition{
		Entry: RuleGroup{Conditions: []RuleCondition{
			{Left: RuleExpr{Indicator: "SMA", Period: 3}, Comparator: "crossed_above", Right: RuleExpr{Indicator: "SMA", Period: 5}},
		}},
		Exit:         RuleGroup{Conditions: []RuleCondition{{Left: RuleExpr{Indicator: "SMA", Period: 3}, Comparator: "crossed_below", Right: RuleExpr{Indicator: "SMA", Period: 5}}}},
		MaxPositions: 5,
	}
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(closes)}
	ctx := baseCtx(universe, candles, map[string]models.Position{}, def)

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected the SMA(3)/SMA(5) golden cross to fire an entry, got %d targets", len(result.Targets))
	}
}

func TestCustomRuleStrategyANDRequiresBothConditions(t *testing.T) {
	// RSI(2) < 30 AND VOLUME_RATIO(10) > 2 -- declining price gives the RSI
	// leg, but volume stays flat (ratio ~1), so the AND group must not fire.
	closes := decliningCloses(40)
	candles := candlesFromCloses(closes)

	def := CustomRuleDefinition{
		Entry: RuleGroup{Operator: "AND", Conditions: []RuleCondition{
			{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "<", Right: RuleExpr{Indicator: "CONST", Value: 30}},
			{Left: RuleExpr{Indicator: "VOLUME_RATIO", Period: 10}, Comparator: ">", Right: RuleExpr{Indicator: "CONST", Value: 2}},
		}},
		Exit:         RuleGroup{Conditions: []RuleCondition{{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: ">", Right: RuleExpr{Indicator: "CONST", Value: 80}}}},
		MaxPositions: 5,
	}
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	ctx := baseCtx(universe, map[string][]marketdata.Candle{"AAA": candles}, map[string]models.Position{}, def)

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 0 {
		t.Fatalf("expected AND group to require both legs (volume didn't spike), got %d targets", len(result.Targets))
	}

	// Now spike today's volume 3x the trailing average -- both legs true, AND fires.
	candles[len(candles)-1].Volume = 3000
	ctx = baseCtx(universe, map[string][]marketdata.Candle{"AAA": candles}, map[string]models.Position{}, def)
	result = CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected AND group to fire once both legs hold, got %d targets", len(result.Targets))
	}
}

func TestCustomRuleStrategyORFiresOnEitherLeg(t *testing.T) {
	// RSI(2) < 10 OR RSI(2) > 90 -- a plain declining series only satisfies
	// the first leg, never both.
	def := CustomRuleDefinition{
		Entry: RuleGroup{Operator: "OR", Conditions: []RuleCondition{
			{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "<", Right: RuleExpr{Indicator: "CONST", Value: 10}},
			{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: ">", Right: RuleExpr{Indicator: "CONST", Value: 90}},
		}},
		Exit:         RuleGroup{Conditions: []RuleCondition{{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "==", Right: RuleExpr{Indicator: "CONST", Value: 50}}}},
		MaxPositions: 5,
	}
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(decliningCloses(40))}
	ctx := baseCtx(universe, candles, map[string]models.Position{}, def)

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected the OR group's first leg (RSI < 10) to fire an entry, got %d targets", len(result.Targets))
	}
}

func TestCustomRuleStrategySkipsInsufficientHistory(t *testing.T) {
	def := rsi2Below30()
	def.Entry.Conditions[0].Left.Period = 200 // requiredHistory now needs 210 bars
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(decliningCloses(40))} // far short
	ctx := baseCtx(universe, candles, map[string]models.Position{}, def)

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 0 {
		t.Fatalf("expected a symbol with insufficient history for the configured period to be skipped, got %d targets", len(result.Targets))
	}
}

func TestCustomRuleStrategyExitRuleClosesHeldPosition(t *testing.T) {
	def := rsi2Below30() // exit: RSI(2) > 80
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(risingCloses(40))} // RSI(2) near 100
	positions := map[string]models.Position{"AAA": {Symbol: "AAA", Qty: 10, AvgCost: 90}}
	ctx := baseCtx(universe, candles, positions, def)
	ctx.Exitable = map[string]bool{"AAA": true}

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected the held position's exit rule to fire, got %d targets", len(result.Targets))
	}
	if result.Targets[0].TargetWeight != 0 || result.Targets[0].TriggeredRule != "custom_rule_exit" {
		t.Errorf("unexpected exit target: %+v", result.Targets[0])
	}
}

func TestCustomRuleStrategyStopLossClosesHeldPosition(t *testing.T) {
	// Exit rule set to something that can't fire on this data (RSI < 5 on a
	// flat series never happens), isolating the stop-loss path.
	def := CustomRuleDefinition{
		Entry:        RuleGroup{Conditions: []RuleCondition{{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "<", Right: RuleExpr{Indicator: "CONST", Value: 30}}}},
		Exit:         RuleGroup{Conditions: []RuleCondition{{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "<", Right: RuleExpr{Indicator: "CONST", Value: 5}}}},
		MaxPositions: 5,
		StopLossType: "percent",
		StopLossPct:  5, // 5%
	}
	closes := make([]float64, 40)
	for i := range closes {
		closes[i] = 100
	}
	universe := []marketdata.Symbol{{Ticker: "AAA"}}
	candles := map[string][]marketdata.Candle{"AAA": candlesFromCloses(closes)}
	// Bought at 100, now at 100 but a stop 5% below avgCost (95) means the
	// position should NOT exit yet (last close 100 > 95).
	positions := map[string]models.Position{"AAA": {Symbol: "AAA", Qty: 10, AvgCost: 100}}
	ctx := baseCtx(universe, candles, positions, def)
	ctx.Exitable = map[string]bool{"AAA": true}
	if result := CustomRuleStrategy(ctx); len(result.Targets) != 0 {
		t.Fatalf("expected no exit while price is above the stop, got %d targets", len(result.Targets))
	}

	// Now the position was bought higher (avgCost 200) -- 5% stop sits at
	// 190, well above the last close of 100, so it should trigger.
	positions = map[string]models.Position{"AAA": {Symbol: "AAA", Qty: 10, AvgCost: 200}}
	ctx = baseCtx(universe, candles, positions, def)
	ctx.Exitable = map[string]bool{"AAA": true}
	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 || result.Targets[0].TriggeredRule != "custom_rule_stop" {
		t.Fatalf("expected the stop-loss to close the position, got %+v", result.Targets)
	}
}

func TestCustomRuleStrategyRespectsMaxPositions(t *testing.T) {
	def := rsi2Below30()
	def.MaxPositions = 1
	universe := []marketdata.Symbol{{Ticker: "AAA"}, {Ticker: "BBB"}, {Ticker: "CCC"}}
	candles := map[string][]marketdata.Candle{
		"AAA": candlesFromCloses(decliningCloses(40)),
		"BBB": candlesFromCloses(decliningCloses(40)),
		"CCC": candlesFromCloses(decliningCloses(40)),
	}
	ctx := baseCtx(universe, candles, map[string]models.Position{}, def)

	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected maxPositions=1 to cap entries at 1 across 3 qualifying symbols, got %d", len(result.Targets))
	}
}

func TestCustomRuleStrategyEmptyEntryReturnsNoTargets(t *testing.T) {
	ctx := baseCtx([]marketdata.Symbol{{Ticker: "AAA"}}, map[string][]marketdata.Candle{"AAA": candlesFromCloses(decliningCloses(40))}, map[string]models.Position{}, CustomRuleDefinition{})
	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 0 {
		t.Errorf("expected a definition with no entry conditions to produce no targets, got %d", len(result.Targets))
	}
}

func TestValidateCustomRuleDefinition(t *testing.T) {
	valid := rsi2Below30()
	if err := ValidateCustomRuleDefinition(valid); err != nil {
		t.Errorf("expected the base valid definition to pass, got %v", err)
	}

	cases := []struct {
		name string
		def  CustomRuleDefinition
	}{
		{"no entry conditions", CustomRuleDefinition{Exit: valid.Exit, MaxPositions: 5}},
		{"no exit and no stop-loss", CustomRuleDefinition{Entry: valid.Entry, MaxPositions: 5}},
		{"unknown comparator", func() CustomRuleDefinition {
			d := valid
			d.Entry.Conditions[0].Comparator = "~="
			return d
		}()},
		{"unknown indicator", func() CustomRuleDefinition {
			d := valid
			d.Entry.Conditions[0].Left.Indicator = "MOON_PHASE"
			return d
		}()},
		{"period out of bounds", func() CustomRuleDefinition {
			d := valid
			d.Entry.Conditions[0].Left.Period = 999
			return d
		}()},
		{"maxPositions too high", func() CustomRuleDefinition {
			d := valid
			d.MaxPositions = 500
			return d
		}()},
		{"bad stop-loss type", func() CustomRuleDefinition {
			d := valid
			d.StopLossType = "vibes"
			return d
		}()},
		{"too many entry conditions", func() CustomRuleDefinition {
			d := valid
			d.Entry.Conditions = make([]RuleCondition, maxRuleConditionsPerGroup+1)
			for i := range d.Entry.Conditions {
				d.Entry.Conditions[i] = valid.Entry.Conditions[0]
			}
			return d
		}()},
		{"too many exit conditions", func() CustomRuleDefinition {
			d := valid
			d.Exit.Conditions = make([]RuleCondition, maxRuleConditionsPerGroup+1)
			for i := range d.Exit.Conditions {
				d.Exit.Conditions[i] = valid.Exit.Conditions[0]
			}
			return d
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateCustomRuleDefinition(tc.def); err == nil {
				t.Errorf("expected validation to reject %q, got nil error", tc.name)
			}
		})
	}
}

// TestValidateCustomRuleDefinitionAllowsExactlyTheConditionCap is the
// boundary companion to the "too many ... conditions" cases above --
// exactly maxRuleConditionsPerGroup must still be accepted, not just
// rejected past it.
func TestValidateCustomRuleDefinitionAllowsExactlyTheConditionCap(t *testing.T) {
	valid := rsi2Below30()
	d := valid
	d.Entry.Conditions = make([]RuleCondition, maxRuleConditionsPerGroup)
	for i := range d.Entry.Conditions {
		d.Entry.Conditions[i] = valid.Entry.Conditions[0]
	}
	if err := ValidateCustomRuleDefinition(d); err != nil {
		t.Errorf("exactly %d entry conditions should be accepted, got error: %v", maxRuleConditionsPerGroup, err)
	}
}

// TestCustomRuleStrategyMemoizationDoesNotChangeResults is the correctness
// check for evalIndicatorMemo (W4-02): a rule tree that references the
// SAME expression from more than one condition -- which the memo cache now
// serves from a single computed value instead of recomputing -- must
// produce EXACTLY the same entry decision a strategy with no repeated
// expressions would. Deliberately built with 8 conditions all requiring
// the identical RSI(2) < 30 check to hold (AND), so a caching bug that
// returned a stale or wrong value for a repeated key would show up as a
// spurious pass or fail here, not just "happens to still work."
func TestCustomRuleStrategyMemoizationDoesNotChangeResults(t *testing.T) {
	repeated := RuleCondition{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: "<", Right: RuleExpr{Indicator: "CONST", Value: 30}}
	conditions := make([]RuleCondition, 8)
	for i := range conditions {
		conditions[i] = repeated
	}
	def := CustomRuleDefinition{
		Entry:        RuleGroup{Operator: ruleOpAND, Conditions: conditions},
		Exit:         RuleGroup{Conditions: []RuleCondition{{Left: RuleExpr{Indicator: "RSI", Period: 2}, Comparator: ">", Right: RuleExpr{Indicator: "CONST", Value: 80}}}},
		MaxPositions: 5, PositionSizePct: 0.2,
	}

	universe := []marketdata.Symbol{{Ticker: "TEST"}}
	// RSI(2) reads near 0 on the last bar -- every repeated condition should hold.
	candles := map[string][]marketdata.Candle{"TEST": candlesFromCloses(decliningCloses(60))}
	ctx := baseCtx(universe, candles, map[string]models.Position{}, def)
	result := CustomRuleStrategy(ctx)
	if len(result.Targets) != 1 {
		t.Fatalf("expected exactly one entry target with all 8 repeated conditions satisfied, got %d targets", len(result.Targets))
	}
	if result.Targets[0].Symbol != "TEST" {
		t.Errorf("target symbol = %q, want TEST", result.Targets[0].Symbol)
	}
}
