package unit

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"flowtrade/internal/api/middleware"
	"flowtrade/internal/config"

	"github.com/gin-gonic/gin"
)

func withCORSOrigins(t *testing.T, origins string) {
	t.Helper()
	prev := config.AppConfig.CORSAllowedOrigins
	config.AppConfig.CORSAllowedOrigins = origins
	t.Cleanup(func() { config.AppConfig.CORSAllowedOrigins = prev })
}

func corsRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.CORS())
	r.GET("/thing", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return r
}

func TestCORSAllowsAConfiguredOrigin(t *testing.T) {
	withCORSOrigins(t, "https://app.flowtrade.example,http://localhost:8080")
	r := corsRouter()

	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://app.flowtrade.example")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.flowtrade.example" {
		t.Errorf("Access-Control-Allow-Origin = %q, want the requesting origin echoed back", got)
	}
}

func TestCORSDoesNotAllowAnUnlistedOrigin(t *testing.T) {
	withCORSOrigins(t, "https://app.flowtrade.example")
	r := corsRouter()

	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want empty for an unlisted origin", got)
	}
	// The request should still be served (this is a same-origin-style
	// server-to-server call, or a browser request that will itself be
	// blocked client-side by the missing header) -- CORS headers are an
	// allow-list for browsers to enforce, not a substitute for
	// authentication.
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (CORS header absence is enforced by the browser, not this middleware)", w.Code)
	}
}

func TestCORSNeverUsesAWildcard(t *testing.T) {
	withCORSOrigins(t, "https://app.flowtrade.example")
	r := corsRouter()

	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if got := w.Header().Get("Access-Control-Allow-Origin"); got == "*" {
		t.Error("CORS middleware must never emit a wildcard Access-Control-Allow-Origin")
	}
}

func TestCORSHandlesPreflightRequests(t *testing.T) {
	withCORSOrigins(t, "https://app.flowtrade.example")
	r := corsRouter()

	req := httptest.NewRequest(http.MethodOptions, "/thing", nil)
	req.Header.Set("Origin", "https://app.flowtrade.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Errorf("preflight status = %d, want 204", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.flowtrade.example" {
		t.Errorf("preflight Access-Control-Allow-Origin = %q, want the requesting origin", got)
	}
}
