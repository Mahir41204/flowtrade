package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/featureflags"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// seedPublicStrategy inserts a minimal public strategy directly, bypassing
// the HTTP create paths -- these tests care about rating/reporting an
// EXISTING public strategy, not strategy creation itself (already covered
// by custom_strategy_test.go).
func seedPublicStrategy(t *testing.T, db *gorm.DB, name string) uuid.UUID {
	t.Helper()
	s := models.Strategy{
		ID: uuid.New(), Name: name, Category: "Momentum",
		Description: "test strategy for community-feature tests",
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("seed strategy: %v", err)
	}
	return s.ID
}

type communityResp struct {
	ID          string   `json:"id"`
	AuthorName  *string  `json:"author_name"`
	AvgRating   *float64 `json:"avg_rating"`
	RatingCount int64    `json:"rating_count"`
}

// TestCommunityGatesOpenWhenFlagEnabled mirrors the same pattern
// TestRecommendationsGateOpensWhenFlagEnabled/TestCustomStrategyGateOpensWhenFlagEnabled
// use: a plain customer is blocked by default on both rate and report, an
// admin always passes, and flipping featureflags.FlagCommunityStrategies
// through the real HTTP API opens both to that same customer.
func TestCommunityGatesOpenWhenFlagEnabled(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagCommunityStrategies, "community"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() {
		adminToken, _ := adminTokenForScope(t, r, "cs-cleanup-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
		testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagCommunityStrategies,
			map[string]bool{"enabled": false}, adminToken, nil)
	})

	strategyID := seedPublicStrategy(t, db, "Community Gate Test")
	customerToken, _ := testutil.RegisterAndLogin(t, r, "cs-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	wRateBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/rate",
		map[string]int{"stars": 5}, customerToken, nil)
	if wRateBlocked.Code != http.StatusForbidden {
		t.Errorf("customer rate before flag enabled: status = %d, want 403", wRateBlocked.Code)
	}
	wReportBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/report",
		map[string]string{"reason": "looks like spam"}, customerToken, nil)
	if wReportBlocked.Code != http.StatusForbidden {
		t.Errorf("customer report before flag enabled: status = %d, want 403", wReportBlocked.Code)
	}

	adminToken, _ := adminTokenForScope(t, r, "cs-admin-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	wRateAdmin := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/rate",
		map[string]int{"stars": 4}, adminToken, nil)
	if wRateAdmin.Code != http.StatusOK {
		t.Errorf("admin rate before flag enabled: status = %d, want 200, body: %s", wRateAdmin.Code, wRateAdmin.Body.String())
	}

	wEnable := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagCommunityStrategies,
		map[string]bool{"enabled": true}, adminToken, nil)
	if wEnable.Code != http.StatusOK {
		t.Fatalf("enable flag: status = %d, want 200, body: %s", wEnable.Code, wEnable.Body.String())
	}

	wRateAllowed := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/rate",
		map[string]int{"stars": 5}, customerToken, nil)
	if wRateAllowed.Code != http.StatusOK {
		t.Errorf("customer rate after flag enabled: status = %d, want 200, body: %s", wRateAllowed.Code, wRateAllowed.Body.String())
	}
	wReportAllowed := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/report",
		map[string]string{"reason": "looks like spam"}, customerToken, nil)
	if wReportAllowed.Code != http.StatusCreated {
		t.Errorf("customer report after flag enabled: status = %d, want 201, body: %s", wReportAllowed.Code, wReportAllowed.Body.String())
	}
}

// TestRateStrategyUpserts confirms a second rating from the same user
// overwrites the first rather than creating a second row -- avg_rating
// should reflect the LATEST value, not an average across both submissions.
func TestRateStrategyUpserts(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	strategyID := seedPublicStrategy(t, db, "Rate Upsert Test")
	adminToken, _ := adminTokenFor(t, r, "cs-rate-"+uuid.NewString()[:8]+"@example.com")

	w1 := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/rate",
		map[string]int{"stars": 2}, adminToken, nil)
	if w1.Code != http.StatusOK {
		t.Fatalf("first rate: status = %d, want 200, body: %s", w1.Code, w1.Body.String())
	}
	w2 := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/rate",
		map[string]int{"stars": 5}, adminToken, nil)
	if w2.Code != http.StatusOK {
		t.Fatalf("second rate: status = %d, want 200, body: %s", w2.Code, w2.Body.String())
	}

	var got communityResp
	w3 := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/"+strategyID.String(), nil, adminToken, &got)
	if w3.Code != http.StatusOK {
		t.Fatalf("get by id: status = %d, want 200, body: %s", w3.Code, w3.Body.String())
	}
	if got.RatingCount != 1 {
		t.Errorf("rating_count = %d, want 1 (upsert, not a second row)", got.RatingCount)
	}
	if got.AvgRating == nil || *got.AvgRating != 5 {
		t.Errorf("avg_rating = %v, want 5 (the latest submission)", got.AvgRating)
	}
}

