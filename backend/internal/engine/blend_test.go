package engine

import "testing"

func closeEnough(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-9
}

func TestBlendedStrategy(t *testing.T) {
	// Two synthetic sub-strategies, registered for this test only -- isolates
	// BlendedStrategy's own weighted-sum aggregation from any real
	// strategy's market logic.
	StrategyRegistry["test_a"] = func(ctx StrategyContext) StrategyResult {
		return StrategyResult{
			Targets:                  []TargetPosition{{Symbol: "AAA", TargetWeight: 1.0, Reason: "a wants AAA"}},
			RebalanceIntervalMinutes: 60,
		}
	}
	StrategyRegistry["test_b"] = func(ctx StrategyContext) StrategyResult {
		return StrategyResult{
			Targets: []TargetPosition{
				{Symbol: "AAA", TargetWeight: 0.5, Reason: "b wants some AAA too"},
				{Symbol: "BBB", TargetWeight: 1.0, Reason: "b wants BBB"},
			},
			RebalanceIntervalMinutes: 240,
		}
	}
	defer func() {
		delete(StrategyRegistry, "test_a")
		delete(StrategyRegistry, "test_b")
	}()

	cfg := StrategyConfig{
		"components": []interface{}{
			map[string]interface{}{"strategy_id": "1", "name": "A", "engine_key": "test_a", "weight": 0.6, "config": map[string]interface{}{}},
			map[string]interface{}{"strategy_id": "2", "name": "B", "engine_key": "test_b", "weight": 0.4, "config": map[string]interface{}{}},
		},
	}

	result := BlendedStrategy(StrategyContext{Config: cfg})

	got := map[string]float64{}
	for _, tgt := range result.Targets {
		got[tgt.Symbol] = tgt.TargetWeight
	}

	// AAA: 1.0*0.6 (from A) + 0.5*0.4 (from B) = 0.8
	if want := 0.8; !closeEnough(got["AAA"], want) {
		t.Errorf("AAA weight = %v, want %v", got["AAA"], want)
	}
	// BBB: 1.0*0.4 (from B only) = 0.4
	if want := 0.4; !closeEnough(got["BBB"], want) {
		t.Errorf("BBB weight = %v, want %v", got["BBB"], want)
	}
	// Rebalance cadence follows the most frequent component: min(60, 240) = 60
	if result.RebalanceIntervalMinutes != 60 {
		t.Errorf("RebalanceIntervalMinutes = %d, want 60", result.RebalanceIntervalMinutes)
	}
}

func TestBlendedStrategyEmptyComponents(t *testing.T) {
	result := BlendedStrategy(StrategyContext{Config: StrategyConfig{}})
	if len(result.Targets) != 0 {
		t.Errorf("expected no targets for a blend with no components, got %d", len(result.Targets))
	}
}

func TestBlendedStrategySkipsUnknownEngineKey(t *testing.T) {
	cfg := StrategyConfig{
		"components": []interface{}{
			map[string]interface{}{"strategy_id": "1", "name": "Ghost", "engine_key": "does_not_exist", "weight": 1.0, "config": map[string]interface{}{}},
		},
	}
	result := BlendedStrategy(StrategyContext{Config: cfg})
	if len(result.Targets) != 0 {
		t.Errorf("expected an unregistered component to be skipped, got %d targets", len(result.Targets))
	}
}
