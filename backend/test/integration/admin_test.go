package integration

import (
	"net/http"
	"sort"
	"testing"

	"github.com/gin-gonic/gin"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"
)

// promoteToAdmin grants both the coarse "admin" role and every granular
// admin scope (models.AdminScopes) -- the same end state
// database.backfillAdminScopes gives a pre-existing production admin
// account. Most tests just want "can do anything an admin can"; tests that
// specifically exercise scope restrictions use promoteToAdminScope instead.
func promoteToAdmin(t *testing.T, userID string) {
	t.Helper()
	if err := database.DB.Model(&models.UserRole{}).
		Where("user_id = ?", userID).
		Update("role", "admin").Error; err != nil {
		t.Fatalf("failed to promote test user to admin: %v", err)
	}
	for _, scope := range models.AdminScopes {
		if err := database.DB.Exec(`
			INSERT INTO user_roles (user_id, role)
			SELECT ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM user_roles WHERE user_id = ? AND role = ?)`,
			userID, scope, userID, scope).Error; err != nil {
			t.Fatalf("failed to grant admin scope %s: %v", scope, err)
		}
	}
}

// promoteToAdminScope grants the coarse "admin" role plus exactly the given
// granular scopes -- used to test that a narrower admin (e.g. customer
// support with no trading_ops) is refused the endpoints outside their scope.
func promoteToAdminScope(t *testing.T, userID string, scopes ...string) {
	t.Helper()
	if err := database.DB.Model(&models.UserRole{}).
		Where("user_id = ?", userID).
		Update("role", "admin").Error; err != nil {
		t.Fatalf("failed to promote test user to admin: %v", err)
	}
	for _, scope := range scopes {
		if err := database.DB.Exec(`
			INSERT INTO user_roles (user_id, role)
			SELECT ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM user_roles WHERE user_id = ? AND role = ?)`,
			userID, scope, userID, scope).Error; err != nil {
			t.Fatalf("failed to grant admin scope %s: %v", scope, err)
		}
	}
}

// adminTokenFor registers a fresh user, enrolls MFA (mandatory for the admin
// group -- middleware.RequireMFAEnrolled), promotes them to admin, and logs
// in again to get an access token whose embedded role claim actually says
// "admin" (a token minted before the promotion still says "user" -- see
// AuthHandler.Refresh's doc comment on why the role is only re-read on
// refresh/re-login, not on every request). Also returns the userID, since
// most admin-token callers end up needing it too (seeding fixtures owned by
// this user, marking their own KYC, etc.).
func adminTokenFor(t *testing.T, r *gin.Engine, email string) (accessToken, userID string) {
	t.Helper()
	return adminTokenWith(t, r, email, func(uid string) { promoteToAdmin(t, uid) })
}

// adminTokenForScope is adminTokenFor, but the token carries only the given
// granular admin scopes instead of all three -- for tests that confirm a
// narrower admin role is refused an endpoint outside its scope.
func adminTokenForScope(t *testing.T, r *gin.Engine, email string, scopes ...string) (accessToken, userID string) {
	t.Helper()
	return adminTokenWith(t, r, email, func(uid string) { promoteToAdminScope(t, uid, scopes...) })
}

