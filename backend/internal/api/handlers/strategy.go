package handlers

import (
	"encoding/json"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/models"
	"flowtrade/internal/recommend"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type StrategyHandler struct{}

// publicStrategy adds LikeCount to models.Strategy for marketplace listing
// responses -- see likeCountsByStrategy for where that count comes from.
type publicStrategy struct {
	models.Strategy
	LikeCount int64 `json:"like_count"`
}

// likeCountsByStrategy counts, per strategy, how many users currently have
// it favorited. UserStrategy already IS a (user_id, strategy_id) unique
// table of "this user likes this strategy" -- a dedicated like/rating table
// would just duplicate it, so the marketplace's public like count is simply
// this table's row count grouped by strategy, the same way a Reels/Shorts
// like count is the count of everyone who tapped the heart.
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

func (h *StrategyHandler) GetPublic(c *gin.Context) {
	var strategies []models.Strategy
	if err := database.DB.Where("is_public = ?", true).Find(&strategies).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch strategies"})
		return
	}

	ids := make([]uuid.UUID, len(strategies))
	for i, s := range strategies {
		ids[i] = s.ID
	}
	counts, err := likeCountsByStrategy(ids)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch like counts"})
		return
	}

	out := make([]publicStrategy, len(strategies))
	for i, s := range strategies {
		out[i] = publicStrategy{Strategy: s, LikeCount: counts[s.ID]}
	}
	c.JSON(http.StatusOK, out)
}

// strategyVisibleTo reports whether userID may see this strategy: public,
// or private and authored by them. Shared by every endpoint that takes a
// strategy ID directly from the caller (GetById here, and
// BacktestHandler.Run/History) -- CreateBlend introduced private,
// user-authored strategies, and a private blend's whole point is that only
// its creator can see it (including which components/weights make it up).
func strategyVisibleTo(s models.Strategy, userID uuid.UUID) bool {
	return s.IsPublic || (s.AuthorID != nil && *s.AuthorID == userID)
}

func (h *StrategyHandler) GetById(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	if !strategyVisibleTo(strategy, userID.(uuid.UUID)) {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	// SymbolScoped tells the deploy page whether offering a per-automation
	// stock picker means anything for this strategy -- see
	// engine.SymbolScoped's own doc comment for the fixed-sleeve strategies
	// it's false for.
	c.JSON(http.StatusOK, struct {
		models.Strategy
		SymbolScoped bool `json:"symbol_scoped"`
	}{strategy, engine.SymbolScoped(strategy.EngineKey)})
}

// GetShadowStatus reports this user's live-trading eligibility for a
// strategy -- see automation.go's shadowModeMinDays gate, which this
// mirrors so the deploy screen can show a countdown before the user even
// attempts to submit, instead of only finding out on a rejected request.
func (h *StrategyHandler) GetShadowStatus(c *gin.Context) {
	userID, _ := c.Get("user_id")
	id := c.Param("id")

	strategyUUID, err := uuid.Parse(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	age, everPaper := paperTrackRecordAge(userID.(uuid.UUID), strategyUUID)
	daysDone := int(age.Hours() / 24)
	if daysDone > shadowModeMinDays {
		daysDone = shadowModeMinDays
	}

	c.JSON(http.StatusOK, gin.H{
		"ever_paper":        everPaper,
		"days_in_paper":     daysDone,
		"days_required":     shadowModeMinDays,
		"eligible_for_live": everPaper && age >= shadowModeMinDays*24*time.Hour,
	})
}

// GetRecommendations returns this user's "Recommended for you" marketplace
// row -- see internal/recommend.ForUser for the actual scoring. A Phase 2
// feature, gated the standard way (admin always sees it; everyone else
// needs featureflags.FlagAIRecommendations on).
func (h *StrategyHandler) GetRecommendations(c *gin.Context) {
	if requirePhase2Gate(c, featureflags.FlagAIRecommendations) {
		return
	}
	userID, _ := c.Get("user_id")
	recs, err := recommend.ForUser(userID.(uuid.UUID))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to compute recommendations"})
		return
	}
	if recs == nil {
		recs = []recommend.Recommendation{}
	}
	c.JSON(http.StatusOK, recs)
}

// GetMine returns every strategy this user authored -- including private
// blends (see CreateBlend), which deliberately don't appear in GetPublic's
// marketplace listing.
func (h *StrategyHandler) GetMine(c *gin.Context) {
	userID, _ := c.Get("user_id")
	var strategies []models.Strategy
	if err := database.DB.Where("author_id = ?", userID).Order("created_at desc").Find(&strategies).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch your strategies"})
		return
	}
	c.JSON(http.StatusOK, strategies)
}

