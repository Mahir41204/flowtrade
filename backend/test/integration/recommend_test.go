package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/featureflags"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

type recommendationResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// TestRecommendationsGateOpensWhenFlagEnabled mirrors
// TestCustomStrategyGateOpensWhenFlagEnabled (feature_flag_test.go) for the
// second Phase 2 gate this same mechanism now protects: a plain customer is
// blocked by default, an admin can always reach it regardless, and flipping
// featureflags.FlagAIRecommendations through the real HTTP API opens it to
// that same customer with no new token.
func TestRecommendationsGateOpensWhenFlagEnabled(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagAIRecommendations, "recommendations"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() {
		adminToken, _ := adminTokenForScope(t, r, "rec-cleanup-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
		testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagAIRecommendations,
			map[string]bool{"enabled": false}, adminToken, nil)
	})

	customerToken, _ := testutil.RegisterAndLogin(t, r, "rec-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	wBlocked := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/recommendations", nil, customerToken, nil)
	if wBlocked.Code != http.StatusForbidden {
		t.Fatalf("customer GET recommendations before flag enabled: status = %d, want 403, body: %s", wBlocked.Code, wBlocked.Body.String())
	}

	adminToken, _ := adminTokenForScope(t, r, "rec-admin-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	var recsAsAdmin []recommendationResponse
	wAdmin := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/recommendations", nil, adminToken, &recsAsAdmin)
	if wAdmin.Code != http.StatusOK {
		t.Fatalf("admin GET recommendations before flag enabled: status = %d, want 200, body: %s", wAdmin.Code, wAdmin.Body.String())
	}

	wEnable := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagAIRecommendations,
		map[string]bool{"enabled": true}, adminToken, nil)
	if wEnable.Code != http.StatusOK {
		t.Fatalf("enable flag: status = %d, want 200, body: %s", wEnable.Code, wEnable.Body.String())
	}

	var recs []recommendationResponse
	wAllowed := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies/recommendations", nil, customerToken, &recs)
	if wAllowed.Code != http.StatusOK {
		t.Fatalf("customer GET recommendations after flag enabled: status = %d, want 200, body: %s", wAllowed.Code, wAllowed.Body.String())
	}
	for _, rec := range recs {
		if rec.Reason == "" {
			t.Errorf("recommendation %q has no reason -- every recommendation must be explainable", rec.Name)
		}
	}
}

// TestFeatureFlagsListNeedsNoAdminScope confirms the customer-facing
// /api/feature-flags endpoint (handlers.ListEnabledFeatureFlags) works for
// an ordinary logged-in user with no admin role at all -- unlike
// /api/admin/feature-flags (see TestFeatureFlagRoutesRequireAdminRole),
// flag state isn't sensitive and the frontend needs it to decide whether to
// render a still-gated Phase 2 entry point.
func TestFeatureFlagsListNeedsNoAdminScope(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagAIRecommendations, "recommendations"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}

	customerToken, _ := testutil.RegisterAndLogin(t, r, "ff-list-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var flags map[string]bool
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/feature-flags", nil, customerToken, &flags)
	if w.Code != http.StatusOK {
		t.Fatalf("customer GET /api/feature-flags: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if _, ok := flags[featureflags.FlagAIRecommendations]; !ok {
		t.Errorf("expected %q in the response, got %v", featureflags.FlagAIRecommendations, flags)
	}
}
