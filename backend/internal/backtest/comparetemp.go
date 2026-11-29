package backtest

// Temporary, not-committed research helper: identical to Run() except it
// loads the universe's market history ONCE and replays two different
// registered strategies against that same loaded data, instead of paying
// for a full ~2500-symbol history fetch from the remote Supabase pooler
// once per Run() call. Built for comparing two exit-rule variants of the
// same strategy (see cmd/breakoutcompare) without doubling the slowest part
// of the whole run. No Windows support -- aggregate only, this is a research
// tool, not a replacement for Run().
//
// Delete this file after use; never commit it.

import (
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"fmt"
)

func RunPair(engineKeyA, engineKeyB string, cfg Config) (Result, Result, error) {
	stratFnA, ok := engine.StrategyRegistry[engineKeyA]
	if !ok {
		return Result{}, Result{}, fmt.Errorf("backtest: no strategy registered for engine key %q", engineKeyA)
	}
	stratFnB, ok := engine.StrategyRegistry[engineKeyB]
	if !ok {
		return Result{}, Result{}, fmt.Errorf("backtest: no strategy registered for engine key %q", engineKeyB)
	}
	if cfg.Capital <= 0 {
		cfg.Capital = 100000
	}
	if len(cfg.Universe) == 0 {
		cfg.Universe = marketdata.NSESymbols
	}

	fullCandles, barsAvailable := loadUniverse(cfg.Universe, true)
	fullCandles = engine.ResampleForTimeframe(fullCandles, cfg.Timeframe, cfg.CustomTimeframeDays)
	days := tradingDays(fullCandles)
	if len(days) < 2 {
		return Result{}, Result{}, ErrNoUsableHistory
	}
	ppy := periodsPerYear(cfg.Timeframe)

	truncated := 0
	if len(days) > maxReplayDays {
		truncated = len(days) - maxReplayDays
		days = days[truncated:]
	}

	assumptions := []string{
		fmt.Sprintf("Fills at same-%s close, %.2f%% transaction cost per trade, no slippage model beyond that.", barWord(cfg.Timeframe), transactionCostBps/100),
		"Position sizing is TargetWeight × capital directly -- the Risk Engine is not applied.",
		replayWindowAssumption(days, truncated, cfg.Timeframe),
		fmt.Sprintf("Ranked over a %d-symbol universe.", len(cfg.Universe)),
	}

	strategyCfg := engine.ParseStrategyConfig(cfg.StrategyConfigJSON)

	aggA := simulate(stratFnA, strategyCfg, cfg.Universe, fullCandles, days, 0, len(days), cfg.Capital, ppy, nil)
	aggB := simulate(stratFnB, strategyCfg, cfg.Universe, fullCandles, days, 0, len(days), cfg.Capital, ppy, nil)

	resA := Result{StrategyEngineKey: engineKeyA, Aggregate: aggA, BarsAvailable: barsAvailable, Assumptions: assumptions}
	resB := Result{StrategyEngineKey: engineKeyB, Aggregate: aggB, BarsAvailable: barsAvailable, Assumptions: assumptions}
	return resA, resB, nil
}

