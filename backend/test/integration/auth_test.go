package integration

import (
	"net/http"
	"net/url"
	"testing"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/gin-gonic/gin"
)

// tokenFromLink extracts the ?token= query parameter from a dev_verification_link/
// dev_link URL -- the escape hatch handlers.devLinkForResponse returns outside
// production so tests (and local dev without SMTP configured) can complete an
// email-based flow without a real mailbox.
func tokenFromLink(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatalf("failed to parse link %q: %v", link, err)
	}
	tok := u.Query().Get("token")
	if tok == "" {
		t.Fatalf("link %q has no token query param", link)
	}
	return tok
}

// registerAndVerify runs a full register -> verify-email round trip and
// returns the resulting session, so tests that only care about what happens
// AFTER a verified account exists don't each spend their own share of the
// 10/min auth rate limit getting there. Note each test still gets its own
// fresh limiter regardless (testutil.NewRouter rebuilds the whole engine,
// including a new middleware.RateLimit closure), so budgets aren't shared
// ACROSS tests -- only within one.
func registerAndVerify(t *testing.T, r *gin.Engine, email, password string) (accessToken string, refreshCookie *http.Cookie, userID string) {
	t.Helper()

	var registerResp struct {
		DevVerificationLink string `json:"dev_verification_link"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email": email, "password": password,
	}, "", &registerResp)
	if w.Code != http.StatusCreated {
		t.Fatalf("register(%s): status = %d, want 201, body: %s", email, w.Code, w.Body.String())
	}

	var verifyResp struct {
		AccessToken string `json:"access_token"`
		User        struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	wVerify := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/verify-email",
		map[string]string{"token": tokenFromLink(t, registerResp.DevVerificationLink)}, "", &verifyResp)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify-email(%s): status = %d, want 200, body: %s", email, wVerify.Code, wVerify.Body.String())
	}

	return verifyResp.AccessToken, testutil.CookieFrom(t, wVerify, "rf_refresh"), verifyResp.User.ID
}

func TestRegisterAndVerifyFlow(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	// Register: no session yet -- only a "verify your email" response, since
	// login is hard-gated on EmailVerifiedAt (see handlers.AuthHandler.Login).
	var registerResp struct {
		Email               string `json:"email"`
		DevVerificationLink string `json:"dev_verification_link"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":     "alice@example.com",
		"password":  "correct-horse-battery-staple",
		"full_name": "Alice Example",
	}, "", &registerResp)

	if w.Code != http.StatusCreated {
		t.Fatalf("register: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
	if registerResp.Email != "alice@example.com" {
		t.Errorf("register: email = %q, want alice@example.com", registerResp.Email)
	}
	if registerResp.DevVerificationLink == "" {
		t.Fatal("register did not return a dev_verification_link outside production")
	}

	// Registering the same email twice must fail (no duplicate accounts).
	wDup := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    "alice@example.com",
		"password": "another-password-entirely",
	}, "", nil)
	if wDup.Code != http.StatusConflict {
		t.Errorf("duplicate register: status = %d, want 409", wDup.Code)
	}

	// A too-short password must be rejected.
	wShort := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    "bob@example.com",
		"password": "short",
	}, "", nil)
	if wShort.Code != http.StatusBadRequest {
		t.Errorf("short password register: status = %d, want 400", wShort.Code)
	}

	// Logging in before verifying must be refused.
	var unverifiedResp struct {
		Code string `json:"code"`
	}
	wUnverified := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email":    "alice@example.com",
		"password": "correct-horse-battery-staple",
	}, "", &unverifiedResp)
	if wUnverified.Code != http.StatusForbidden {
		t.Errorf("login before verification: status = %d, want 403", wUnverified.Code)
	}
	if unverifiedResp.Code != "email_unverified" {
		t.Errorf("login before verification: code = %q, want email_unverified", unverifiedResp.Code)
	}

	// Verifying the email logs the user straight in.
	var verifyResp struct {
		AccessToken string `json:"access_token"`
		User        struct {
			ID    string `json:"id"`
			Email string `json:"email"`
			Role  string `json:"role"`
		} `json:"user"`
	}
	wVerify := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/verify-email", map[string]string{
		"token": tokenFromLink(t, registerResp.DevVerificationLink),
	}, "", &verifyResp)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify-email: status = %d, want 200, body: %s", wVerify.Code, wVerify.Body.String())
	}
	if verifyResp.AccessToken == "" {
		t.Fatal("verify-email did not return an access token")
	}
	if verifyResp.User.Role != "user" {
		t.Errorf("verify-email: role = %q, want the default 'user' role, not something a client could influence", verifyResp.User.Role)
	}
	// The refresh token never appears in the JSON body -- only as an
	// httpOnly cookie (see handlers.setRefreshCookie).
	refreshCookie := testutil.CookieFrom(t, wVerify, "rf_refresh")
	if !refreshCookie.HttpOnly {
		t.Error("rf_refresh cookie is not HttpOnly")
	}

	// A second verify attempt with the same (now-consumed) token must fail.
	wVerifyAgain := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/verify-email", map[string]string{
		"token": tokenFromLink(t, registerResp.DevVerificationLink),
	}, "", nil)
	if wVerifyAgain.Code != http.StatusBadRequest {
		t.Errorf("re-using a consumed verification token: status = %d, want 400", wVerifyAgain.Code)
	}

	// The freshly-issued access token must work against a protected route
	// (not rate-limited -- /api/me sits outside authGroup).
	var meResp struct {
		UserID string `json:"user_id"`
	}
	wMe := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, verifyResp.AccessToken, &meResp)
	if wMe.Code != http.StatusOK {
		t.Fatalf("/api/me with fresh access token: status = %d, want 200", wMe.Code)
	}
	if meResp.UserID != verifyResp.User.ID {
		t.Errorf("/api/me user_id = %q, want %q", meResp.UserID, verifyResp.User.ID)
	}
}

