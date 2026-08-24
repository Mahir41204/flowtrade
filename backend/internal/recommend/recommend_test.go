package recommend

import (
	"context"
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

func seedAutomation(t *testing.T, db *gorm.DB, userID, strategyID uuid.UUID) models.Automation {
	t.Helper()
	a := models.Automation{ID: uuid.New(), UserID: userID, StrategyID: strategyID}
	if err := db.Create(&a).Error; err != nil {
		t.Fatalf("seed automation: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Automation{}, "id = ?", a.ID) })
	return a
}

// seedRealizedTrade records a closing sell (BuyQty stays 0, so risk.HeldLots
// never treats this as an open position -- see that function's own
// buy_qty <= 0 guard) carrying the given realized P&L against an
// automation, the input aggregateProfitByStrategy sums by strategy.
func seedRealizedTrade(t *testing.T, db *gorm.DB, userID, automationID uuid.UUID, pnl float64) {
	t.Helper()
	tr := models.Trade{
		ID: uuid.New(), UserID: userID, AutomationID: &automationID,
		Symbol: "TESTSYM", Side: "sell", Qty: 1, Price: 100, PnL: pnl,
	}
	if err := db.Create(&tr).Error; err != nil {
		t.Fatalf("seed trade: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Trade{}, "id = ?", tr.ID) })
}

func seedFavorite(t *testing.T, db *gorm.DB, userID, strategyID uuid.UUID) {
	t.Helper()
	us := models.UserStrategy{ID: uuid.New(), UserID: userID, StrategyID: strategyID, IsFavorite: true}
	if err := db.Create(&us).Error; err != nil {
		t.Fatalf("seed favorite: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.UserStrategy{}, "id = ?", us.ID) })
}

func TestForUser_ColdStartFallsBackToProfit(t *testing.T) {
	db := requireTestDB(t)

	profitable := seedStrategy(t, db, "Profitable One", "Momentum", "medium", "swing", nil)
	quiet := seedStrategy(t, db, "Quiet One", "Breakout", "low", "swing", nil)

	// Realized P&L across other users' automations is what should separate
	// these two -- not likes, which "Profitable One" deliberately has none of.
	runnerA := uuid.New()
	autoA := seedAutomation(t, db, runnerA, profitable.ID)
	seedRealizedTrade(t, db, runnerA, autoA.ID, 5000)

	runnerB := uuid.New()
	autoB := seedAutomation(t, db, runnerB, quiet.ID)
	seedRealizedTrade(t, db, runnerB, autoB.ID, 100)

	user := uuid.New() // no automations, no favorites -- pure cold start
	recs, err := ForUser(context.Background(), user)
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 recommendations, got %d", len(recs))
	}
	if recs[0].ID != profitable.ID {
		t.Errorf("expected %q (more platform-wide profit) first, got %q", profitable.Name, recs[0].Name)
	}
	if recs[1].ID != quiet.ID {
		t.Errorf("expected %q second, got %q", quiet.Name, recs[1].Name)
	}
	for _, r := range recs {
		if r.Reason != "One of the most profitable strategies on FlowTrade" {
			t.Errorf("cold-start reason = %q, want the honest profit-based label", r.Reason)
		}
	}
}

func TestForUser_ExcludesBeginnerFriendlyStrategies(t *testing.T) {
	db := requireTestDB(t)

	beginner := seedStrategy(t, db, "Beginner Pick", "Momentum", "medium", "swing", nil)
	if err := db.Model(&beginner).Update("beginner_friendly", true).Error; err != nil {
		t.Fatalf("mark beginner_friendly: %v", err)
	}
	advanced := seedStrategy(t, db, "Advanced Pick", "Momentum", "medium", "swing", nil)

	recs, err := ForUser(context.Background(), uuid.New())
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	for _, r := range recs {
		if r.ID == beginner.ID {
			t.Fatalf("beginner-friendly strategy %q should never be recommended here", beginner.Name)
		}
	}
	found := false
	for _, r := range recs {
		if r.ID == advanced.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("expected non-beginner strategy %q to still be recommended", advanced.Name)
	}
}

func TestForUser_PersonalizedByCategoryOutranksUnrelated(t *testing.T) {
	db := requireTestDB(t)

	user := uuid.New()
	engaged := seedStrategy(t, db, "Momentum Engaged", "Momentum", "medium", "swing", nil)
	seedAutomation(t, db, user, engaged.ID)

	sameCategory := seedStrategy(t, db, "Momentum Two", "Momentum", "high", "swing", nil)
	unrelated := seedStrategy(t, db, "Value Pick", "Value", "low", "long-term", nil)

	recs, err := ForUser(context.Background(), user)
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
		t.Fatalf("expected the unrelated strategy to still appear as a profit fallback, got %q", recs[1].Name)
	}
	if recs[1].Reason != "One of the most profitable strategies on FlowTrade" {
		t.Errorf("unrelated strategy's reason = %q, want the profit fallback label", recs[1].Reason)
	}
}

func TestForUser_ExcludesAlreadyFavorited(t *testing.T) {
	db := requireTestDB(t)

	user := uuid.New()
	favorited := seedStrategy(t, db, "Already Liked", "Momentum", "medium", "swing", nil)
	seedFavorite(t, db, user, favorited.ID)

	recs, err := ForUser(context.Background(), user)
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

	recs, err := ForUser(context.Background(), user)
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

	recs, err := ForUser(context.Background(), uuid.New())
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

	recs, err := ForUser(context.Background(), uuid.New())
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != maxRecommendations {
		t.Fatalf("expected exactly %d recommendations, got %d", maxRecommendations, len(recs))
	}
}

func TestForUser_NoPublicStrategiesReturnsEmpty(t *testing.T) {
	requireTestDB(t)

	recs, err := ForUser(context.Background(), uuid.New())
	if err != nil {
		t.Fatalf("ForUser: %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("expected no recommendations with an empty marketplace, got %d", len(recs))
	}
}

func TestSimilarTo_MatchesSameCategory(t *testing.T) {
	db := requireTestDB(t)

	target := seedStrategy(t, db, "Target Momentum", "Momentum", "medium", "swing", nil)
	sameCategory := seedStrategy(t, db, "Momentum Sibling", "Momentum", "high", "swing", nil)
	unrelated := seedStrategy(t, db, "Value Pick", "Value", "low", "long-term", nil)

	recs, err := SimilarTo(context.Background(), target.ID, uuid.New())
	if err != nil {
		t.Fatalf("SimilarTo: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 recommendations (target excluded), got %d", len(recs))
	}
	if recs[0].ID != sameCategory.ID {
		t.Fatalf("expected the same-category strategy ranked first, got %q", recs[0].Name)
	}
	if recs[0].Reason != "Same Momentum category as Target Momentum" {
		t.Errorf("reason = %q", recs[0].Reason)
	}
	if recs[1].ID != unrelated.ID {
		t.Fatalf("expected the unrelated strategy to still appear as a profit fallback, got %q", recs[1].Name)
	}
	if recs[1].Reason != "One of the most profitable strategies on FlowTrade" {
		t.Errorf("unrelated strategy's reason = %q, want the profit fallback label", recs[1].Reason)
	}
}

func TestSimilarTo_ExcludesTargetItself(t *testing.T) {
	db := requireTestDB(t)

	target := seedStrategy(t, db, "Solo Strategy", "Momentum", "medium", "swing", nil)

	recs, err := SimilarTo(context.Background(), target.ID, uuid.New())
	if err != nil {
		t.Fatalf("SimilarTo: %v", err)
	}
	for _, r := range recs {
		if r.ID == target.ID {
			t.Fatalf("target strategy %q should never recommend itself", target.Name)
		}
	}
}

func TestSimilarTo_ExcludesBeginnerFriendlyStrategies(t *testing.T) {
	db := requireTestDB(t)

	target := seedStrategy(t, db, "Target", "Momentum", "medium", "swing", nil)
	beginner := seedStrategy(t, db, "Beginner Sibling", "Momentum", "medium", "swing", nil)
	if err := db.Model(&beginner).Update("beginner_friendly", true).Error; err != nil {
		t.Fatalf("mark beginner_friendly: %v", err)
	}

	recs, err := SimilarTo(context.Background(), target.ID, uuid.New())
	if err != nil {
		t.Fatalf("SimilarTo: %v", err)
	}
	for _, r := range recs {
		if r.ID == beginner.ID {
			t.Fatalf("beginner-friendly strategy %q should never be recommended here", beginner.Name)
		}
	}
}

func TestSimilarTo_ExcludesUsersOwnEngagement(t *testing.T) {
	db := requireTestDB(t)

	user := uuid.New()
	target := seedStrategy(t, db, "Target", "Momentum", "medium", "swing", nil)
	alreadyRunning := seedStrategy(t, db, "Already Running", "Momentum", "medium", "swing", nil)
	seedAutomation(t, db, user, alreadyRunning.ID)

	recs, err := SimilarTo(context.Background(), target.ID, user)
	if err != nil {
		t.Fatalf("SimilarTo: %v", err)
	}
	for _, r := range recs {
		if r.ID == alreadyRunning.ID {
			t.Fatalf("strategy %q the user already runs should not be recommended again", alreadyRunning.Name)
		}
	}
}