// RunSweep loads history ONCE and replays multiple StrategyConfig variants
// of the SAME registered strategy against it -- for parameter sweeps (e.g.
// several atrStopMultiple values) without a separate network fetch per
// variant. Each variant is run three ways: the full replayed period, and an
// even first/second half split -- a candidate change is only worth trusting
// if it holds up on BOTH halves, not just the full-period aggregate (which
// a single lucky/unlucky stretch can dominate). Returns (full, firstHalf,
// secondHalf), one Result per configJSONs entry, same order.
func RunSweep(engineKey string, configJSONs []string, cfg Config) ([]Result, []Result, []Result, error) {
	stratFn, ok := engine.StrategyRegistry[engineKey]
	if !ok {
		return nil, nil, nil, fmt.Errorf("backtest: no strategy registered for engine key %q", engineKey)
	}
	if cfg.Capital <= 0 {
		cfg.Capital = 100000
	}
	if len(cfg.Universe) == 0 {
		cfg.Universe = marketdata.NSESymbols
	}

	fullCandles, barsAvailable := loadUniverse(cfg.Universe, true)
	fullCandles = engine.ResampleForTimeframe(fullCandles, cfg.Timeframe, cfg.CustomTimeframeDays)
	days := tradingDays(fullCandles)
	if len(days) < 2 {
		return nil, nil, nil, ErrNoUsableHistory
	}
	ppy := periodsPerYear(cfg.Timeframe)

	truncated := 0
	if len(days) > maxReplayDays {
		truncated = len(days) - maxReplayDays
		days = days[truncated:]
	}
	mid := len(days) / 2

	assumptions := []string{
		fmt.Sprintf("Fills at same-%s close, %.2f%% transaction cost per trade, no slippage model beyond that.", barWord(cfg.Timeframe), transactionCostBps/100),
		"Position sizing is TargetWeight × capital directly -- the Risk Engine is not applied.",
		replayWindowAssumption(days, truncated, cfg.Timeframe),
	}

	full := make([]Result, len(configJSONs))
	firstHalf := make([]Result, len(configJSONs))
	secondHalf := make([]Result, len(configJSONs))
	for i, configJSON := range configJSONs {
		strategyCfg := engine.ParseStrategyConfig(configJSON)
		full[i] = Result{StrategyEngineKey: engineKey, BarsAvailable: barsAvailable, Assumptions: assumptions,
			Aggregate: simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, 0, len(days), cfg.Capital, ppy, nil)}
		firstHalf[i] = Result{StrategyEngineKey: engineKey, BarsAvailable: barsAvailable, Assumptions: assumptions,
			Aggregate: simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, 0, mid, cfg.Capital, ppy, nil)}
		secondHalf[i] = Result{StrategyEngineKey: engineKey, BarsAvailable: barsAvailable, Assumptions: assumptions,
			Aggregate: simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, mid, len(days), cfg.Capital, ppy, nil)}
	}
	return full, firstHalf, secondHalf, nil
}

// Variant is one (engine key, config) pair for RunVariants.
type Variant struct {
	EngineKey  string
	ConfigJSON string
}

// RunVariants generalizes RunPair/RunSweep to N variants that can each use a
// DIFFERENT registered strategy function (not just different configs of the
// same one) -- for comparing genuinely different rule variants (e.g. an
// entry-side confirmation filter vs the original) while still loading
// history once and checking full/first-half/second-half robustness like
// RunSweep does.
func RunVariants(variants []Variant, cfg Config) ([]Result, []Result, []Result, error) {
	if cfg.Capital <= 0 {
		cfg.Capital = 100000
	}
	if len(cfg.Universe) == 0 {
		cfg.Universe = marketdata.NSESymbols
	}

	fullCandles, barsAvailable := loadUniverse(cfg.Universe, true)
	fullCandles = engine.ResampleForTimeframe(fullCandles, cfg.Timeframe, cfg.CustomTimeframeDays)
	days := tradingDays(fullCandles)
	if len(days) < 2 {
		return nil, nil, nil, ErrNoUsableHistory
	}
	ppy := periodsPerYear(cfg.Timeframe)

	truncated := 0
	if len(days) > maxReplayDays {
		truncated = len(days) - maxReplayDays
		days = days[truncated:]
	}
	mid := len(days) / 2

	assumptions := []string{
		fmt.Sprintf("Fills at same-%s close, %.2f%% transaction cost per trade, no slippage model beyond that.", barWord(cfg.Timeframe), transactionCostBps/100),
		"Position sizing is TargetWeight × capital directly -- the Risk Engine is not applied.",
		replayWindowAssumption(days, truncated, cfg.Timeframe),
	}

	full := make([]Result, len(variants))
	firstHalf := make([]Result, len(variants))
	secondHalf := make([]Result, len(variants))
	for i, v := range variants {
		stratFn, ok := engine.StrategyRegistry[v.EngineKey]
		if !ok {
			return nil, nil, nil, fmt.Errorf("backtest: no strategy registered for engine key %q", v.EngineKey)
		}
		strategyCfg := engine.ParseStrategyConfig(v.ConfigJSON)
		full[i] = Result{StrategyEngineKey: v.EngineKey, BarsAvailable: barsAvailable, Assumptions: assumptions,
			Aggregate: simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, 0, len(days), cfg.Capital, ppy, nil)}
		firstHalf[i] = Result{StrategyEngineKey: v.EngineKey, BarsAvailable: barsAvailable, Assumptions: assumptions,
			Aggregate: simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, 0, mid, cfg.Capital, ppy, nil)}
		secondHalf[i] = Result{StrategyEngineKey: v.EngineKey, BarsAvailable: barsAvailable, Assumptions: assumptions,
			Aggregate: simulate(stratFn, strategyCfg, cfg.Universe, fullCandles, days, mid, len(days), cfg.Capital, ppy, nil)}
	}
	return full, firstHalf, secondHalf, nil
}
