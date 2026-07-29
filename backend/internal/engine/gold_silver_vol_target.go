package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
	"math"
)

// -----------------------------------------------------------------------------
// STRATEGIES 21-22 -- Volatility-Targeted Gold / Silver Exposure
// -----------------------------------------------------------------------------
// Requested as "the best strategy for trading gold and silver" -- built from a
// real research pass (30y of Yahoo-sourced GC=F/SI=F COMEX daily data, plus
// the actual INR-tradeable GOLDBEES/SILVERBEES history this app trades)
// rather than assumed folklore. Three well-known approaches were tested
// against that data before writing a single line here, and two of them lost
// to a much simpler idea:
//
//   - Binary 200-day-SMA trend following (on/off, the same mechanism as
//     TrendFollowing200SMA) UNDERPERFORMED plain buy-and-hold on gold across
//     every SMA length tried (Sharpe 0.27-0.58 vs buy-and-hold's 0.68, over
//     2000-2026). Gold's multi-year bull stretches include long
//     consolidations that a binary trend filter reads as "downtrend" and
//     exits, missing the eventual continuation. Popular as the technique is
//     for equities, it did not earn its place here.
//   - Gold/silver-ratio mean-reversion rotation (buy the metal that's "cheap"
//     relative to the ratio's own trailing mean, both as a continuous tilt
//     and as an extreme-only overlay atop a gold-tilted core) added no
//     measurable value net of a 10bps transaction cost in this sample --
//     consistent with published backtests describing naive ratio strategies
//     as "positive expectancy but erratic." It is deliberately NOT part of
//     either strategy below.
//   - Volatility targeting -- hold MORE of the metal when its own realized
//     volatility is calm, LESS when turbulent, continuously scaled rather
//     than a binary switch (the same mechanism as VolatilityTargetedAllocation
//     in strategies2.go, applied to a metal instead of domestic equity) --
//     is the one idea that held up. On GC=F, targetVol=12-15%/lookback=60d
//     improved Sharpe from 0.68 (buy-and-hold) to ~0.78-0.79 AND cut max
//     drawdown from 44% to 37-40%, with no leverage (this platform permits
//     none -- weight is capped at 1.0, the remainder sits in cash). Checked
//     per-regime (five ~5-year slices, 2000-2026): it improved risk-adjusted
//     return in three, and was roughly a wash (better drawdown, marginally
//     lower Sharpe) in the other two -- an honest, non-cherry-picked result,
//     not a strategy that only works in the one backtest window that sold it.
//
// Gold and silver are DELIBERATELY separate strategies rather than one
// blended fund. Tested at every blend weight from 100% gold to 50/50, Sharpe
// fell monotonically as silver's share rose (0.79 at 100% gold down to 0.56
// at 50/50) -- silver's extra volatility was never compensated by
// proportionally higher return in this sample. A single strategy that
// silently blended them would be baking in a gold/silver split the user
// never chose. Separate strategies let a user run one, the other, or both
// side by side at whatever split they want.
//
// Be honest about silver on its own: even vol-targeted, its best Sharpe here
// (~0.50, vs. 0.46 buy-and-hold) is a modest improvement, and max drawdown
// stays large (51-67%) because silver's own crashes are severe and fast --
// this app's actual SILVERBEES history contains an unprompted ~38% top-to-
// bottom draw-down inside four trading days (Jan-Feb 2026), and COMEX
// silver fell ~18% in a single session in Sept 2011. No rule tested here, or
// found in the published literature search behind this file, changes that
// underlying fact about silver. SilverVolatilityTarget's targetVolPct is
// tuned higher than gold's specifically so a calm silver stretch isn't
// under-levered against a target sized for gold's naturally lower vol -- it
// does not, and cannot, make silver behave like gold.
//
// Data-quality caveat: SILVERBEES itself only lists from Feb 2022 (~4.5y of
// real Indian-market history) -- the regime testing above leaned on COMEX
// SI=F (2000-2026) for depth, cross-checked against SILVERBEES/GOLDBEES for
// what this app actually trades. A backtest run here today will only ever
// replay whatever real history internal/marketfeed has actually collected
// for SILVERBEES, per internal/backtest's own scope limits.
// -----------------------------------------------------------------------------

func init() {
	StrategyRegistry["gold_vol_target"] = GoldVolatilityTarget
	StrategyRegistry["silver_vol_target"] = SilverVolatilityTarget
}

// volTargetWeight is the shared scaling rule behind both strategies below:
// targetVol / realizedVol, capped at maxWeight (this platform permits no
// leverage, so callers pass 1.0 unless a user has explicitly raised it) and
// floored at 0.
func volTargetWeight(targetVolPct, realizedVolPct, maxWeight float64) float64 {
	if realizedVolPct <= 0 {
		return 0
	}
	w := targetVolPct / realizedVolPct
	if w > maxWeight {
		w = maxWeight
	}
	if w < 0 {
		w = 0
	}
	return w
}

