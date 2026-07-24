package integration

import (
	"net/http"
	"testing"

	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"ruleforge/test/testutil"
)

func promoteToAdmin(t *testing.T, userID string) {
	t.Helper()
	if err := database.DB.Model(&models.UserRole{}).
		Where("user_id = ?", userID).
		Update("role", "admin").Error; err != nil {
		t.Fatalf("failed to promote test user to admin: %v", err)
	}
}

func TestAdminEndpointsRequireAdminRole(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "admin-endpoints-regular@example.com", "correct-horse-battery-staple")

	for _, path := range []string{
		"/api/admin/dashboard",
		"/api/admin/automations",
		"/api/admin/trades",
		"/api/admin/brokers",
		"/api/admin/risk-events",
	} {
		w := testutil.DoJSON(t, r, http.MethodGet, path, nil, token, nil)
		if w.Code != http.StatusForbidden {
			t.Errorf("GET %s as a non-admin: status = %d, want 403", path, w.Code)
		}
	}
}

func TestAdminAutomationsSeesAllUsers(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, userIDAdmin := testutil.RegisterAndLogin(t, r, "admin-sees-all@example.com", "correct-horse-battery-staple")
	tokenOther, _ := testutil.RegisterAndLogin(t, r, "admin-sees-all-other@example.com", "correct-horse-battery-staple")
	promoteToAdmin(t, userIDAdmin)

	var strategies []struct{ ID string }
	wStrat := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies", nil, tokenOther, &strategies)
	if wStrat.Code != http.StatusOK || len(strategies) == 0 {
		t.Fatalf("expected at least one seeded strategy to deploy against, status=%d body=%s", wStrat.Code, wStrat.Body.String())
	}

	wDeploy := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategies[0].ID, "mode": "paper", "capital": 100000,
	}, tokenOther, nil)
	if wDeploy.Code != http.StatusCreated {
		t.Fatalf("deploy automation as other user: status = %d, want 201, body: %s", wDeploy.Code, wDeploy.Body.String())
	}

	var adminAutomations []struct {
		UserID string `json:"user_id"`
	}
	w := testutil.DoJSON(t, r, http.MethodGet, "/api/admin/automations", nil, tokenAdmin, &adminAutomations)
	if w.Code != http.StatusOK {
		t.Fatalf("admin list automations: status = %d, want 200", w.Code)
	}

	found := false
	for _, a := range adminAutomations {
		if a.UserID != "" {
			found = true
		}
	}
	if !found || len(adminAutomations) == 0 {
		t.Error("admin automations list did not include the other user's automation")
	}
}

func TestHaltAutomationsRequiresAdmin(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "halt-not-admin@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/halt-automations", nil, token, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 for a non-admin calling halt-automations", w.Code)
	}
}
