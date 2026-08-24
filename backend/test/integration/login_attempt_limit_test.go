package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"
)

// Login's failed-attempt counter (handlers.loginAttemptsExceeded/
// recordFailedLoginAttempt) is the per-ACCOUNT sibling of
// mfa_attempt_limit_test.go's coverage for the MFA step -- see W6-03/FT-06's
// own reasoning: the per-IP "auth" bucket (10/minute, shared across
// register+login+refresh) never bounds a distributed attempt against one
// targeted email from many source IPs, only a single IP hammering many
// (or one) accounts.

func TestLoginLocksOutAfterRepeatedWrongPasswords(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	// RegisterAndLogin spends 2 of the per-IP "auth" bucket's 10/minute
	// budget (register + verify-email) without ever calling
	// POST /api/auth/login -- see that helper's own doc comment. The 6
	// login attempts below stay comfortably inside what's left.
	testutil.RegisterAndLogin(t, r, "login-lockout@example.com", "correct-horse-battery-staple")

	// maxLoginAttempts is 5 -- the first 5 wrong-password attempts are each
	// refused for being wrong (401), not for being over the limit.
	for i := 1; i <= 5; i++ {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
			"email": "login-lockout@example.com", "password": "definitely-the-wrong-password",
		}, "", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong-password attempt %d: status = %d, want 401, body: %s", i, w.Code, w.Body.String())
		}
	}

	// The 6th attempt is refused outright for being over the limit -- even
	// with the CORRECT password below, proving this attempt never even
	// reached the password check.
	wLockedOut := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "login-lockout@example.com", "password": "correct-horse-battery-staple",
	}, "", nil)
	if wLockedOut.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt (with the CORRECT password, but over the limit): status = %d, want 429, body: %s",
			wLockedOut.Code, wLockedOut.Body.String())
	}
}

// TestLoginSucceedsNormallyWithFewFailedAttempts is the companion negative
// case: a couple of typos followed by the right password must still work
// -- this limiter exists to stop sustained guessing, not to punish a
// legitimate user who fumbled their own password once or twice.
func TestLoginSucceedsNormallyWithFewFailedAttempts(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.RegisterAndLogin(t, r, "login-typo@example.com", "correct-horse-battery-staple")

	for i := 1; i <= 2; i++ {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
			"email": "login-typo@example.com", "password": "wrong-on-purpose",
		}, "", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong-password attempt %d: status = %d, want 401, body: %s", i, w.Code, w.Body.String())
		}
	}

	var loginResp struct {
		AccessToken string `json:"access_token"`
	}
	wOK := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "login-typo@example.com", "password": "correct-horse-battery-staple",
	}, "", &loginResp)
	if wOK.Code != http.StatusOK {
		t.Fatalf("correct password after 2 typos: status = %d, want 200, body: %s", wOK.Code, wOK.Body.String())
	}
	if loginResp.AccessToken == "" {
		t.Fatal("correct password after 2 typos: expected an access token in the response")
	}
}