// riskRank orders Strategy.RiskLevel from least to most risky so a blend
// can roll its components up to "whichever one is riskiest" -- combining
// strategies doesn't average away risk, a blend is at least as risky as
// its riskiest piece.
var riskRank = map[string]int{"very-low": 0, "low": 1, "medium": 2, "medium-high": 3, "high": 4}

type CreateBlendRequest struct {
	Name        string    `json:"name" binding:"required"`
	Description string    `json:"description"`
	StrategyIDs []string  `json:"strategy_ids" binding:"required"`
	Weights     []float64 `json:"weights" binding:"required"`
	// IsPublic defaults false -- a blend is private to its creator unless
	// they explicitly choose to list it, matching how a user-authored
	// strategy should behave (nobody else's blend should suddenly start
	// referencing components the creator later changes their mind about
	// sharing).
	IsPublic bool `json:"is_public"`
}

type blendComponentSnapshot struct {
	StrategyID string         `json:"strategy_id"`
	Name       string         `json:"name"`
	EngineKey  string         `json:"engine_key"`
	Weight     float64        `json:"weight"`
	Config     map[string]any `json:"config"`
}

// CreateBlend combines 2-3 existing public marketplace strategies into one
// new, deployable strategy (EngineKey "blended" -- see
// internal/engine.BlendedStrategy) whose target weights are each
// component's own weighted by its share of the blend. Restricted to
// PUBLIC, non-blended components: referencing another user's private
// strategy would leak its existence to someone who shouldn't see it, and
// nesting blends adds real complexity (weight normalization, risk/capital
// rollup, recursion) for no clearly-asked-for benefit -- a deliberate
// extension to make later, not an oversight now.
func (h *StrategyHandler) CreateBlend(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req CreateBlendRequest
	if !bindJSON(c, &req) {
		return
	}
	if len(req.StrategyIDs) < 2 || len(req.StrategyIDs) > 3 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a blend needs 2 or 3 component strategies"})
		return
	}
	if len(req.Weights) != len(req.StrategyIDs) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "weights must match the number of strategies"})
		return
	}

	seen := make(map[string]bool, len(req.StrategyIDs))
	var weightSum float64
	for i, w := range req.Weights {
		if w <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "every component weight must be greater than zero"})
			return
		}
		weightSum += w
		if seen[req.StrategyIDs[i]] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "a strategy can't be included twice in the same blend"})
			return
		}
		seen[req.StrategyIDs[i]] = true
	}

	components := make([]blendComponentSnapshot, 0, len(req.StrategyIDs))
	var maxMinCapital float64
	bestRisk := "low"
	var firstHoldingPeriod string
	// worstDataQuality starts optimistic and rolls down to
	// DataQualitySimulatedFundamentals the moment any component has it --
	// same reasoning CreateBlend already applies to RiskLevel: a blend is at
	// least as suspect as its worst-input component, not an average of its
	// parts. Without this, a blend combining Magic Formula or Piotroski
	// F-Score (which rank real NSE stocks on PRNG-generated financials, see
	// models.Strategy.DataQuality) silently defaulted to "real" and cleared
	// automation.go's live-mode gate that exists specifically to keep those
	// two strategies paper-only.
	worstDataQuality := models.DataQualityReal
	descParts := make([]string, 0, len(req.StrategyIDs))

	for i, idStr := range req.StrategyIDs {
		id, err := uuid.Parse(idStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy id: " + idStr})
			return
		}
		var s models.Strategy
		if err := database.DB.Where("id = ?", id).First(&s).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found: " + idStr})
			return
		}
		if !s.IsPublic {
			c.JSON(http.StatusForbidden, gin.H{"error": s.Name + " isn't a public strategy and can't be used in a blend"})
			return
		}
		if s.EngineKey == "blended" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": s.Name + " is itself a blend -- nested blends aren't supported"})
			return
		}

		var cfg map[string]any
		_ = json.Unmarshal([]byte(s.Config), &cfg)

		normalizedWeight := req.Weights[i] / weightSum
		components = append(components, blendComponentSnapshot{
			StrategyID: s.ID.String(), Name: s.Name, EngineKey: s.EngineKey,
			Weight: normalizedWeight, Config: cfg,
		})
		if s.MinCapital > maxMinCapital {
			maxMinCapital = s.MinCapital
		}
		if riskRank[s.RiskLevel] > riskRank[bestRisk] {
			bestRisk = s.RiskLevel
		}
		if s.UsesSimulatedData() {
			worstDataQuality = models.DataQualitySimulatedFundamentals
		}
		if firstHoldingPeriod == "" {
			firstHoldingPeriod = s.HoldingPeriod
		}
		descParts = append(descParts, fmt.Sprintf("%.0f%% %s", normalizedWeight*100, s.Name))
	}

	configJSON, err := json.Marshal(gin.H{"components": components})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode blend config"})
		return
	}

	description := req.Description
	if description == "" {
		description = "Blend: " + strings.Join(descParts, " + ")
	}

	blend := models.Strategy{
		Name: req.Name, EngineKey: "blended", Category: "Blend",
		Description: description, Config: string(configJSON),
		RiskLevel: bestRisk, HoldingPeriod: firstHoldingPeriod, MinCapital: maxMinCapital,
		DataQuality: worstDataQuality,
		IsPublic:    req.IsPublic, AuthorID: &userID,
	}
	if err := database.DB.Create(&blend).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create blend"})
		return
	}

	// Strategy.IsPublic has `gorm:"default:true"`, and GORM's Create()
	// omits any field left at its Go zero value when the column has a
	// declared default -- meaning req.IsPublic == false (a perfectly
	// valid, explicit choice) silently came back as true from Postgres's
	// own default instead, since false IS bool's zero value. Verified
	// live: a blend requested as private was created public, and
	// Select("*") on the Create call (the usual fix for this) didn't
	// change that outcome either. This follow-up UPDATE has no such
	// ambiguity -- it always writes the exact value given.
	if req.IsPublic != blend.IsPublic {
		database.DB.Model(&blend).Update("is_public", req.IsPublic)
		blend.IsPublic = req.IsPublic
	}

	c.JSON(http.StatusCreated, blend)
}

