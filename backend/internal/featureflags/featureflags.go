// Package featureflags is a small, DB-backed on/off switch store an admin
// can flip without a code deploy -- the Phase 2 replacement for the earlier
// pattern of hardcoding "if role != admin { 403 }" per feature (see
// handlers.requirePhase2Gate, which is what actually consumes this). Kept
// deliberately simple: a named boolean per flag, no per-user targeting or
// percentage rollout -- FlowTrade's actual need so far is "admin-only until
// I say so", not gradual A/B rollout, and adding that later is a additive
// change to this same table, not a rewrite.
package featureflags

import (
	"sync"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Known flag keys -- defined once here (not as string literals at each
// call site) so cmd/api/main.go's EnsureDefined calls and the
// handlers.requirePhase2Gate call gating each feature can never drift apart
// on spelling. Add one constant here per new Phase 2 feature.
const (
	FlagCustomStrategyBuilder = "phase2.custom_strategy_builder"
	FlagAIRecommendations     = "phase2.ai_recommendations"
	FlagCommunityStrategies   = "phase2.community_strategies"
	FlagIdentityVerification  = "phase2.identity_verification"
	// FlagPaidTrial deliberately has NO admin-bypass anywhere it's checked
	// (internal/billing's CheckAutomationLimit/CheckTradeLimit read it
	// directly, not through requirePhase2Gate) -- an admin flips it on
	// specifically to verify the trial caps trigger correctly, which an
	// automatic admin exemption would make impossible to test as this
	// account. See internal/billing's own package doc comment.
	FlagPaidTrial = "phase2.paid_trial"
	// FlagSingleStockFutures gates the customer-facing NSE single-stock
	// futures surfaces (the deploy-page instrument toggle, the futures symbol
	// list, "-FUT" charts). Admin bypasses it via requirePhase2Gate, so an
	// operator sees the feature the moment it ships; everyone else waits for
	// the flag to be flipped on. The admin-only backtest endpoint is gated by
	// admin scope, not this flag.
	FlagSingleStockFutures = "phase2.single_stock_futures"
)

// cacheTTL bounds how stale a read can be after an admin flips a flag
// through some OTHER process instance -- SetEnabled below invalidates this
// process's own cache immediately, so this only matters for a multi-replica
// deployment. 10s mirrors the general "cheap staleness is fine, a DB round
// trip on every gated request is not" reasoning livemarket's own cache uses.
const cacheTTL = 10 * time.Second

var (
	mu       sync.RWMutex
	cache    map[string]bool
	cachedAt time.Time
)

// Enabled reports whether the named flag is currently on. An unknown or
// never-defined key reads as false -- fail closed, the same "safe default
// for a not-yet-launched product is closed, not open" reasoning BETA_MODE's
// own doc comment gives, so a typo'd flag key can never accidentally open a
// gate wide instead of leaving it shut.
func Enabled(key string) bool {
	refreshIfStale()
	mu.RLock()
	defer mu.RUnlock()
	return cache[key]
}

func refreshIfStale() {
	mu.RLock()
	stale := cache == nil || time.Since(cachedAt) > cacheTTL
	mu.RUnlock()
	if !stale {
		return
	}

	var flags []models.FeatureFlag
	if err := database.DB.Find(&flags).Error; err != nil {
		// Keep serving whatever's cached (possibly nil, reading as every
		// flag off) rather than treating a DB hiccup as a reason to
		// re-evaluate every gate as open.
		return
	}
	next := make(map[string]bool, len(flags))
	for _, f := range flags {
		next[f.Key] = f.Enabled
	}

	mu.Lock()
	cache = next
	cachedAt = time.Now()
	mu.Unlock()
}

// EnsureDefined idempotently registers a flag key with a human-readable
// description if it doesn't already exist, defaulting to disabled -- call
// once per known flag at boot (cmd/api/main.go), the same "seed once,
// upsert-safe on every restart" convention database.SeedStrategies already
// uses, so every flag the code actually gates on shows up in the admin list
// immediately instead of only after someone happens to trip the gate. Never
// touches Enabled on an existing row -- an admin's prior choice must
// survive a redeploy that merely re-runs this at startup.
func EnsureDefined(key, description string) error {
	return database.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoNothing: true,
	}).Create(&models.FeatureFlag{Key: key, Enabled: false, Description: description}).Error
}

// SetEnabled is the only write path -- called from the admin handler.
// Invalidates this process's cache immediately so the change is visible on
// the very next request rather than waiting out cacheTTL.
func SetEnabled(key string, enabled bool, updatedBy uuid.UUID) error {
	res := database.DB.Model(&models.FeatureFlag{}).Where("key = ?", key).
		Updates(map[string]interface{}{"enabled": enabled, "updated_by": updatedBy, "updated_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}

	mu.Lock()
	cachedAt = time.Time{} // force refreshIfStale to hit the DB on the next Enabled() call
	mu.Unlock()
	return nil
}

// List returns every known flag, alphabetical by key -- what the admin
// panel's toggle list renders.
func List() ([]models.FeatureFlag, error) {
	var flags []models.FeatureFlag
	err := database.DB.Order("key asc").Find(&flags).Error
	return flags, err
}
