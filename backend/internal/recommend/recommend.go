// Package recommend scores the public marketplace two ways -- ForUser
// against what one user has already favorited or deployed ("Recommended for
// you"), SimilarTo against one specific strategy's own attributes (shown on
// its deploy page, "pairs well with this") -- the recommendations half of
// SPEC.md §7's Phase 2 "AI-assisted features" bullet. Deliberately
// rule-based and explainable rather than any kind of trained/scored ML
// model, the same posture internal/surveillance already committed to for
// the anomaly-detection half of that same bullet (see that package's own
// doc comment) -- FlowTrade's actual user base is small enough that a
// trained model would have nothing real to learn from, and every
// recommendation here carries a plain-English reason a customer can read,
// matching CLAUDE.md's explainability rule.
//
// Reads only data this app already records (models.Automation,
// models.UserStrategy) -- nothing new is tracked just to feed this.
package recommend

import (
	"context"
	"flowtrade/internal/database"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/risk"
	"fmt"
	"sort"

	"github.com/google/uuid"
)

// maxRecommendations bounds the response to a short, scannable row rather
// than a second marketplace -- 6 comfortably fills a 2-3 column grid.
const maxRecommendations = 6

// Recommendation is one scored marketplace strategy plus why it was picked.
// Embeds models.Strategy the same way handlers.publicStrategy does for the
// ordinary marketplace listing, so the frontend can render a recommendation
// with the exact same card component, just with an extra Reason line.
type Recommendation struct {
	models.Strategy
	LikeCount int64  `json:"like_count"`
	Reason    string `json:"reason"`
}

// signal counts, per attribute value, how many strategies the user has
// already favorited or deployed carry that value -- built once by
// engagedSignals and read by scoreAndReason for every candidate.
type signal struct {
	category      map[string]int
	riskLevel     map[string]int
	holdingPeriod map[string]int
}

