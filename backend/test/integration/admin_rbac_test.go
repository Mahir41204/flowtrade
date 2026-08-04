package integration

import (
	"net/http"
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests cover the granular admin scope system (models.AdminScopes,
// middleware.RequireScope): the coarse "admin" role used to be the only
// gate on every /api/admin/* route, so a customer-support hire reviewing
// KYC submissions necessarily also had the ability to flatten a user's live
// positions or revoke a SEBI filing. adminTokenFor (used by every other
// admin-focused test in this package) still grants all three scopes, so
// none of that existing coverage changes -- these tests specifically probe
// the narrower tokens adminTokenForScope produces.

// TestCustomerSupportCanReadButNotActOnTrading confirms the narrowest admin
// scope can see the same read-only views any admin could before this
// system existed, but is refused the endpoints that touch trading/risk
// state or platform config.
func TestCustomerSupportCanReadButNotActOnTrading(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, targetUserID := adminTokenForScope(t, r,
		"rbac-support-"+uuid.NewString()[:8]+"@example.com", models.AdminScopeCustomerSupport)

	// Read-only + KYC review: allowed.
	for _, path := range []string{"/api/admin/dashboard", "/api/admin/kyc", "/api/admin/alerts"} {
		w := testutil.DoJSON(t, r, http.MethodGet, path, nil, token, nil)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s as customer_support: status = %d, want 200, body: %s", path, w.Code, w.Body.String())
		}
	}

	// Anything that touches trading/risk state or platform config: refused.
	cases := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/admin/halt-automations", nil},
		{http.MethodPost, "/api/admin/users/" + targetUserID + "/halt", nil},
		{http.MethodPost, "/api/admin/users/" + targetUserID + "/restrictions",
			map[string]any{"kind": "manual_trading_blocked", "reason": "test"}},
		{http.MethodPost, "/api/admin/alerts/test", nil},
		{http.MethodPost, "/api/admin/backtests/recompute", nil},
		{http.MethodPost, "/api/admin/users/" + targetUserID + "/flatten", nil},
	}
	for _, tc := range cases {
		w := testutil.DoJSON(t, r, tc.method, tc.path, tc.body, token, nil)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s as customer_support: status = %d, want 403, body: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

// TestTradingOpsCanHaltAndFlattenButNotChangePlatformConfig confirms
// trading_ops unlocks the trading-state endpoints customer_support was
// refused, but stops short of platform_admin-only config changes.
func TestTradingOpsCanHaltAndFlattenButNotChangePlatformConfig(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, targetUserID := adminTokenForScope(t, r,
		"rbac-tradingops-"+uuid.NewString()[:8]+"@example.com", models.AdminScopeTradingOps)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	// Trading-state actions: allowed.
	wHalt := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/halt", nil, token, nil)
	if wHalt.Code != http.StatusOK {
		t.Errorf("halt user as trading_ops: status = %d, want 200, body: %s", wHalt.Code, wHalt.Body.String())
	}
	wFlatten := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/flatten",
		map[string]any{"confirm": "FLATTEN ALL POSITIONS"}, token, nil)
	if wFlatten.Code != http.StatusOK {
		t.Errorf("flatten user as trading_ops: status = %d, want 200, body: %s", wFlatten.Code, wFlatten.Body.String())
	}

	// Platform-admin-only actions: refused.
	wMinCap := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/strategies/"+strategyID.String()+"/min-capital",
		map[string]any{"min_capital": 10000}, token, nil)
	if wMinCap.Code != http.StatusForbidden {
		t.Errorf("min-capital change as trading_ops: status = %d, want 403, body: %s", wMinCap.Code, wMinCap.Body.String())
	}
	wGrant := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/admin-scopes",
		map[string]any{"scope": models.AdminScopeCustomerSupport}, token, nil)
	if wGrant.Code != http.StatusForbidden {
		t.Errorf("grant scope as trading_ops: status = %d, want 403, body: %s", wGrant.Code, wGrant.Body.String())
	}
}