// maxCustomStrategiesPerUser bounds how many rule-based strategies one user
// can author -- there's no existing per-user creation-count pattern in this
// codebase to imitate (CreateBlend has none either), so this is a new,
// deliberately generous cap purely against runaway/scripted creation, not a
// product limit anyone is expected to bump into.
const maxCustomStrategiesPerUser = 20

type CreateCustomStrategyRequest struct {
	Name        string                      `json:"name" binding:"required"`
	Description string                      `json:"description"`
	Rules       engine.CustomRuleDefinition `json:"rules"`
	// IsPublic defaults false, same reasoning as CreateBlend's own field: a
	// user-authored strategy is private to its creator unless they
	// explicitly choose to list it.
	IsPublic bool `json:"is_public"`
}

// CreateCustomStrategy persists a user-built rule tree (see
// engine.CustomRuleDefinition) as a new models.Strategy row with EngineKey
// "custom_rule_v1" -- the rule-based tier of the Phase 2 Custom Strategy
// Builder. Structurally identical to CreateBlend just above: a new
// deployable/backtestable Strategy row, private by default, authored by the
// caller. The one thing actually specific to this endpoint is
// engine.ValidateCustomRuleDefinition, which is the sole gate on what rule
// tree shape is allowed to reach the shared engine tick loop.
func (h *StrategyHandler) CreateCustomStrategy(c *gin.Context) {
	if requirePhase2Gate(c, featureflags.FlagCustomStrategyBuilder) {
		return
	}

	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req CreateCustomStrategyRequest
	if !bindJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}
	if err := engine.ValidateCustomRuleDefinition(req.Rules); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var existing int64
	if err := database.DB.Model(&models.Strategy{}).
		Where("author_id = ? AND engine_key = ?", userID, "custom_rule_v1").
		Count(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check strategy count"})
		return
	}
	if existing >= maxCustomStrategiesPerUser {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": fmt.Sprintf("you've reached the limit of %d custom strategies", maxCustomStrategiesPerUser)})
		return
	}

	configJSON, err := json.Marshal(req.Rules)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode rule definition"})
		return
	}

	description := req.Description
	if description == "" {
		description = "A custom rule-based strategy."
	}

	// No stop-loss configured at all is a materially riskier strategy than
	// one that always has a way to cap a loss -- ValidateCustomRuleDefinition
	// already requires an exit rule OR a stop-loss, so "no stop" here means
	// the only exit path is the (possibly slower) condition-based exit rule.
	riskLevel := "medium"
	if req.Rules.StopLossType == "" {
		riskLevel = "high"
	}

	strat := models.Strategy{
		Name: strings.TrimSpace(req.Name), EngineKey: "custom_rule_v1", Category: "Custom",
		Description: description, Config: string(configJSON),
		RiskLevel: riskLevel, HoldingPeriod: "swing",
		DataQuality: models.DataQualityReal,
		IsPublic:    req.IsPublic, AuthorID: &userID,
	}
	if err := database.DB.Create(&strat).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create strategy"})
		return
	}
	// See CreateBlend's own comment just above on why IsPublic needs this
	// follow-up UPDATE -- GORM's Create() omits an explicit `false` for a
	// column with `gorm:"default:true"` since false is bool's zero value.
	if req.IsPublic != strat.IsPublic {
		database.DB.Model(&strat).Update("is_public", req.IsPublic)
		strat.IsPublic = req.IsPublic
	}

	c.JSON(http.StatusCreated, strat)
}