// TestRateStrategyRejectsOutOfRange confirms the 1-5 bound is enforced.
func TestRateStrategyRejectsOutOfRange(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	strategyID := seedPublicStrategy(t, db, "Rate Range Test")
	adminToken, _ := adminTokenFor(t, r, "cs-range-"+uuid.NewString()[:8]+"@example.com")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/"+strategyID.String()+"/rate",
		map[string]int{"stars": 6}, adminToken, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("rate with stars=6: status = %d, want 400, body: %s", w.Code, w.Body.String())
	}
}

// TestResolveStrategyReportDismissLeavesStrategyPublic confirms dismissing
// a report (unpublish=false) resolves it but never touches the strategy.
func TestResolveStrategyReportDismissLeavesStrategyPublic(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	strategyID := seedPublicStrategy(t, db, "Dismiss Test")
	adminToken, _ := adminTokenFor(t, r, "cs-dismiss-"+uuid.NewString()[:8]+"@example.com")

	report := models.StrategyReport{
		ID: uuid.New(), StrategyID: strategyID, ReporterUserID: uuid.New(),
		Reason: "test report", Status: models.StrategyReportStatusOpen,
	}
	if err := db.Create(&report).Error; err != nil {
		t.Fatalf("seed report: %v", err)
	}

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategy-reports/"+report.ID.String()+"/resolve",
		map[string]any{"note": "not actually spam", "unpublish": false}, adminToken, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("resolve (dismiss): status = %d, want 200, body: %s", w.Code, w.Body.String())
	}

	var strategy models.Strategy
	if err := db.Where("id = ?", strategyID).First(&strategy).Error; err != nil {
		t.Fatalf("reload strategy: %v", err)
	}
	if !strategy.IsPublic {
		t.Errorf("strategy IsPublic = false after a dismissed report, want still true")
	}
}

// TestResolveStrategyReportUnpublishHidesStrategy confirms resolving WITH
// unpublish=true actually flips the strategy's IsPublic to false.
func TestResolveStrategyReportUnpublishHidesStrategy(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	strategyID := seedPublicStrategy(t, db, "Unpublish Test")
	adminToken, _ := adminTokenFor(t, r, "cs-unpub-"+uuid.NewString()[:8]+"@example.com")

	report := models.StrategyReport{
		ID: uuid.New(), StrategyID: strategyID, ReporterUserID: uuid.New(),
		Reason: "genuinely bad", Status: models.StrategyReportStatusOpen,
	}
	if err := db.Create(&report).Error; err != nil {
		t.Fatalf("seed report: %v", err)
	}

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategy-reports/"+report.ID.String()+"/resolve",
		map[string]any{"note": "confirmed spam, pulled", "unpublish": true}, adminToken, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("resolve (unpublish): status = %d, want 200, body: %s", w.Code, w.Body.String())
	}

	var strategy models.Strategy
	if err := db.Where("id = ?", strategyID).First(&strategy).Error; err != nil {
		t.Fatalf("reload strategy: %v", err)
	}
	if strategy.IsPublic {
		t.Errorf("strategy IsPublic = true after unpublish=true resolution, want false")
	}

	// A resolved report no longer shows up in the default (open) queue.
	var openReports []communityResp
	wList := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/strategy-reports", nil, adminToken, &openReports)
	if wList.Code != http.StatusOK {
		t.Fatalf("list open reports: status = %d, want 200", wList.Code)
	}
	for _, rep := range openReports {
		if rep.ID == report.ID.String() {
			t.Errorf("resolved report %s still appears in the open queue", report.ID)
		}
	}
}

// TestListStrategyReportsNeedsAdminScopeResolveNeedsTradingOps confirms the
// two-tier scope split: viewing needs any admin scope, resolving needs
// trading_ops or higher (matches ImposeRestriction's own tier).
func TestListStrategyReportsNeedsAdminScopeResolveNeedsTradingOps(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	strategyID := seedPublicStrategy(t, db, "Scope Test")
	narrowToken, _ := adminTokenForScope(t, r, "cs-narrow-"+uuid.NewString()[:8]+"@example.com", "customer_support")

	wList := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/strategy-reports", nil, narrowToken, nil)
	if wList.Code != http.StatusOK {
		t.Errorf("customer_support list reports: status = %d, want 200", wList.Code)
	}

	report := models.StrategyReport{
		ID: uuid.New(), StrategyID: strategyID, ReporterUserID: uuid.New(),
		Reason: "scope test", Status: models.StrategyReportStatusOpen,
	}
	if err := db.Create(&report).Error; err != nil {
		t.Fatalf("seed report: %v", err)
	}

	wResolve := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/strategy-reports/"+report.ID.String()+"/resolve",
		map[string]any{"note": "n/a", "unpublish": false}, narrowToken, nil)
	if wResolve.Code != http.StatusForbidden {
		t.Errorf("customer_support resolve report: status = %d, want 403", wResolve.Code)
	}
}