// TestPlatformAdminCanGrantAndRevokeScopes exercises the role-management
// endpoints themselves: granting a scope to an existing admin, seeing it
// reflected in ListAdminScopes, then revoking it.
func TestPlatformAdminCanGrantAndRevokeScopes(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	platformToken, _ := adminTokenForScope(t, r,
		"rbac-platform-"+uuid.NewString()[:8]+"@example.com", models.AdminScopePlatformAdmin)
	_, targetUserID := adminTokenForScope(t, r,
		"rbac-target-"+uuid.NewString()[:8]+"@example.com", models.AdminScopeCustomerSupport)

	var grantResp struct {
		Scope string `json:"scope"`
	}
	wGrant := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/admin-scopes",
		map[string]any{"scope": models.AdminScopeTradingOps}, platformToken, &grantResp)
	if wGrant.Code != http.StatusCreated {
		t.Fatalf("grant scope: status = %d, want 201, body: %s", wGrant.Code, wGrant.Body.String())
	}
	if grantResp.Scope != models.AdminScopeTradingOps {
		t.Errorf("grant response scope = %q, want %q", grantResp.Scope, models.AdminScopeTradingOps)
	}

	// Granting the same scope twice is a conflict, not a silent success --
	// otherwise the audit trail would show a grant that already existed.
	wDup := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+targetUserID+"/admin-scopes",
		map[string]any{"scope": models.AdminScopeTradingOps}, platformToken, nil)
	if wDup.Code != http.StatusConflict {
		t.Errorf("duplicate grant: status = %d, want 409, body: %s", wDup.Code, wDup.Body.String())
	}

	var listResp []struct {
		UserID string   `json:"user_id"`
		Scopes []string `json:"scopes"`
	}
	wList := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/admins", nil, platformToken, &listResp)
	if wList.Code != http.StatusOK {
		t.Fatalf("list admin scopes: status = %d, want 200, body: %s", wList.Code, wList.Body.String())
	}
	found := false
	for _, row := range listResp {
		if row.UserID != targetUserID {
			continue
		}
		found = true
		hasBoth := containsStr(row.Scopes, models.AdminScopeCustomerSupport) && containsStr(row.Scopes, models.AdminScopeTradingOps)
		if !hasBoth {
			t.Errorf("target user's scopes = %v, want both customer_support and trading_ops", row.Scopes)
		}
	}
	if !found {
		t.Fatalf("target user %s not present in /api/admin/admins listing", targetUserID)
	}

	wRevoke := testutil.DoJSON(t, r, http.MethodPost,
		"/api/admin/users/"+targetUserID+"/admin-scopes/"+models.AdminScopeTradingOps+"/revoke", nil, platformToken, nil)
	if wRevoke.Code != http.StatusOK {
		t.Fatalf("revoke scope: status = %d, want 200, body: %s", wRevoke.Code, wRevoke.Body.String())
	}
	wRevokeAgain := testutil.DoJSON(t, r, http.MethodPost,
		"/api/admin/users/"+targetUserID+"/admin-scopes/"+models.AdminScopeTradingOps+"/revoke", nil, platformToken, nil)
	if wRevokeAgain.Code != http.StatusNotFound {
		t.Errorf("re-revoke: status = %d, want 404 (already revoked)", wRevokeAgain.Code)
	}
}

// TestGrantAdminScopeRequiresExistingAdminRole confirms the scope-grant
// endpoint can only widen an existing admin account, not create one from
// scratch -- promoting a brand-new user straight to "admin" stays a direct
// DB operation (see routes.go's comment on adminGroup).
func TestGrantAdminScopeRequiresExistingAdminRole(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	platformToken, _ := adminTokenForScope(t, r,
		"rbac-platform2-"+uuid.NewString()[:8]+"@example.com", models.AdminScopePlatformAdmin)
	_, regularUserID := testutil.RegisterAndLogin(t, r,
		"rbac-regular-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/users/"+regularUserID+"/admin-scopes",
		map[string]any{"scope": models.AdminScopeCustomerSupport}, platformToken, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("grant scope to non-admin: status = %d, want 404, body: %s", w.Code, w.Body.String())
	}
}

// TestAdminWithNoGrantedScopesIsDeniedEverything covers the fail-closed
// edge case: an "admin" role row with zero granular scope rows (shouldn't
// happen to a real pre-existing account -- see database.backfillAdminScopes
// -- but is reachable if every scope is later revoked) can't fall back to
// treating "no scopes" as "all scopes."
func TestAdminWithNoGrantedScopesIsDeniedEverything(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := adminTokenForScope(t, r, "rbac-noscopes-"+uuid.NewString()[:8]+"@example.com")

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/dashboard", nil, token, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("dashboard with zero scopes: status = %d, want 403, body: %s", w.Code, w.Body.String())
	}
}

func containsStr(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