func (h *StrategyHandler) GetUserFavorites(c *gin.Context) {
	userID, _ := c.Get("user_id")
	var favorites []models.UserStrategy
	if err := database.DB.Where("user_id = ? AND is_favorite = ?", userID, true).Find(&favorites).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch favorites"})
		return
	}
	c.JSON(http.StatusOK, favorites)
}

type ToggleFavoriteRequest struct {
	StrategyID string `json:"strategyId" binding:"required"`
}

func (h *StrategyHandler) ToggleFavorite(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req ToggleFavoriteRequest
	if !bindJSON(c, &req) {
		return
	}

	strategyUUID, err := uuid.Parse(req.StrategyID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	var userStrategy models.UserStrategy
	result := database.DB.Where("user_id = ? AND strategy_id = ?", userID, strategyUUID).First(&userStrategy)

	if result.Error != nil {
		// Does not exist, create and set favorite to true
		userStrategy = models.UserStrategy{
			ID:         uuid.New(),
			UserID:     userID.(uuid.UUID),
			StrategyID: strategyUUID,
			IsFavorite: true,
		}
		database.DB.Create(&userStrategy)
	} else {
		// Toggle
		userStrategy.IsFavorite = !userStrategy.IsFavorite
		database.DB.Save(&userStrategy)
	}

	c.JSON(http.StatusOK, gin.H{"isFavorite": userStrategy.IsFavorite})
}
