package engine

import (
	"fmt"
	"sort"
)

// BlendComponent is one strategy inside a blended automation -- see
// BlendedStrategy. Snapshotted at blend-creation time (name, engine key,
// and the component's own config, see api/handlers/strategy.go's
// CreateBlend) rather than re-resolved from the strategies table on every
// tick -- avoids a database read in the hot tick loop (the same
// "avoid repeated reads" reasoning StrategyContext's own doc comment
// gives) and keeps a deployed blend's behavior stable even if the
// underlying marketplace strategy's own defaults change later.
type BlendComponent struct {
	StrategyID string
	Name       string
	EngineKey  string
	Weight     float64
	Config     StrategyConfig
}

// parseBlendComponents reads Strategy.Config["components"] for a
// "blended" strategy. Anything malformed (wrong shape, an engine key that
// no longer exists) is skipped rather than failing the whole blend --
// same defensive spirit as the rest of this codebase's under-specified
// JSON handling elsewhere (see motilaloswal's extractField/extractString).
func parseBlendComponents(cfg StrategyConfig) []BlendComponent {
	raw, ok := cfg["components"]
	if !ok {
		return nil
	}
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}

	out := make([]BlendComponent, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		comp := BlendComponent{
			StrategyID: strFromAny(m["strategy_id"]),
			Name:       strFromAny(m["name"]),
			EngineKey:  strFromAny(m["engine_key"]),
			Weight:     floatFromAny(m["weight"]),
		}
		if sub, ok := m["config"].(map[string]interface{}); ok {
			comp.Config = StrategyConfig(sub)
		} else {
			comp.Config = StrategyConfig{}
		}
		if comp.EngineKey != "" && comp.Weight > 0 {
			out = append(out, comp)
		}
	}
	return out
}

func strFromAny(v interface{}) string {
	s, _ := v.(string)
	return s
}

func floatFromAny(v interface{}) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	}
	return 0
}

// BlendedStrategy combines 2-3 existing strategies' target weights into
// one, each scaled by its configured share of the blend -- e.g. 60%
// Momentum Rotation + 40% Trend Guardian. Every component is evaluated
// fresh on every call rather than retaining its own independent rebalance
// pacing: each component is a pure function of the current candle data
// passed in via ctx, so asking it "early" (relative to whatever cadence it
// would normally run at standalone) just recomputes the same answer it
// would give anyway -- there's no staleness to guard against, only some
// harmless, cheap recomputation. A symbol two components both want gets
// combined exposure; the existing single-position risk cap (see
// internal/risk/exposure.go) already bounds how large that combination is
// allowed to get, so blending needs no new cap of its own.
func BlendedStrategy(ctx StrategyContext) StrategyResult {
	components := parseBlendComponents(ctx.Config)
	if len(components) == 0 {
		return StrategyResult{}
	}

	combined := make(map[string]float64)
	reason := make(map[string]string)
	triggeredRule := make(map[string]string)
	stopLoss := make(map[string]*float64)
	bestWeight := make(map[string]float64)
	minRebalance := 0

	for _, comp := range components {
		subFn, ok := StrategyRegistry[comp.EngineKey]
		if !ok {
			continue // unregistered/removed engine key -- skip, don't fail the whole blend
		}
		subCtx := ctx
		subCtx.Config = comp.Config
		subResult := subFn(subCtx)

		for _, t := range subResult.Targets {
			combined[t.Symbol] += t.TargetWeight * comp.Weight
			// Reason/stop attribution comes from whichever component
			// holds the largest share for this symbol -- arbitrary among
			// ties, but deterministic per blend since weights are fixed
			// at creation time.
			if comp.Weight >= bestWeight[t.Symbol] {
				bestWeight[t.Symbol] = comp.Weight
				reason[t.Symbol] = fmt.Sprintf("%s (%.0f%% of blend): %s", comp.Name, comp.Weight*100, t.Reason)
				triggeredRule[t.Symbol] = t.TriggeredRule
				stopLoss[t.Symbol] = t.StopLossPrice
			}
		}
		if subResult.RebalanceIntervalMinutes > 0 && (minRebalance == 0 || subResult.RebalanceIntervalMinutes < minRebalance) {
			minRebalance = subResult.RebalanceIntervalMinutes
		}
	}

	targets := make([]TargetPosition, 0, len(combined))
	for symbol, weight := range combined {
		targets = append(targets, TargetPosition{
			Symbol: symbol, TargetWeight: weight,
			StopLossPrice: stopLoss[symbol],
			Reason:        reason[symbol], TriggeredRule: triggeredRule[symbol],
		})
	}
	// Deterministic order -- map iteration isn't, and the journal/tests
	// benefit from stable output for the same inputs.
	sort.Slice(targets, func(i, j int) bool { return targets[i].Symbol < targets[j].Symbol })

	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: minRebalance}
}

func init() {
	StrategyRegistry["blended"] = BlendedStrategy
}
