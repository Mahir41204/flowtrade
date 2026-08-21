// Package recommend scores the public marketplace against what one user has
// already favorited or deployed, and returns a short "Recommended for you"
// list -- the recommendations half of SPEC.md §7's Phase 2 "AI-assisted
// features" bullet. Deliberately rule-based and explainable rather than any
// kind of trained/scored ML model, the same posture internal/surveillance
// already committed to for the anomaly-detection half of that same bullet
// (see that package's own doc comment) -- FlowTrade's actual user base is
// small enough that a trained model would have nothing real to learn from,
// and every recommendation here carries a plain-English reason a customer
// can read, matching CLAUDE.md's explainability rule.
//
// Reads only data this app already records (models.Automation,
// models.UserStrategy) -- nothing new is tracked just to feed this.
package recommend

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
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

// ForUser returns up to maxRecommendations public strategies this user
// hasn't already engaged with, ranked by similarity to the strategies they
// HAVE engaged with (category weighted highest, then risk level, then
// holding period -- in that order because two strategies in the same
// category are the closest thing this catalog has to "more of what you
// already use"). A user with no engagement yet, or whose engaged attributes
// don't overlap any other public strategy, gets the platform's most-liked
// public strategies instead -- a deliberately simple cold-start fallback,
// each one honestly labeled "Popular with other FlowTrade users" rather
// than dressed up as a personalized pick.
func ForUser(userID uuid.UUID) ([]Recommendation, error) {
	engagedIDs, sig, err := engagedSignals(userID)
	if err != nil {
		return nil, fmt.Errorf("recommend: loading engagement signals: %w", err)
	}

	q := database.DB.Where("is_public = ? AND (author_id IS NULL OR author_id != ?)", true, userID)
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
		score int
	}
	personalized := make([]ranked, 0, len(candidates))
	popular := make([]ranked, 0, len(candidates))
	for _, cand := range candidates {
		score, reason := scoreAndReason(cand, sig)
		r := ranked{Recommendation: Recommendation{Strategy: cand, LikeCount: likeCounts[cand.ID], Reason: reason}, score: score}
		if score > 0 {
			personalized = append(personalized, r)
		} else {
			r.Reason = "Popular with other FlowTrade users"
			popular = append(popular, r)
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
	sort.SliceStable(popular, func(i, j int) bool {
		if popular[i].LikeCount != popular[j].LikeCount {
			return popular[i].LikeCount > popular[j].LikeCount
		}
		return popular[i].Name < popular[j].Name
	})

	out := make([]Recommendation, 0, maxRecommendations)
	for _, r := range personalized {
		if len(out) >= maxRecommendations {
			break
		}
		out = append(out, r.Recommendation)
	}
	for _, r := range popular {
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
