package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/featureflags"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestFeatureFlagRoutesRequireAdminRole confirms a plain customer (no admin
// role at all) is refused both routes -- the coarse gate every /admin/*
// route shares (middleware.RequireRole("admin")), before any scope check.
func TestFeatureFlagRoutesRequireAdminRole(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	customerToken, _ := testutil.RegisterAndLogin(t, r, "ff-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	wGet := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/feature-flags", nil, customerToken, nil)
	if wGet.Code != http.StatusForbidden {
		t.Errorf("customer GET feature-flags: status = %d, want 403", wGet.Code)
	}
	wPatch := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagCustomStrategyBuilder,
		map[string]bool{"enabled": true}, customerToken, nil)
	if wPatch.Code != http.StatusForbidden {
		t.Errorf("customer PATCH feature-flags: status = %d, want 403", wPatch.Code)
	}
}

// TestListFeatureFlagsAnyAdminScope confirms viewing is read-only-safe --
// any admin scope (here, the narrowest, customer_support) can see the list.
func TestListFeatureFlagsAnyAdminScope(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := adminTokenForScope(t, r, "ff-support-"+uuid.NewString()[:8]+"@example.com", "customer_support")

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/feature-flags", nil, token, nil)
	if w.Code != http.StatusOK {
		t.Errorf("customer_support-scoped admin GET feature-flags: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
}

// TestSetFeatureFlagRequiresPlatformAdmin confirms toggling a flag needs the
// widest scope, same tier as UpdateMinCapital -- a narrower admin scope
// (customer_support) can see flags but not flip them.
func TestSetFeatureFlagRequiresPlatformAdmin(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	key := "test.scope_check." + uuid.NewString()
	if err := featureflags.EnsureDefined(key, "test"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM feature_flags WHERE key = ?", key) })

	narrowToken, _ := adminTokenForScope(t, r, "ff-narrow-"+uuid.NewString()[:8]+"@example.com", "customer_support")
	wNarrow := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+key, map[string]bool{"enabled": true}, narrowToken, nil)
	if wNarrow.Code != http.StatusForbidden {
		t.Errorf("customer_support-scoped admin PATCH feature-flags: status = %d, want 403", wNarrow.Code)
	}

	widetoken, _ := adminTokenForScope(t, r, "ff-wide-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	wWide := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+key, map[string]bool{"enabled": true}, widetoken, nil)
	if wWide.Code != http.StatusOK {
		t.Errorf("platform_admin PATCH feature-flags: status = %d, want 200, body: %s", wWide.Code, wWide.Body.String())
	}
}

// TestCustomStrategyGateOpensWhenFlagEnabled is the end-to-end proof this
// whole system exists for: a plain customer is blocked by default, a
// platform_admin flips the flag through the real HTTP API (not by calling
// featureflags.SetEnabled directly), and the SAME customer -- no new
// token, no role change -- can now reach the gated endpoint. Restores the
// flag to disabled afterward so it can't leak into
// TestCreateCustomStrategyRequiresAdmin (custom_strategy_test.go) or any
// other test sharing this package's one, never-schema-isolated database.
func TestCustomStrategyGateOpensWhenFlagEnabled(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagCustomStrategyBuilder, "custom strategy builder"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() {
		adminToken, _ := adminTokenForScope(t, r, "ff-cleanup-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
		testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagCustomStrategyBuilder,
			map[string]bool{"enabled": false}, adminToken, nil)
	})

	customerToken, _ := testutil.RegisterAndLogin(t, r, "ff-gated-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	wBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
		"name":  "Should Be Blocked",
		"rules": validRuleDefinition(),
	}, customerToken, nil)
	if wBlocked.Code != http.StatusForbidden {
		t.Fatalf("customer create before flag enabled: status = %d, want 403, body: %s", wBlocked.Code, wBlocked.Body.String())
	}

	adminToken, _ := adminTokenForScope(t, r, "ff-admin-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	wEnable := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagCustomStrategyBuilder,
		map[string]bool{"enabled": true}, adminToken, nil)
	if wEnable.Code != http.StatusOK {
		t.Fatalf("enable flag: status = %d, want 200, body: %s", wEnable.Code, wEnable.Body.String())
	}

	wAllowed := testutil.DoJSON(t, r, http.MethodPost, "/api/strategies/custom", map[string]any{
		"name":  "Should Now Succeed",
		"rules": validRuleDefinition(),
	}, customerToken, nil)
	if wAllowed.Code != http.StatusCreated {
		t.Fatalf("customer create after flag enabled: status = %d, want 201, body: %s", wAllowed.Code, wAllowed.Body.String())
	}
}
