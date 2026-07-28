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
	testutil.RequireCredentialEncryptionKey(t) // MFA enrollment below needs it
	r := testutil.NewRouter()
	tokenBeforePromotion, userIDAdmin := testutil.RegisterAndLogin(t, r, "admin-sees-all@example.com", "correct-horse-battery-staple")
	tokenOther, _ := testutil.RegisterAndLogin(t, r, "admin-sees-all-other@example.com", "correct-horse-battery-staple")

	// Admin routes require MFA (middleware.RequireMFAEnrolled) -- enroll
	// while this is still an ordinary user token (enroll/confirm only need
	// JWTAuth, not the admin role).
	var enrollResp struct {
		Secret string `json:"secret"`
	}
	wEnroll := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/enroll", nil, tokenBeforePromotion, &enrollResp)
	if wEnroll.Code != http.StatusOK {
		t.Fatalf("mfa/enroll: status = %d, want 200, body: %s", wEnroll.Code, wEnroll.Body.String())
	}
	wConfirm := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/confirm",
		map[string]string{"code": testutil.CurrentTOTPCode(t, enrollResp.Secret)}, tokenBeforePromotion, nil)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("mfa/confirm: status = %d, want 200", wConfirm.Code)
	}

	promoteToAdmin(t, userIDAdmin)

	// The role a request is authorized against is the one baked into its
	// access token at mint time (middleware.JWTAuth reads claims.Role, not a
	// live DB lookup -- only /api/auth/refresh re-reads it, see
	// AuthHandler.Refresh's doc comment). The token from RegisterAndLogin
	// above was minted before the promotion, so it still says "user"; log in
	// again to get one that reflects the new role. MFA is now enabled on
	// this account, so login returns a challenge rather than a session.
	var loginResp struct {
		MFAPendingToken string `json:"mfa_pending_token"`
	}
	wLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "admin-sees-all@example.com", "password": "correct-horse-battery-staple",
	}, "", &loginResp)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("re-login after promotion: status = %d, want 200", wLogin.Code)
	}
	var mfaResp struct {
		AccessToken string `json:"access_token"`
	}
	wMFA := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/mfa/verify", map[string]string{
		"mfa_pending_token": loginResp.MFAPendingToken,
		"code":              testutil.CurrentTOTPCode(t, enrollResp.Secret),
	}, "", &mfaResp)
	if wMFA.Code != http.StatusOK {
		t.Fatalf("mfa/verify after promotion: status = %d, want 200, body: %s", wMFA.Code, wMFA.Body.String())
	}
	tokenAdmin := mfaResp.AccessToken

	var strategies []struct {
		ID         string  `json:"id"`
		MinCapital float64 `json:"min_capital"`
	}
	wStrat := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies", nil, tokenOther, &strategies)
	if wStrat.Code != http.StatusOK || len(strategies) == 0 {
		t.Fatalf("expected at least one seeded strategy to deploy against, status=%d body=%s", wStrat.Code, wStrat.Body.String())
	}

	// Different strategies require different minimum capital (seed.go's
	// values, e.g. Breakout Rider needs Rs.300,000) -- pick the cheapest one
	// to deploy rather than assuming strategies[0] fits any fixed amount.
	cheapest := strategies[0]
	for _, s := range strategies {
		if s.MinCapital < cheapest.MinCapital {
			cheapest = s
		}
	}

	wDeploy := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": cheapest.ID, "mode": "paper", "capital": cheapest.MinCapital,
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