func TestLoginFlow(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	registerAndVerify(t, r, "alice@example.com", "correct-horse-battery-staple")

	// Login with the correct password succeeds...
	wLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email":    "alice@example.com",
		"password": "correct-horse-battery-staple",
	}, "", nil)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login: status = %d, want 200, body: %s", wLogin.Code, wLogin.Body.String())
	}

	// ...but the wrong password does not, and doesn't leak which part was wrong.
	var loginFailResp struct {
		Error string `json:"error"`
	}
	wLoginFail := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email":    "alice@example.com",
		"password": "totally-wrong-password",
	}, "", &loginFailResp)
	if wLoginFail.Code != http.StatusUnauthorized {
		t.Errorf("wrong-password login: status = %d, want 401", wLoginFail.Code)
	}
	if loginFailResp.Error != "invalid credentials" {
		t.Errorf("wrong-password login error = %q -- must be identical to the unknown-email case so login can't be used to enumerate registered emails", loginFailResp.Error)
	}

	// Logging in with an email that was never registered must return the
	// exact same error/status as a wrong password -- distinguishing them
	// would let an attacker enumerate registered emails.
	var unknownEmailResp struct {
		Error string `json:"error"`
	}
	wUnknown := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email":    "never-registered@example.com",
		"password": "whatever",
	}, "", &unknownEmailResp)
	if wUnknown.Code != http.StatusUnauthorized {
		t.Errorf("unknown-email login: status = %d, want 401", wUnknown.Code)
	}
	if unknownEmailResp.Error != loginFailResp.Error {
		t.Errorf("unknown-email login error = %q, wrong-password login error = %q -- these must match", unknownEmailResp.Error, loginFailResp.Error)
	}
}

