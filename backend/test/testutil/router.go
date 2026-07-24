package testutil

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ruleforge/internal/api"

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
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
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

// RegisterAndLogin creates a fresh user via the real /api/auth/register
// endpoint and returns their access token and user ID as a string. Fails
// the test immediately on any unexpected response.
func RegisterAndLogin(t *testing.T, r *gin.Engine, email, password string) (accessToken string, userID string) {
	t.Helper()

	var resp struct {
		AccessToken string `json:"access_token"`
		User        struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	w := DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email":    email,
		"password": password,
	}, "", &resp)

	if w.Code != http.StatusCreated {
		t.Fatalf("register: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
	if resp.AccessToken == "" || resp.User.ID == "" {
		t.Fatalf("register: expected an access token and user id in the response, got: %s", w.Body.String())
	}

	return resp.AccessToken, resp.User.ID
}
