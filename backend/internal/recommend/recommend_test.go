package recommend

import (
	"testing"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireTestDB mirrors surveillance.requireTestDB's own doc comment: an
// in-package test here can't import test/testutil (import cycle through
// internal/api), so it connects directly via internal/testdb instead. This
// schema is NOT seeded with the marketplace's built-in strategies (only
// test/testutil.RequireDB does that) -- every test below seeds exactly the
// strategies its assertions depend on.
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "recommend")
	database.DB = db
	return db
}

// seedStrategy inserts a public strategy with the given category/risk/
// holding period. IsPublic defaults to true "for free" here -- the Go zero
// value for bool is false, which collides with the column's
// gorm:"default:true" and gets omitted from the INSERT, so the DB's own
// default applies (see CreateBlend's doc comment for the general gotcha;
// here it happens to be exactly the value every test wants).
func seedStrategy(t *testing.T, db *gorm.DB, name, category, risk, holding string, authorID *uuid.UUID) models.Strategy {
	t.Helper()
	s := models.Strategy{
		ID: uuid.New(), Name: name, Category: category, Description: "test strategy",
		RiskLevel: risk, HoldingPeriod: holding, AuthorID: authorID,
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("seed strategy %s: %v", name, err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Strategy{}, "id = ?", s.ID) })
	return s
}

func makePrivate(t *testing.T, db *gorm.DB, s *models.Strategy) {
	t.Helper()
	if err := db.Model(s).Update("is_public", false).Error; err != nil {
		t.Fatalf("make strategy private: %v", err)
	}
	s.IsPublic = false
}

func seedAutomation(t *testing.T, db *gorm.DB, userID, strategyID uuid.UUID) {
	t.Helper()
	a := models.Automation{ID: uuid.New(), UserID: userID, StrategyID: strategyID}
	if err := db.Create(&a).Error; err != nil {
		t.Fatalf("seed automation: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Automation{}, "id = ?", a.ID) })
}

func seedFavorite(t *testing.T, db *gorm.DB, userID, strategyID uuid.UUID) {
	t.Helper()
	us := models.UserStrategy{ID: uuid.New(), UserID: userID, StrategyID: strategyID, IsFavorite: true}
	if err := db.Create(&us).Error; err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.UserStrategy{}, "id = ?", us.ID) })
}

func TestForUser_ColdStartFallsBackToPopularity(t *testing.T) {
	db := requireTestDB(t)

	popular := seedStrategy(t, db, "Popular One", "Momentum", "medium", "swing", nil)
	quiet := seedStrategy(t, db, "Quiet One", "Breakout", "low", "swing", nil)

	// Two other users like "Popular One"; nobody likes "Quiet One".
	seedFavorite(t, db, uuid.New(), popular.ID)
	seedFavorite(t, db, uuid.New(), popular.ID)

	user := uuid.New() // no automations, no favorites -- pure cold start
	recs, err := ForUser(user)
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 recommendations, got %d", len(recs))
	}
	if recs[0].ID != popular.ID {
		t.Errorf("expected %q (more likes) first, got %q", popular.Name, recs[0].Name)
	}
	if recs[1].ID != quiet.ID {
		t.Errorf("expected %q second, got %q", quiet.Name, recs[1].Name)
	}
	for _, r := range recs {
		if r.Reason != "Popular with other FlowTrade users" {
			t.Errorf("cold-start reason = %q, want the honest popularity label", r.Reason)
		}
	}
}

func TestForUser_PersonalizedByCategoryOutranksUnrelated(t *testing.T) {
	db := requireTestDB(t)

	user := uuid.New()
	engaged := seedStrategy(t, db, "Momentum Engaged", "Momentum", "medium", "swing", nil)
	seedAutomation(t, db, user, engaged.ID)

	sameCategory := seedStrategy(t, db, "Momentum Two", "Momentum", "high", "swing", nil)
	unrelated := seedStrategy(t, db, "Value Pick", "Value", "low", "long-term", nil)

	recs, err := ForUser(user)
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 recommendations (engaged strategy excluded), got %d", len(recs))
	}
	if recs[0].ID != sameCategory.ID {
		t.Fatalf("expected the same-category strategy ranked first, got %q", recs[0].Name)
	}
	if recs[0].Reason != "Because you run other Momentum strategies" {
		t.Errorf("reason = %q", recs[0].Reason)
	}
	if recs[1].ID != unrelated.ID {
		t.Fatalf("expected the unrelated strategy to still appear as a popularity fallback, got %q", recs[1].Name)
	}
	if recs[1].Reason != "Popular with other FlowTrade users" {
		t.Errorf("unrelated strategy's reason = %q, want the popularity fallback label", recs[1].Reason)
	}
}

func TestForUser_ExcludesAlreadyFavorited(t *testing.T) {
	db := requireTestDB(t)

	user := uuid.New()
	favorited := seedStrategy(t, db, "Already Liked", "Momentum", "medium", "swing", nil)
	seedFavorite(t, db, user, favorited.ID)

	recs, err := ForUser(user)
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	for _, r := range recs {
		if r.ID == favorited.ID {
			t.Fatalf("already-favorited strategy %q should not be recommended again", favorited.Name)
		}
	}
}

func TestForUser_ExcludesOwnAuthoredStrategies(t *testing.T) {
	db := requireTestDB(t)

	user := uuid.New()
	own := seedStrategy(t, db, "My Own Strategy", "Momentum", "medium", "swing", &user)

	recs, err := ForUser(user)
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	for _, r := range recs {
		if r.ID == own.ID {
			t.Fatalf("user's own authored strategy %q should not be recommended to themselves", own.Name)
		}
	}
}

func TestForUser_ExcludesPrivateStrategies(t *testing.T) {
	db := requireTestDB(t)

	priv := seedStrategy(t, db, "Private One", "Momentum", "medium", "swing", nil)
	makePrivate(t, db, &priv)

	recs, err := ForUser(uuid.New())
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	for _, r := range recs {
		if r.ID == priv.ID {
			t.Fatalf("private strategy %q should never be recommended", priv.Name)
		}
	}
}

func TestForUser_CapsAtMaxRecommendations(t *testing.T) {
	db := requireTestDB(t)

	for i := 0; i < maxRecommendations+4; i++ {
		seedStrategy(t, db, uuid.NewString(), "Momentum", "medium", "swing", nil)
	}

	recs, err := ForUser(uuid.New())
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != maxRecommendations {
		t.Fatalf("expected exactly %d recommendations, got %d", maxRecommendations, len(recs))
	}
}

func TestForUser_NoPublicStrategiesReturnsEmpty(t *testing.T) {
	requireTestDB(t)

	recs, err := ForUser(uuid.New())
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("expected no recommendations with an empty marketplace, got %d", len(recs))
	}
}