func TestRefreshFlow(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	accessToken, refreshCookie, _ := registerAndVerify(t, r, "alice@example.com", "correct-horse-battery-staple")

	// Refresh exchanges the refresh cookie for a new pair.
	var refreshResp struct {
		AccessToken string `json:"access_token"`
	}
	wRefresh := testutil.DoJSONWithCookies(t, r, http.MethodPost, "/api/auth/refresh", nil, "",
		[]*http.Cookie{refreshCookie}, &refreshResp)
	if wRefresh.Code != http.StatusOK {
		t.Fatalf("refresh: status = %d, want 200, body: %s", wRefresh.Code, wRefresh.Body.String())
	}
	if refreshResp.AccessToken == "" {
		t.Error("refresh did not return a new access token")
	}
	// Refresh always sets a fresh cookie -- note this system revokes by
	// account-wide TokenVersion (see auth.Claims.TokenVersion), not per-token
	// single-use invalidation, so a refresh minted in the same second as the
	// one it replaces can legitimately be byte-identical (every claim,
	// including second-granularity IssuedAt, matches) -- that's not a bug to
	// assert against here, just this system's actual revocation model.
	testutil.CookieFrom(t, wRefresh, "rf_refresh")

	// The new access token from refresh must also work.
	wMe2 := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, refreshResp.AccessToken, nil)
	if wMe2.Code != http.StatusOK {
		t.Errorf("/api/me with refreshed access token: status = %d, want 200", wMe2.Code)
	}

	// Refresh with no cookie at all must be rejected.
	wNoCookie := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/refresh", nil, "", nil)
	if wNoCookie.Code != http.StatusUnauthorized {
		t.Errorf("refresh with no cookie: status = %d, want 401", wNoCookie.Code)
	}

	// The access token must NOT work as a refresh token, even smuggled in
	// as a cookie value.
	badCookie := &http.Cookie{Name: "rf_refresh", Value: accessToken}
	wBadRefresh := testutil.DoJSONWithCookies(t, r, http.MethodPost, "/api/auth/refresh", nil, "",
		[]*http.Cookie{badCookie}, nil)
	if wBadRefresh.Code != http.StatusUnauthorized {
		t.Errorf("using an access token as a refresh token: status = %d, want 401", wBadRefresh.Code)
	}
}

func TestResendVerificationDoesNotLeakAccountExistence(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    "carol@example.com",
		"password": "correct-horse-battery-staple",
	}, "", nil)

	var knownResp, unknownResp struct {
		Message string `json:"message"`
	}
	wKnown := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/resend-verification",
		map[string]string{"email": "carol@example.com"}, "", &knownResp)
	wUnknown := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/resend-verification",
		map[string]string{"email": "never-registered@example.com"}, "", &unknownResp)

	if wKnown.Code != http.StatusOK || wUnknown.Code != http.StatusOK {
		t.Fatalf("resend-verification: known=%d unknown=%d, want 200/200", wKnown.Code, wUnknown.Code)
	}
	if knownResp.Message != unknownResp.Message {
		t.Errorf("resend-verification message differs between a real and unknown address: %q vs %q -- this is an enumeration oracle", knownResp.Message, unknownResp.Message)
	}
}

