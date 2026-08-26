package engine

import (
	"flowtrade/internal/marketdata"
	"fmt"
	"sort"
)

// -----------------------------------------------------------------------------
// STRATEGY -- Thematic Momentum
// -----------------------------------------------------------------------------
// Rotates between a small set of curated, narrow stock baskets
// (marketdata.ThematicBaskets) rather than the broad Sector field
// SectorRotation ranks over. Two deliberate differences from SectorRotation,
// both a direct response to backtesting SectorRotation against the real
// 2023-24 defense/railway rally and finding it captured almost none of it
// (610 of 22,911 trades, 4.8% of realized P&L, zero positions through all of
// 2023): those names had to out-rank unrelated Industrials stocks for a
// ranking slot, and SectorRotation is always forced to hold its top-K
// sectors even when none of them are actually working.
//
//  1. Ranks only the curated theme rosters against each other -- a theme's
//     leading names never compete against unrelated stocks sharing its
//     broad GICS-style sector tag for a slot.
//  2. Absolute-momentum gate: a theme must score POSITIVE, not just be the
//     relative best of a bad set, to be held at all. When every tracked
//     theme's score is negative, this strategy holds 100% cash rather than
//     forcing capital into a fading theme -- SectorRotation has no such gate.
func ThematicMomentum(ctx StrategyContext) StrategyResult {
	topK := ctx.Config.Int("themesHeld", 2)
	perThemeCap := ctx.Config.Int("stocksPerTheme", 3)

	// Same combined 3-/6-month trailing return SectorRotation ranks with, so
	// a result difference between the two strategies is attributable to the
	// basket/gating changes above, not a different underlying signal.
	relStrength := func(ticker string) (score float64, ok bool) {
		c := ctx.Candles[ticker]
		if len(c) < 130 {
			return 0, false
		}
		closes := marketdata.Closes(c)
		return (marketdata.TrailingReturn(closes, 63, 0) + marketdata.TrailingReturn(closes, 126, 0)) / 2, true
	}

	inUniv := func(ticker string) bool { return inUniverse(ctx.Universe, ticker) }

	themeNames := make([]string, 0, len(marketdata.ThematicBaskets))
	for theme := range marketdata.ThematicBaskets {
		themeNames = append(themeNames, theme)
	}
	sort.Strings(themeNames) // deterministic map-iteration order, same reasoning as SectorRotation's sectorNames

	type themeScore struct {
		theme string
		score float64
	}
	var scores []themeScore
	for _, theme := range themeNames {
		var total float64
		var n int
		for _, ticker := range marketdata.ThematicBaskets[theme] {
			if !inUniv(ticker) {
				continue
			}
			score, ok := relStrength(ticker)
			if !ok {
				continue
			}
			total += score
			n++
		}
		if n == 0 {
			continue
		}
		scores = append(scores, themeScore{theme, total / float64(n)})
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i].score > scores[j].score })

	var qualifying []themeScore
	for _, sc := range scores {
		if sc.score > 0 {
			qualifying = append(qualifying, sc)
		}
	}
	if len(qualifying) > topK {
		qualifying = qualifying[:topK]
	}

	themeWeight := 0.0
	if len(qualifying) > 0 {
		themeWeight = 1.0 / float64(len(qualifying))
	}
	selected := map[string]bool{}
	var targets []TargetPosition
	for _, sc := range qualifying {
		type stockScore struct {
			ticker string
			score  float64
		}
		var ranked []stockScore
		for _, ticker := range marketdata.ThematicBaskets[sc.theme] {
			if !inUniv(ticker) {
				continue
			}
			score, ok := relStrength(ticker)
			if !ok {
				continue
			}
			ranked = append(ranked, stockScore{ticker, score})
		}
		sort.Slice(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
		if perThemeCap > 0 && len(ranked) > perThemeCap {
			ranked = ranked[:perThemeCap]
		}
		if len(ranked) == 0 {
			continue
		}

		perStock := themeWeight / float64(len(ranked))
		for rank, r := range ranked {
			selected[r.ticker] = true
			targets = append(targets, TargetPosition{Symbol: r.ticker, TargetWeight: perStock,
				Reason: fmt.Sprintf("%s theme scored %+.1f%% on combined 3-/6-month relative return (positive, top-%d among tracked themes), and %s is the #%d strongest name in the basket (%+.1f%%)",
					sc.theme, sc.score, topK, r.ticker, rank+1, r.score),
				TriggeredRule: "thematic_momentum_entry",
				Features: map[string]float64{
					"theme_score":     sc.score,
					"stock_score":     r.score,
					"rank_in_theme":   float64(rank + 1),
					"stocks_in_theme": float64(len(ranked)),
				}})
		}
	}
	for sym := range ctx.CurrentPositions {
		if !selected[sym] && ctx.CanExit(sym) {
			targets = append(targets, TargetPosition{Symbol: sym, TargetWeight: 0,
				Reason: "This position's theme either fell out of the top-ranked group or its momentum turned negative at this month's rebalance",
				TriggeredRule: "thematic_momentum_exit"})
		}
	}
	return StrategyResult{Targets: targets, RebalanceIntervalMinutes: ctx.Config.Int("rebalanceMinutes", RebalanceMonthly)}
}
