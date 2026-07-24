package integration

import (
	"net/http"
	"testing"

	"ruleforge/test/testutil"
)

func TestRegisterLoginRefreshFlow(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	// Register.
	var registerResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		User         struct {
			ID    string `json:"id"`
			Email string `json:"email"`
			Role  string `json:"role"`
		} `json:"user"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":     "alice@example.com",
		"password":  "correct-horse-battery-staple",
		"full_name": "Alice Example",
	}, "", &registerResp)

	if w.Code != http.StatusCreated {
		t.Fatalf("register: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
	if registerResp.User.Email != "alice@example.com" {
		t.Errorf("register: email = %q, want alice@example.com", registerResp.User.Email)
	}
	if registerResp.User.Role != "user" {
		t.Errorf("register: role = %q, want the default 'user' role, not something a client could influence", registerResp.User.Role)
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

	// The freshly-issued access token must work against a protected route.
	var meResp struct {
		UserID string `json:"user_id"`
	}
	wMe := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, registerResp.AccessToken, &meResp)
	if wMe.Code != http.StatusOK {
		t.Fatalf("/api/me with fresh access token: status = %d, want 200", wMe.Code)
	}
	if meResp.UserID != registerResp.User.ID {
		t.Errorf("/api/me user_id = %q, want %q", meResp.UserID, registerResp.User.ID)
	}

	// Login with the correct password succeeds...
	var loginResp struct {
		AccessToken string `json:"access_token"`
	}
	wLogin := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/login", map[string]string{
		"email":    "alice@example.com",
		"password": "correct-horse-battery-staple",
	}, "", &loginResp)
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

	// Refresh exchanges the refresh token for a new pair.
	var refreshResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	wRefresh := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/refresh", map[string]string{
		"refresh_token": registerResp.RefreshToken,
	}, "", &refreshResp)
	if wRefresh.Code != http.StatusOK {
		t.Fatalf("refresh: status = %d, want 200, body: %s", wRefresh.Code, wRefresh.Body.String())
	}
	if refreshResp.AccessToken == "" {
		t.Error("refresh did not return a new access token")
	}

	// The new access token from refresh must also work.
	wMe2 := testutil.DoJSON(t, r, http.MethodGet, "/api/me", nil, refreshResp.AccessToken, nil)
	if wMe2.Code != http.StatusOK {
		t.Errorf("/api/me with refreshed access token: status = %d, want 200", wMe2.Code)
	}

	// The ORIGINAL access token must NOT work as a refresh token.
	wBadRefresh := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/refresh", map[string]string{
		"refresh_token": registerResp.AccessToken,
	}, "", nil)
	if wBadRefresh.Code != http.StatusUnauthorized {
		t.Errorf("using an access token as a refresh token: status = %d, want 401", wBadRefresh.Code)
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