func TestPasswordResetFlow(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	var registerResp struct {
		DevVerificationLink string `json:"dev_verification_link"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    "dave@example.com",
		"password": "original-password-123",
	}, "", &registerResp)
	var verifyResp struct {
		AccessToken string `json:"access_token"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/verify-email",
		map[string]string{"token": tokenFromLink(t, registerResp.DevVerificationLink)}, "", &verifyResp)

	// forgot-password responds identically for a real and a fake address.
	var forgotKnown, forgotUnknown struct {
		Message string `json:"message"`
		DevLink string `json:"dev_link"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/forgot-password",
		map[string]string{"email": "dave@example.com"}, "", &forgotKnown)
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/forgot-password",
		map[string]string{"email": "never-registered@example.com"}, "", &forgotUnknown)
	if forgotKnown.Message != forgotUnknown.Message {
		t.Errorf("forgot-password message differs between a real and unknown address: %q vs %q", forgotKnown.Message, forgotUnknown.Message)
	}
	if forgotKnown.DevLink == "" {
		t.Fatal("forgot-password did not return a dev_link outside production")
	}

	// The old password must still work until the reset actually completes.
	wOldStillWorks := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "dave@example.com", "password": "original-password-123",
	}, "", nil)
	if wOldStillWorks.Code != http.StatusOK {
		t.Errorf("login with old password before reset completes: status = %d, want 200", wOldStillWorks.Code)
	}

	// Complete the reset.
	wReset := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/reset-password", map[string]string{
		"token":        tokenFromLink(t, forgotKnown.DevLink),
		"new_password": "brand-new-password-456",
	}, "", nil)
	if wReset.Code != http.StatusOK {
		t.Fatalf("reset-password: status = %d, want 200, body: %s", wReset.Code, wReset.Body.String())
	}

	// The old password must no longer work; the new one must.
	wOldFails := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "dave@example.com", "password": "original-password-123",
	}, "", nil)
	if wOldFails.Code != http.StatusUnauthorized {
		t.Errorf("login with old password after reset: status = %d, want 401", wOldFails.Code)
	}
	wNewWorks := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "dave@example.com", "password": "brand-new-password-456",
	}, "", nil)
	if wNewWorks.Code != http.StatusOK {
		t.Errorf("login with new password after reset: status = %d, want 200", wNewWorks.Code)
	}

	// The pre-reset session must be revoked (reset signs out everywhere).
	wOldSessionDead := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, verifyResp.AccessToken, nil)
	if wOldSessionDead.Code != http.StatusUnauthorized {
		t.Errorf("pre-reset access token after password reset: status = %d, want 401 (reset must revoke existing sessions)", wOldSessionDead.Code)
	}

	// A re-used or garbage reset token must not work.
	wReusedToken := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/reset-password", map[string]string{
		"token":        tokenFromLink(t, forgotKnown.DevLink),
		"new_password": "yet-another-password-789",
	}, "", nil)
	if wReusedToken.Code != http.StatusBadRequest {
		t.Errorf("re-using a consumed reset token: status = %d, want 400", wReusedToken.Code)
	}
}

func TestMFAEnrollmentAndLoginChallenge(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()

	var registerResp struct {
		DevVerificationLink string `json:"dev_verification_link"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    "erin@example.com",
		"password": "correct-horse-battery-staple",
	}, "", &registerResp)
	var session struct {
		AccessToken string `json:"access_token"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/verify-email",
		map[string]string{"token": tokenFromLink(t, registerResp.DevVerificationLink)}, "", &session)

	// Enroll.
	var enrollResp struct {
		Secret string `json:"secret"`
	}
	wEnroll := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/enroll", nil, session.AccessToken, &enrollResp)
	if wEnroll.Code != http.StatusOK {
		t.Fatalf("mfa/enroll: status = %d, want 200, body: %s", wEnroll.Code, wEnroll.Body.String())
	}
	if enrollResp.Secret == "" {
		t.Fatal("mfa/enroll did not return a secret")
	}

	// A wrong code must not confirm enrollment.
	wConfirmWrong := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/confirm",
		map[string]string{"code": "000000"}, session.AccessToken, nil)
	if wConfirmWrong.Code != http.StatusUnauthorized {
		t.Errorf("mfa/confirm with wrong code: status = %d, want 401", wConfirmWrong.Code)
	}

	// Confirm with a real, freshly-computed code.
	code := testutil.CurrentTOTPCode(t, enrollResp.Secret)
	var confirmResp struct {
		BackupCodes []string `json:"backup_codes"`
	}
	wConfirm := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/confirm",
		map[string]string{"code": code}, session.AccessToken, &confirmResp)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("mfa/confirm: status = %d, want 200, body: %s", wConfirm.Code, wConfirm.Body.String())
	}
	if len(confirmResp.BackupCodes) == 0 {
		t.Fatal("mfa/confirm did not return backup codes")
	}

	// Logging in now returns an MFA challenge instead of a session.
	var loginResp struct {
		MFARequired     bool   `json:"mfa_required"`
		MFAPendingToken string `json:"mfa_pending_token"`
	}
	wLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email":    "erin@example.com",
		"password": "correct-horse-battery-staple",
	}, "", &loginResp)
	if wLogin.Code != http.StatusOK || !loginResp.MFARequired || loginResp.MFAPendingToken == "" {
		t.Fatalf("login with MFA enabled: status=%d mfa_required=%v pending_token_present=%v, want 200/true/non-empty",
			wLogin.Code, loginResp.MFARequired, loginResp.MFAPendingToken != "")
	}

	// A wrong TOTP code must not complete the login.
	wVerifyWrong := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/mfa/verify", map[string]string{
		"mfa_pending_token": loginResp.MFAPendingToken, "code": "000000",
	}, "", nil)
	if wVerifyWrong.Code != http.StatusUnauthorized {
		t.Errorf("mfa/verify with wrong code: status = %d, want 401", wVerifyWrong.Code)
	}

	// A backup code completes the login...
	var backupLoginResp struct {
		AccessToken string `json:"access_token"`
	}
	wBackup := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/mfa/verify", map[string]string{
		"mfa_pending_token": loginResp.MFAPendingToken, "code": confirmResp.BackupCodes[0],
	}, "", &backupLoginResp)
	if wBackup.Code != http.StatusOK || backupLoginResp.AccessToken == "" {
		t.Fatalf("mfa/verify with a valid backup code: status = %d, want 200 with an access token, body: %s", wBackup.Code, wBackup.Body.String())
	}

	// ...but the same backup code cannot be used twice.
	loginResp2 := loginResp
	wLogin2 := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "erin@example.com", "password": "correct-horse-battery-staple",
	}, "", &loginResp2)
	if wLogin2.Code != http.StatusOK {
		t.Fatalf("second login: status = %d, want 200", wLogin2.Code)
	}
	wBackupReused := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/mfa/verify", map[string]string{
		"mfa_pending_token": loginResp2.MFAPendingToken, "code": confirmResp.BackupCodes[0],
	}, "", nil)
	if wBackupReused.Code != http.StatusUnauthorized {
		t.Errorf("re-using a consumed backup code: status = %d, want 401", wBackupReused.Code)
	}
}

func TestProtectedRouteRejectsNoToken(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 with no Authorization header", w.Code)
	}
}

func TestProtectedRouteRejectsGarbageToken(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	w := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, "not-a-real-token", nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 with a garbage bearer token", w.Code)
	}
}

// Split into three focused tests rather than one long one for the same
// reason TestRegisterAndVerifyFlow/TestLoginFlow/TestRefreshFlow are split
// (see their own doc history) -- each testutil.NewRouter() call gets its own
// independent rate limiter instance, so keeping each test's auth-group call
// count well under the 10/minute limit (see routes.go) means splitting by
// scenario, not cramming everything behind one router.

// TestEarlyAccessGateBlocksNewRegistration covers a brand-new, non-owner
// registration attempt while config.EarlyAccessMode is on: no real account
// is created, and the email lands in waitlist_signups instead.
func TestEarlyAccessGateBlocksNewRegistration(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.EnableEarlyAccess(t, "owner-new-reg@example.com")

	var blockedResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email": "hopeful@example.com", "password": "correct-horse-battery-staple",
	}, "", &blockedResp)
	if w.Code != http.StatusForbidden {
		t.Fatalf("register(non-owner) with early access on: status = %d, want 403, body: %s", w.Code, w.Body.String())
	}
	if blockedResp.Code != "early_access_only" {
		t.Errorf("register(non-owner) code = %q, want early_access_only", blockedResp.Code)
	}

	var blockedUser models.User
	if err := database.DB.Where("email = ?", "hopeful@example.com").First(&blockedUser).Error; err == nil {
		t.Error("register(non-owner) with early access on must not create a real account")
	}

	var signup models.WaitlistSignup
	if err := database.DB.Where("email = ?", "hopeful@example.com").First(&signup).Error; err != nil {
		t.Fatalf("expected a waitlist_signups row for the blocked register attempt, got error: %v", err)
	}
	if signup.Source != "register" {
		t.Errorf("waitlist signup source = %q, want register", signup.Source)
	}
	if signup.AttemptCount != 1 {
		t.Errorf("waitlist signup attempt_count = %d, want 1", signup.AttemptCount)
	}
}

// TestEarlyAccessGateBlocksExistingAccountLogin covers a non-owner account
// that already existed before the gate was turned on: it must still be
// blocked at Login (not grandfathered in), and repeated attempts update the
// same waitlist_signups row's attempt_count rather than duplicating it.
func TestEarlyAccessGateBlocksExistingAccountLogin(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	// Created before the gate goes on -- otherwise Register itself would be
	// the thing blocked, not what this test is about.
	registerAndVerify(t, r, "existing-outsider@example.com", "correct-horse-battery-staple")
	testutil.EnableEarlyAccess(t, "owner-existing-login@example.com")

	var blockedResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "existing-outsider@example.com", "password": "correct-horse-battery-staple",
	}, "", &blockedResp)
	if w.Code != http.StatusForbidden {
		t.Fatalf("login(existing non-owner) with early access on: status = %d, want 403, body: %s", w.Code, w.Body.String())
	}
	if blockedResp.Code != "early_access_only" {
		t.Errorf("login(existing non-owner) code = %q, want early_access_only", blockedResp.Code)
	}

	var signup models.WaitlistSignup
	if err := database.DB.Where("email = ?", "existing-outsider@example.com").First(&signup).Error; err != nil {
		t.Fatalf("expected a waitlist_signups row for the blocked login attempt, got error: %v", err)
	}
	if signup.Source != "login" {
		t.Errorf("waitlist signup source = %q, want login", signup.Source)
	}

	// A second blocked attempt updates the existing row rather than erroring
	// or creating a duplicate.
	testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "existing-outsider@example.com", "password": "correct-horse-battery-staple",
	}, "", nil)
	var afterSecondAttempt models.WaitlistSignup
	if err := database.DB.Where("email = ?", "existing-outsider@example.com").First(&afterSecondAttempt).Error; err != nil {
		t.Fatalf("waitlist signup lookup after second attempt: %v", err)
	}
	if afterSecondAttempt.AttemptCount != 2 {
		t.Errorf("attempt_count after 2 blocked attempts = %d, want 2", afterSecondAttempt.AttemptCount)
	}
}

// TestEarlyAccessGateAllowsOwnerAndAdmin covers the two identities the gate
// exists to let through: the configured owner email, and any admin --
// admin setup happens before the gate goes on for the same reason as in
// TestEarlyAccessGateBlocksExistingAccountLogin.
func TestEarlyAccessGateAllowsOwnerAndAdmin(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	adminTokenFor(t, r, "admin-early-access@example.com")
	testutil.EnableEarlyAccess(t, "owner-allow@example.com")

	// The owner registers and verifies normally -- the gate must not block
	// the one address it exists to let through.
	registerAndVerify(t, r, "owner-allow@example.com", "correct-horse-battery-staple")

	wOwnerLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "owner-allow@example.com", "password": "correct-horse-battery-staple",
	}, "", nil)
	if wOwnerLogin.Code != http.StatusOK {
		t.Errorf("owner login with early access on: status = %d, want 200, body: %s", wOwnerLogin.Code, wOwnerLogin.Body.String())
	}

	// An admin (any admin, not just the owner email) also gets through the
	// gate -- proceeding to the normal MFA challenge (adminTokenFor already
	// enrolled MFA on this account) rather than being blocked at 403.
	var adminLoginResp struct {
		Code string `json:"code"`
	}
	wAdminLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "admin-early-access@example.com", "password": "correct-horse-battery-staple",
	}, "", &adminLoginResp)
	if wAdminLogin.Code != http.StatusOK {
		t.Errorf("admin login with early access on: status = %d, want 200 (proceeding to MFA challenge), body: %s",
			wAdminLogin.Code, wAdminLogin.Body.String())
	}
	if adminLoginResp.Code == "early_access_only" {
		t.Error("admin login with early access on was blocked by the gate -- admins must always pass")
	}
}

// TestRefreshTokenReuseRevokesEveryToken is the W6-01 regression test: a
// refresh token used a SECOND time, after a newer one has already rotated
// it, must be treated as a reuse/theft signal -- rejecting the replay
// AND revoking every other outstanding token for the account (including
// the legitimately newer one), since the server can't tell which holder
// is the attacker. See auth.Claims.RefreshJTI and handlers.Refresh's own
// doc comments for the full reasoning.
func TestRefreshTokenReuseRevokesEveryToken(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	_, refreshCookie1, _ := registerAndVerify(t, r, "reuse-detect@example.com", "correct-horse-battery-staple")

	// First refresh: legitimate, rotates refreshCookie1 -> refreshCookie2.
	var refresh1Resp struct {
		AccessToken string `json:"access_token"`
	}
	w1 := testutil.DoJSONWithCookies(t, r, http.MethodPost, "/api/auth/refresh", nil, "",
		[]*http.Cookie{refreshCookie1}, &refresh1Resp)
	if w1.Code != http.StatusOK {
		t.Fatalf("first refresh (legitimate): status = %d, want 200, body: %s", w1.Code, w1.Body.String())
	}
	refreshCookie2 := testutil.CookieFrom(t, w1, "rf_refresh")

	// Second refresh with the SAME, now-superseded refreshCookie1 --
	// simulates a stolen/replayed token. Must be rejected specifically as
	// reuse, not just an ordinary auth failure.
	var reuseResp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	wReuse := testutil.DoJSONWithCookies(t, r, http.MethodPost, "/api/auth/refresh", nil, "",
		[]*http.Cookie{refreshCookie1}, &reuseResp)
	if wReuse.Code != http.StatusUnauthorized {
		t.Fatalf("refreshing with an already-superseded token: status = %d, want 401, body: %s", wReuse.Code, wReuse.Body.String())
	}
	if reuseResp.Code != "refresh_reuse_detected" {
		t.Errorf(`reuse response code = %q, want "refresh_reuse_detected"`, reuseResp.Code)
	}

	// The NEWER, legitimately-issued refreshCookie2 must ALSO now be dead
	// -- reuse detection revokes the whole account's token version, not
	// just the specific replayed token, precisely because the server
	// cannot tell which of the two callers was the legitimate one.
	wNewerNowDead := testutil.DoJSONWithCookies(t, r, http.MethodPost, "/api/auth/refresh", nil, "",
		[]*http.Cookie{refreshCookie2}, nil)
	if wNewerNowDead.Code != http.StatusUnauthorized {
		t.Errorf("the newer, legitimately-rotated refresh token should also be revoked after reuse was detected on the older one: status = %d, want 401", wNewerNowDead.Code)
	}
}

// TestNormalRefreshChainDoesNotFalselyTriggerReuseDetection is the negative
// case: a legitimate client that refreshes several times in a row, always
// using the MOST RECENTLY issued cookie (never an old one), must never be
// flagged as reuse.
func TestNormalRefreshChainDoesNotFalselyTriggerReuseDetection(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	_, cookie, _ := registerAndVerify(t, r, "normal-chain@example.com", "correct-horse-battery-staple")

	for i := 1; i <= 3; i++ {
		w := testutil.DoJSONWithCookies(t, r, http.MethodPost, "/api/auth/refresh", nil, "", []*http.Cookie{cookie}, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("refresh #%d in a normal chain: status = %d, want 200, body: %s", i, w.Code, w.Body.String())
		}
		cookie = testutil.CookieFrom(t, w, "rf_refresh")
	}
}