// ForUser returns up to maxRecommendations public, non-beginner-friendly
// strategies this user hasn't already engaged with, ranked by similarity to
// the strategies they HAVE engaged with (category weighted highest, then
// risk level, then holding period -- in that order because two strategies
// in the same category are the closest thing this catalog has to "more of
// what you already use"). Beginner-friendly strategies are excluded
// entirely -- they already have their own dedicated section on the
// marketplace page ("New to trading? Start here"), and don't need a second,
// possibly-conflicting home in this row.
//
// A user with no engagement yet, or whose engaged attributes don't overlap
// any other public strategy, gets the platform's most-profitable public
// strategies instead -- realized + unrealized P&L combined, summed across
// every user who has ever run each one (see aggregateProfitByStrategy).
// Deliberately not a like/popularity count: "other people liked it" isn't
// the same claim as "this actually makes money," and a recommendation with
// no personal signal behind it should lean on the more honest of the two.
func ForUser(ctx context.Context, userID uuid.UUID) ([]Recommendation, error) {
	engagedIDs, sig, err := engagedSignals(userID)
	if err != nil {
		return nil, fmt.Errorf("recommend: loading engagement signals: %w", err)
	}

	q := database.DB.Where(
		"is_public = ? AND beginner_friendly = ? AND (author_id IS NULL OR author_id != ?)",
		true, false, userID,
	)
	if len(engagedIDs) > 0 {
		q = q.Where("id NOT IN ?", engagedIDs)
	}
	var candidates []models.Strategy
	if err := q.Find(&candidates).Error; err != nil {
		return nil, fmt.Errorf("recommend: loading candidates: %w", err)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	return rankAndAssemble(ctx, candidates, sig, scoreAndReason)
}

// SimilarTo returns up to maxRecommendations OTHER public,
// non-beginner-friendly strategies that share the TARGET strategy's own
// category, risk level, or holding period -- shown on the deploy page so a
// user picking one strategy can see what else might pair well alongside
// it, not just what's popular platform-wide. Unlike ForUser, the signal
// here comes from one strategy's own attributes, not the user's broader
// history, so a first-time user with no engagement at all still gets a
// real, explainable set of neighbors rather than only the profit fallback.
// Excludes what the user already runs/favorites the same way ForUser does,
// plus the target strategy itself -- recommending it alongside its own
// deploy page would be circular.
func SimilarTo(ctx context.Context, strategyID, userID uuid.UUID) ([]Recommendation, error) {
	var target models.Strategy
	if err := database.DB.First(&target, "id = ?", strategyID).Error; err != nil {
		return nil, fmt.Errorf("recommend: loading target strategy: %w", err)
	}

	sig := signal{
		category:      map[string]int{target.Category: 1},
		riskLevel:     map[string]int{target.RiskLevel: 1},
		holdingPeriod: map[string]int{target.HoldingPeriod: 1},
	}

	engagedIDs, _, err := engagedSignals(userID)
	if err != nil {
		return nil, fmt.Errorf("recommend: loading engagement signals: %w", err)
	}
	excludeIDs := append(engagedIDs, strategyID)

	var candidates []models.Strategy
	if err := database.DB.Where(
		"is_public = ? AND beginner_friendly = ? AND (author_id IS NULL OR author_id != ?) AND id NOT IN ?",
		true, false, userID, excludeIDs,
	).Find(&candidates).Error; err != nil {
		return nil, fmt.Errorf("recommend: loading candidates: %w", err)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	return rankAndAssemble(ctx, candidates, sig, func(cand models.Strategy, s signal) (int, string) {
		return scoreAndReasonSimilar(cand, s, target.Name)
	})
}

// rankAndAssemble scores every candidate with scorer, splits into a
// personalized bucket (score > 0) and a fallback bucket (score == 0, i.e.
// nothing about it overlaps the given signal), ranks each, and returns up
// to maxRecommendations -- personalized first, then fallback. Shared by
// ForUser and SimilarTo; they differ only in how sig is built and how
// scorer phrases its reason string (see scoreAndReason vs
// scoreAndReasonSimilar).
func rankAndAssemble(
	ctx context.Context,
	candidates []models.Strategy,
	sig signal,
	scorer func(models.Strategy, signal) (int, string),
) ([]Recommendation, error) {
	ids := make([]uuid.UUID, len(candidates))
	for i, cand := range candidates {
		ids[i] = cand.ID
	}
	likeCounts, err := likeCountsByStrategy(ids)
	if err != nil {
		return nil, fmt.Errorf("recommend: loading like counts: %w", err)
	}

	type ranked struct {
		Recommendation
		score  int
		profit float64
	}
	personalized := make([]ranked, 0, len(candidates))
	fallback := make([]ranked, 0, len(candidates))
	for _, cand := range candidates {
		score, reason := scorer(cand, sig)
		r := ranked{Recommendation: Recommendation{Strategy: cand, LikeCount: likeCounts[cand.ID], Reason: reason}, score: score}
		if score > 0 {
			personalized = append(personalized, r)
		} else {
			fallback = append(fallback, r)
		}
	}

	sort.SliceStable(personalized, func(i, j int) bool {
		if personalized[i].score != personalized[j].score {
			return personalized[i].score > personalized[j].score
		}
		if personalized[i].LikeCount != personalized[j].LikeCount {
			return personalized[i].LikeCount > personalized[j].LikeCount
		}
		return personalized[i].Name < personalized[j].Name
	})

	if len(fallback) > 0 {
		profitByStrategy, err := aggregateProfitByStrategy(ctx)
		if err != nil {
			return nil, fmt.Errorf("recommend: loading aggregate profit: %w", err)
		}
		for i := range fallback {
			fallback[i].profit = profitByStrategy[fallback[i].ID]
			fallback[i].Reason = "One of the most profitable strategies on FlowTrade"
		}
		sort.SliceStable(fallback, func(i, j int) bool {
			if fallback[i].profit != fallback[j].profit {
				return fallback[i].profit > fallback[j].profit
			}
			if fallback[i].LikeCount != fallback[j].LikeCount {
				return fallback[i].LikeCount > fallback[j].LikeCount
			}
			return fallback[i].Name < fallback[j].Name
		})
	}

	out := make([]Recommendation, 0, maxRecommendations)
	for _, r := range personalized {
		if len(out) >= maxRecommendations {
			break
		}
		out = append(out, r.Recommendation)
	}
	for _, r := range fallback {
		if len(out) >= maxRecommendations {
			break
		}
		out = append(out, r.Recommendation)
	}
	return out, nil
}

// engagedSignals collects the strategy IDs a user has favorited (
// models.UserStrategy) or deployed as an automation (models.Automation --
// any status; a paused or stopped automation is still a real signal of
// what they chose to run), plus the category/risk/holding-period counts
// those strategies carry. Returns a nil slice and zero-value signal for a
// user with no engagement at all, which ForUser treats as pure cold start.
func engagedSignals(userID uuid.UUID) ([]uuid.UUID, signal, error) {
	sig := signal{category: map[string]int{}, riskLevel: map[string]int{}, holdingPeriod: map[string]int{}}

	seen := map[uuid.UUID]bool{}
	var engagedIDs []uuid.UUID
	collect := func(id uuid.UUID) {
		if !seen[id] {
			seen[id] = true
			engagedIDs = append(engagedIDs, id)
		}
	}

	var automations []models.Automation
	if err := database.DB.Where("user_id = ?", userID).Find(&automations).Error; err != nil {
		return nil, sig, err
	}
	for _, a := range automations {
		collect(a.StrategyID)
	}

	var favorites []models.UserStrategy
	if err := database.DB.Where("user_id = ? AND is_favorite = ?", userID, true).Find(&favorites).Error; err != nil {
		return nil, sig, err
	}
	for _, f := range favorites {
		collect(f.StrategyID)
	}

	if len(engagedIDs) == 0 {
		return nil, sig, nil
	}

	var engaged []models.Strategy
	if err := database.DB.Where("id IN ?", engagedIDs).Find(&engaged).Error; err != nil {
		return nil, sig, err
	}
	for _, s := range engaged {
		sig.category[s.Category]++
		sig.riskLevel[s.RiskLevel]++
		sig.holdingPeriod[s.HoldingPeriod]++
	}

	return engagedIDs, sig, nil
}

// scoreAndReason weighs a candidate strategy against the user's engagement
// signal -- category matches count 3x a risk-level match's 2x a
// holding-period match's 1x, reflecting that "reads the market the same
// way" is a much stronger similarity than "happens to carry the same risk
// label". Returns a zero score and empty reason when nothing overlaps at
// all, which ForUser reads as "fall back to popularity" for this candidate.
func scoreAndReason(cand models.Strategy, sig signal) (int, string) {
	categoryScore := sig.category[cand.Category] * 3
	riskScore := sig.riskLevel[cand.RiskLevel] * 2
	holdingScore := sig.holdingPeriod[cand.HoldingPeriod] * 1
	total := categoryScore + riskScore + holdingScore

	switch {
	case categoryScore > 0 && categoryScore >= riskScore && categoryScore >= holdingScore:
		return total, fmt.Sprintf("Because you run other %s strategies", cand.Category)
	case riskScore > 0 && riskScore >= holdingScore:
		return total, fmt.Sprintf("Matches the %s risk level of strategies you already use", cand.RiskLevel)
	case holdingScore > 0:
		return total, fmt.Sprintf("Matches the %s holding period of strategies you already use", cand.HoldingPeriod)
	default:
		return 0, ""
	}
}

// scoreAndReasonSimilar mirrors scoreAndReason's exact weighting (category
// 3x, risk level 2x, holding period 1x) but phrases the reason around the
// specific strategy the user is about to deploy rather than their broader
// history -- SimilarTo's candidates are scored against one target
// strategy's own attributes, not "what you already use," so reusing
// scoreAndReason's phrasing verbatim would claim a history the user might
// not have (e.g. a first-ever deployment).
func scoreAndReasonSimilar(cand models.Strategy, sig signal, targetName string) (int, string) {
	categoryScore := sig.category[cand.Category] * 3
	riskScore := sig.riskLevel[cand.RiskLevel] * 2
	holdingScore := sig.holdingPeriod[cand.HoldingPeriod] * 1
	total := categoryScore + riskScore + holdingScore

	switch {
	case categoryScore > 0 && categoryScore >= riskScore && categoryScore >= holdingScore:
		return total, fmt.Sprintf("Same %s category as %s", cand.Category, targetName)
	case riskScore > 0 && riskScore >= holdingScore:
		return total, fmt.Sprintf("Same %s risk level as %s", cand.RiskLevel, targetName)
	case holdingScore > 0:
		return total, fmt.Sprintf("Same %s holding period as %s", cand.HoldingPeriod, targetName)
	default:
		return 0, ""
	}
}

// likeCountsByStrategy mirrors handlers.likeCountsByStrategy exactly (same
// query, same reasoning: UserStrategy.IsFavorite rows ARE the like count,
// no separate ratings table) -- kept as its own copy rather than an
// exported cross-package call so this package doesn't need to import
// api/handlers just for a five-line count query.
func likeCountsByStrategy(strategyIDs []uuid.UUID) (map[uuid.UUID]int64, error) {
	var rows []struct {
		StrategyID uuid.UUID
		Count      int64
	}
	if err := database.DB.Model(&models.UserStrategy{}).
		Select("strategy_id, count(*) as count").
		Where("strategy_id IN ? AND is_favorite = ?", strategyIDs, true).
		Group("strategy_id").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	counts := make(map[uuid.UUID]int64, len(rows))
	for _, r := range rows {
		counts[r.StrategyID] = r.Count
	}
	return counts, nil
}

// aggregateProfitByStrategy computes realized + unrealized P&L, summed
// across every user's automation of each strategy -- the fallback ranking
// signal ForUser uses once a candidate has no personalized similarity to
// lean on. Realized comes straight off models.Trade.PnL (populated only on
// a closing sell, see handlers.AutomationHandler.GetPnL's doc comment).
// Unrealized reconstructs every automation's open book the same way that
// same handler does for one user's own automations (risk.HeldLots, marked
// to the latest available price) -- just unscoped to every automation on
// the platform instead of one user's. Walking every automation on every
// call is fine at this app's current scale; would need caching or a
// materialized view well before that stops being true.
func aggregateProfitByStrategy(ctx context.Context) (map[uuid.UUID]float64, error) {
	type realizedRow struct {
		StrategyID uuid.UUID
		Sum        float64
	}
	var realizedRows []realizedRow
	if err := database.DB.Model(&models.Trade{}).
		Select("automations.strategy_id AS strategy_id, SUM(trades.pn_l) AS sum").
		Joins("JOIN automations ON automations.id = trades.automation_id").
		Where("trades.automation_id IS NOT NULL").
		Group("automations.strategy_id").
		Scan(&realizedRows).Error; err != nil {
		return nil, err
	}
	profit := make(map[uuid.UUID]float64, len(realizedRows))
	for _, r := range realizedRows {
		profit[r.StrategyID] += r.Sum
	}

	var automations []models.Automation
	if err := database.DB.Find(&automations).Error; err != nil {
		return nil, err
	}
	lotsByAutomation := make(map[uuid.UUID]map[string]risk.HeldLot, len(automations))
	symbolSet := map[string]bool{}
	for _, a := range automations {
		lots := risk.HeldLots(a.ID)
		lotsByAutomation[a.ID] = lots
		for symbol := range lots {
			symbolSet[symbol] = true
		}
	}
	symbols := make([]string, 0, len(symbolSet))
	for s := range symbolSet {
		symbols = append(symbols, s)
	}
	feedSymbols := make([]string, len(symbols))
	for i, s := range symbols {
		feedSymbols[i] = marketdata.ResolveFeedSymbol(s)
	}
	quotes := map[string]livemarket.Quote{}
	if len(symbols) > 0 {
		if q, err := livemarket.Svc.Quotes(ctx, feedSymbols); err == nil {
			for i, s := range symbols {
				quotes[s] = q[feedSymbols[i]]
			}
		}
		// A quote-fetch failure isn't fatal, same stance as GetPnL: affected
		// positions just mark at cost (zero unrealized contribution) instead
		// of failing the whole recommendation response.
	}

	for _, a := range automations {
		for symbol, lot := range lotsByAutomation[a.ID] {
			price := lot.AvgBuyPrice
			if q, ok := quotes[symbol]; ok && q.Price > 0 && q.Source != "synthetic" {
				price = q.Price
			}
			profit[a.StrategyID] += (price - lot.AvgBuyPrice) * lot.Qty
		}
	}

	return profit, nil
}