func adminTokenWith(t *testing.T, r *gin.Engine, email string, promote func(userID string)) (accessToken, userID string) {
	t.Helper()
	testutil.RequireCredentialEncryptionKey(t)

	tokenBeforePromotion, userID := testutil.RegisterAndLogin(t, r, email, "correct-horse-battery-staple")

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

	promote(userID)

	var loginResp struct {
		MFAPendingToken string `json:"mfa_pending_token"`
	}
	wLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": email, "password": "correct-horse-battery-staple",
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
	return mfaResp.AccessToken, userID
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
	tokenAdmin, _ := adminTokenFor(t, r, "admin-sees-all@example.com")
	tokenOther, _ := testutil.RegisterAndLogin(t, r, "admin-sees-all-other@example.com", "correct-horse-battery-staple")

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

	testutil.DepositPaper(t, r, tokenOther, cheapest.MinCapital)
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

// TestResumeAutomationsOnlyTouchesWhatItHalted is the regression test for
// the point of HaltedByAdminAt existing at all: a platform-wide "resume
// all" must never resume an automation the user paused themselves.
func TestResumeAutomationsOnlyTouchesWhatItHalted(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, _ := adminTokenFor(t, r, "admin-resume-all@example.com")
	tokenUser, _ := testutil.RegisterAndLogin(t, r, "resume-all-user@example.com", "correct-horse-battery-staple")

	var strategies []struct {
		ID         string  `json:"id"`
		MinCapital float64 `json:"min_capital"`
	}
	wStrat := testutil.DoJSON(t, r, http.MethodGet, "/api/strategies", nil, tokenUser, &strategies)
	if wStrat.Code != http.StatusOK || len(strategies) < 2 {
		t.Fatalf("expected at least two seeded strategies, status=%d body=%s", wStrat.Code, wStrat.Body.String())
	}
	// Sort cheapest-first and take the two lowest-min-capital strategies --
	// both automations deploy in "paper" mode (live_sim/live have their own
	// gates, e.g. the 14-day paper track record, not what this test is
	// about), and paper automations for the same user share one portfolio
	// regardless of strategy, so two different strategies avoid needing to
	// juggle modes at all.
	sort.Slice(strategies, func(i, j int) bool { return strategies[i].MinCapital < strategies[j].MinCapital })
	testutil.DepositPaper(t, r, tokenUser, strategies[0].MinCapital+strategies[1].MinCapital)

	deploy := func(strategyID string, minCapital float64) string {
		var resp struct {
			ID string `json:"id"`
		}
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
			"strategy_id": strategyID, "mode": "paper", "capital": minCapital,
		}, tokenUser, &resp)
		if w.Code != http.StatusCreated {
			t.Fatalf("deploy: status = %d, want 201, body: %s", w.Code, w.Body.String())
		}
		return resp.ID
	}
	willBeHalted := deploy(strategies[0].ID, strategies[0].MinCapital)
	willBePausedByUser := deploy(strategies[1].ID, strategies[1].MinCapital)

	// The user pauses one themselves, deliberately, before any admin action.
	wPause := testutil.DoJSON(t, r, http.MethodPatch, "/api/automations/"+willBePausedByUser+"/status",
		map[string]string{"status": "paused"}, tokenUser, nil)
	if wPause.Code != http.StatusOK {
		t.Fatalf("user pause: status = %d, want 200, body: %s", wPause.Code, wPause.Body.String())
	}

	wHalt := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/halt-automations", nil, tokenAdmin, nil)
	if wHalt.Code != http.StatusOK {
		t.Fatalf("halt-automations: status = %d, want 200, body: %s", wHalt.Code, wHalt.Body.String())
	}

	var afterHalt []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/automations", nil, tokenUser, &afterHalt)
	for _, a := range afterHalt {
		if a.Status != "paused" {
			t.Errorf("after halt-automations: automation %s status = %q, want paused", a.ID, a.Status)
		}
	}

	var resumeResp struct {
		Resumed int `json:"resumed"`
	}
	wResume := testutil.DoJSON(t, r, http.MethodPost, "/api/admin/resume-automations", nil, tokenAdmin, &resumeResp)
	if wResume.Code != http.StatusOK {
		t.Fatalf("resume-automations: status = %d, want 200, body: %s", wResume.Code, wResume.Body.String())
	}
	if resumeResp.Resumed != 1 {
		t.Errorf("resume-automations resumed = %d, want exactly 1 (only the halted one, not the user-paused one)", resumeResp.Resumed)
	}

	var afterResume []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	testutil.DoJSON(t, r, http.MethodGet, "/api/automations", nil, tokenUser, &afterResume)
	for _, a := range afterResume {
		switch a.ID {
		case willBeHalted:
			if a.Status != "running" {
				t.Errorf("the platform-halted automation status = %q after resume-all, want running", a.Status)
			}
		case willBePausedByUser:
			if a.Status != "paused" {
				t.Errorf("the user-paused automation status = %q after resume-all, want still paused -- "+
					"resume-all must never touch an automation the user paused themselves", a.Status)
			}
		}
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
