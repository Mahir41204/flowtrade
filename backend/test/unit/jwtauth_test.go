package unit

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"flowtrade/internal/api/middleware"
	"flowtrade/internal/auth"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func authRouter(extra ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers := append([]gin.HandlerFunc{middleware.JWTAuth()}, extra...)
	handlers = append(handlers, func(c *gin.Context) {
		userID, _ := c.Get("user_id")
		c.JSON(http.StatusOK, gin.H{"user_id": userID})
	})
	r.GET("/protected", handlers...)
	return r
}

func TestJWTAuthRejectsMissingHeader(t *testing.T) {
	setTestJWTSecret(t)
	r := authRouter()

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for a missing Authorization header", w.Code)
	}
}

func TestJWTAuthRejectsMalformedHeader(t *testing.T) {
	setTestJWTSecret(t)
	r := authRouter()

	for _, header := range []string{"NotBearer sometoken", "Bearer", "Bearer a b"} {
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Errorf("header %q: status = %d, want 401", header, w.Code)
		}
	}
}

func TestJWTAuthAcceptsValidAccessToken(t *testing.T) {
	setTestJWTSecret(t)
	r := authRouter()
	userID := uuid.New()

	access, _, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a valid access token, body: %s", w.Code, w.Body.String())
	}
}

func TestJWTAuthRejectsRefreshTokenAsBearer(t *testing.T) {
	setTestJWTSecret(t)
	r := authRouter()
	userID := uuid.New()

	_, refresh, _, err := auth.GenerateTokens(userID, "user", nil, 0)
	if err != nil {
		t.Fatalf("GenerateTokens returned an error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+refresh)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 -- a refresh token must not grant API access", w.Code)
	}
}

func TestRequireRoleAllowsMatchingRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/admin-only", func(c *gin.Context) {
		c.Set("role", "admin")
		c.Next()
	}, middleware.RequireRole("admin"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	req := httptest.NewRequest(http.MethodGet, "/admin-only", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for a matching role", w.Code)
	}
}

func TestRequireRoleBlocksMismatchedRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/admin-only", func(c *gin.Context) {
		c.Set("role", "user")
		c.Next()
	}, middleware.RequireRole("admin"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	req := httptest.NewRequest(http.MethodGet, "/admin-only", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 for a non-admin role", w.Code)
	}
}

func TestRequireRoleBlocksMissingRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/admin-only", middleware.RequireRole("admin"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	req := httptest.NewRequest(http.MethodGet, "/admin-only", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 when no role is set in context at all", w.Code)
	}
}