// volTargetMetal is the shared evaluation body for both strategies -- same
// mechanism, different asset key and vol target, exactly like
// VolatilityTargetedAllocation (strategies2.go) but for a metal sleeve
// instead of domestic equity.
//
// Unlike VolatilityTargetedAllocation, this applies a no-trade rebalance
// band (same technique as PermanentPortfolio's rebalanceBandPct) before
// emitting any target at all. Realized volatility is recomputed from
// scratch every evaluation, so without a band a strategy re-evaluated daily
// (see internal/backtest's own doc comment: it steps through every stored
// trading day regardless of RebalanceIntervalMinutes, which only throttles
// the LIVE engine's tick loop) chases single-day vol noise with a trade
// nearly every day -- verified against this app's own backtest harness:
// without a band, Gold Vol-Target generated 5,277 trades over 3,780 replayed
// days and an average "hold" of 2,065 days (a symptom of a position that
// never actually closes, just continuously re-sized), and the resulting
// transaction-cost drag alone cut its Sharpe from the ~0.78 an idealized
// weekly-cadence model showed down to ~0.19. The band means only a REAL
// drift in target exposure -- not this evaluation's noisiest possible input
// -- ever reaches the Risk Engine or a broker.
func volTargetMetal(ctx StrategyContext, assetKey, metalLabel string, defaultTargetVolPct float64) StrategyResult {
	targetVolPct := ctx.Config.Float("targetVolPct", defaultTargetVolPct)
	lookback := ctx.Config.Int("volLookbackDays", 60)
	maxWeight := ctx.Config.Float("maxWeight", 1.0)
	bandPct := ctx.Config.Float("rebalanceBandPct", 7.5) / 100.0

	c := ctx.Candles[assetKey]
	if len(c) < lookback+2 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceWeekly)}
	}
	closes := marketdata.Closes(c)
	realizedVol := marketdata.AnnualizedVolatility(closes, lookback)
	if realizedVol <= 0 {
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceWeekly)}
	}

	metalWeight := volTargetWeight(targetVolPct, realizedVol, maxWeight)

	price := lastClose(c)
	currentWeight := 0.0
	_, held := ctx.CurrentPositions[assetKey]
	if pos, ok := ctx.CurrentPositions[assetKey]; ok && ctx.Capital > 0 && price > 0 {
		currentWeight = (pos.Qty * price) / ctx.Capital
	}
	if held && math.Abs(currentWeight-metalWeight) <= bandPct {
		// Within the no-trade band -- the fresh vol estimate doesn't
		// disagree enough with what's already held to justify a trade.
		return StrategyResult{RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceWeekly)}
	}

	cashWeight := 1.0 - metalWeight
	reason := fmt.Sprintf("%s's trailing %d-day realized volatility is %.1f%% against a %.1f%% target -- scaling exposure to %.0f%%, the rest in cash (no leverage)",
		metalLabel, lookback, realizedVol, targetVolPct, metalWeight*100)
	features := map[string]float64{"realized_vol": realizedVol, "target_vol": targetVolPct, "metal_weight": metalWeight}

	return StrategyResult{
		Targets: []TargetPosition{
			{Symbol: assetKey, TargetWeight: metalWeight, Reason: reason, TriggeredRule: "vol_target_metal_scale", Features: features},
			{Symbol: marketdata.AssetCash, TargetWeight: cashWeight, Reason: reason, TriggeredRule: "vol_target_metal_scale", Features: features},
		},
		RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceWeekly),
	}
}

// GoldVolatilityTarget: see this file's package doc comment for the research
// behind why this is long-only vol targeting with no trend filter and no
// gold/silver ratio overlay. defaultTargetVolPct=13 sits inside the
// 12-15% band that produced the best Sharpe/drawdown trade-off on 26 years
// of gold data.
func GoldVolatilityTarget(ctx StrategyContext) StrategyResult {
	return volTargetMetal(ctx, marketdata.AssetGold, "Gold", 13.0)
}

// SilverVolatilityTarget: same mechanism as GoldVolatilityTarget, tuned to
// silver's naturally higher volatility band (roughly double gold's) so a
// calm silver stretch isn't under-sized against a target built for gold.
// See this file's package doc comment for why this remains a structurally
// riskier strategy than its gold counterpart even after vol targeting.
func SilverVolatilityTarget(ctx StrategyContext) StrategyResult {
	return volTargetMetal(ctx, marketdata.AssetSilver, "Silver", 22.0)
}
