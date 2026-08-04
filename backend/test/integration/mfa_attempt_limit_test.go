package integration

import (
	"net/http"
	"testing"

	"flowtrade/test/testutil"
)

// VerifyMFALogin's failed-attempt counter (handlers.mfaAttemptsExceeded/
// recordFailedMFAAttempt) moved from an in-memory map to the shared
// Postgres-backed counter in internal/ratelimit. This covers the actual
// lockout behavior end to end, which previously had no dedicated test.

func TestMFAVerifyLocksOutAfterRepeatedWrongCodes(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "mfa-lockout@example.com", "correct-horse-battery-staple")

	var enrollResp struct {
		Secret string `json:"secret"`
	}
	wEnroll := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/enroll", nil, token, &enrollResp)
	if wEnroll.Code != http.StatusOK {
		t.Fatalf("mfa/enroll: status = %d, want 200, body: %s", wEnroll.Code, wEnroll.Body.String())
	}
	wConfirm := testutil.DoJSON(t, r, http.MethodPost, "/api/user/mfa/confirm",
		map[string]string{"code": testutil.CurrentTOTPCode(t, enrollResp.Secret)}, token, nil)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("mfa/confirm: status = %d, want 200, body: %s", wConfirm.Code, wConfirm.Body.String())
	}

	var loginResp struct {
		MFARequired     bool   `json:"mfa_required"`
		MFAPendingToken string `json:"mfa_pending_token"`
	}
	wLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email": "mfa-lockout@example.com", "password": "correct-horse-battery-staple",
	}, "", &loginResp)
	if wLogin.Code != http.StatusOK || !loginResp.MFARequired || loginResp.MFAPendingToken == "" {
		t.Fatalf("login with MFA enabled: status=%d mfa_required=%v pending_token_present=%v, want 200/true/non-empty, body: %s",
			wLogin.Code, loginResp.MFARequired, loginResp.MFAPendingToken != "", wLogin.Body.String())
	}

	// maxMFAAttempts is 5 -- the first 5 wrong codes are each refused for
	// being wrong (401), not for being over the limit.
	for i := 1; i <= 5; i++ {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/mfa/verify", map[string]string{
			"mfa_pending_token": loginResp.MFAPendingToken, "code": "000000",
		}, "", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong-code attempt %d: status = %d, want 401", i, w.Code)
		}
	}

	// The 6th attempt is refused outright -- even with the eventually-correct
	// code below proving the account itself was never actually a match for
	// "000000", the point is that this attempt never even reaches that
	// check.
	code := testutil.CurrentTOTPCode(t, enrollResp.Secret)
	wLockedOut := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/mfa/verify", map[string]string{
		"mfa_pending_token": loginResp.MFAPendingToken, "code": code,
	}, "", nil)
	if wLockedOut.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt (with a valid code, but over the limit): status = %d, want 429, body: %s",
			wLockedOut.Code, wLockedOut.Body.String())
	}
}
