package testutil

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"flowtrade/internal/api"

	"github.com/gin-gonic/gin"
)

// NewRouter builds the real application router (the same api.SetupRoutes
// used in cmd/api/main.go), so these tests exercise actual routing,
// middleware, and handler wiring -- not a reimplementation of it.
func NewRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api.SetupRoutes(r)
	return r
}

// DoJSON performs an HTTP request with an optional JSON body and optional
// bearer token, and decodes the JSON response body into `out` (pass nil to
// skip decoding). Returns the recorder so callers can also assert on the
// status code and raw headers.
func DoJSON(t *testing.T, r *gin.Engine, method, path string, body any, bearer string, out any) *httptest.ResponseRecorder {
	t.Helper()
	return DoJSONWithCookies(t, r, method, path, body, bearer, nil, out)
}

// DoJSONWithCookies is DoJSON plus request cookies -- for exercising
// /api/auth/refresh and /api/auth/logout, which read the refresh token from
// an httpOnly cookie rather than the request body (see
// handlers.setRefreshCookie). Extract the cookie to send from a prior
// response with CookieFrom.
func DoJSONWithCookies(t *testing.T, r *gin.Engine, method, path string, body any, bearer string, cookies []*http.Cookie, out any) *httptest.ResponseRecorder {
	t.Helper()

	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("failed to marshal request body: %v", err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}

	req := httptest.NewRequest(method, path, reader)
	// httptest.NewRequest never sets RemoteAddr, so every request in the
	// whole test binary would otherwise share one fixed fake client IP.
	// That didn't matter for middleware.RateLimit while it was in-memory --
	// each testutil.NewRouter() call built a fresh, private counter -- but
	// now that it's backed by a real Postgres table (internal/ratelimit),
	// shared for the process's whole lifetime the same way it is in
	// production, every test function in the package would accumulate
	// against the SAME "auth|<fake ip>" bucket and starve each other out
	// with 429s. Give each test its own stable fake IP instead, matching
	// what a real deployment actually has: distinct clients don't share a
	// rate-limit bucket, but repeated calls within one test still do (so a
	// test intentionally exercising the limit itself still can).
	req.RemoteAddr = fakeClientIP(t) + ":12345"
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, ck := range cookies {
		req.AddCookie(ck)
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if out != nil && w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("failed to unmarshal response body: %v\nbody: %s", err, w.Body.String())
		}
	}

	return w
}

// fakeClientIP derives a stable, deterministic fake IPv4 address from the
// running test's name -- see DoJSONWithCookies for why this exists. Two
// calls with the same t.Name() (i.e. within the same test) always agree, so
// a test that seeds several users/actors of its own still shares one
// consistent identity for them, exactly as one real client would.
func fakeClientIP(t *testing.T) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(t.Name()))
	sum := h.Sum32()
	// 10.0.0.0/8 -- private range, unambiguously not a real internet client.
	return fmt.Sprintf("10.%d.%d.%d", byte(sum>>16), byte(sum>>8), byte(sum))
}

// CookieFrom finds a named cookie in a response recorder's Set-Cookie
// headers, e.g. the rf_refresh cookie set by login/register/refresh. Fails
// the test if the cookie isn't present -- every call site expects it to be.
func CookieFrom(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, ck := range w.Result().Cookies() {
		if ck.Name == name {
			return ck
		}
	}
	t.Fatalf("response has no %q cookie (Set-Cookie headers: %v)", name, w.Result().Header["Set-Cookie"])
	return nil
}

// RegisterAndLogin creates a fresh user via the real /api/auth/register
// endpoint, completes email verification (login is hard-gated on it -- see
// handlers.AuthHandler.Login) and phone verification (trading is hard-gated
// on it -- see handlers.phoneNotVerified), and returns their access token
// and user ID. Fails the test immediately on any unexpected response.
//
// Every caller of this gets a fully-onboarded user by default, the same
// reasoning as verifying email here rather than leaving every other test
// to do it: a test isn't usually ABOUT the phone-verification gate itself
// (TestManualTradeRequiresVerifiedPhone and its siblings are), it just
// needs a user who can place trades. Register a second user manually via
// DoJSON directly if a test specifically wants an unverified one.
//
// Register itself no longer returns a session (see handlers.AuthHandler.
// Register) -- it hands back a dev_verification_link instead, the same
// escape hatch a real deployment without SMTP configured would fall back
// to (see handlers.devLinkForResponse). Verifying that link is what
// actually issues the session used here.
func RegisterAndLogin(t *testing.T, r *gin.Engine, email, password string) (accessToken string, userID string) {
	t.Helper()

	var registerResp struct {
		DevVerificationLink string `json:"dev_verification_link"`
	}
	wRegister := DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    email,
		"password": password,
		"phone":    "9876543210",
	}, "", &registerResp)
	if wRegister.Code != http.StatusCreated {
		t.Fatalf("register: status = %d, want 201, body: %s", wRegister.Code, wRegister.Body.String())
	}
	if registerResp.DevVerificationLink == "" {
		t.Fatalf("register: expected a dev_verification_link in the response, got: %s", wRegister.Body.String())
	}
	u, err := url.Parse(registerResp.DevVerificationLink)
	if err != nil {
		t.Fatalf("failed to parse dev_verification_link %q: %v", registerResp.DevVerificationLink, err)
	}
	token := u.Query().Get("token")
	if token == "" {
		t.Fatalf("dev_verification_link %q has no token query param", registerResp.DevVerificationLink)
	}

	var verifyResp struct {
		AccessToken string `json:"access_token"`
		User        struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	wVerify := DoJSON(t, r, http.MethodPost, "/api/auth/verify-email", map[string]string{"token": token}, "", &verifyResp)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify-email: status = %d, want 200, body: %s", wVerify.Code, wVerify.Body.String())
	}
	if verifyResp.AccessToken == "" || verifyResp.User.ID == "" {
		t.Fatalf("verify-email: expected an access token and user id in the response, got: %s", wVerify.Body.String())
	}

	wVerifyPhone := DoJSON(t, r, http.MethodPost, "/api/user/phone/verify", nil, verifyResp.AccessToken, nil)
	if wVerifyPhone.Code != http.StatusOK {
		t.Fatalf("verify-phone: status = %d, want 200, body: %s", wVerifyPhone.Code, wVerifyPhone.Body.String())
	}

	return verifyResp.AccessToken, verifyResp.User.ID
}

// DepositPaper adds virtual cash to a caller's own paper portfolio via
// POST /api/portfolios/paper/deposit -- the funding path a real user goes
// through, now that registration seeds starter portfolios at Cash: 0 rather
// than a fabricated demo balance (see handlers.AuthHandler.Register and
// ledger.Deposit's own doc comment for why). Tests that need a funded paper
// account call this after RegisterAndLogin instead of assuming any starting
// balance.
func DepositPaper(t *testing.T, r *gin.Engine, token string, amount float64) {
	t.Helper()
	w := DoJSON(t, r, http.MethodPost, "/api/portfolios/paper/deposit", map[string]any{"amount": amount}, token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("deposit paper funds: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
}
