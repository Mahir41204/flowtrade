package integration

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"flowtrade/internal/api/middleware"
	"flowtrade/test/testutil"

	"github.com/gin-gonic/gin"
)

// middleware.RateLimit moved from an in-memory map+mutex to a
// Postgres-backed shared counter (internal/ratelimit) so every replica of
// this process shares one count instead of enforcing its own independent
// window -- see ratelimit's package doc. That's why these tests, previously
// pure unit tests, now need a real database.

func newRateLimitTestRouter(mw gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(mw)
	r.GET("/thing", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return r
}

func doRequestFrom(r *gin.Engine, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/thing", nil)
	req.RemoteAddr = ip + ":12345"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRateLimitAllowsUpToTheLimit(t *testing.T) {
	testutil.RequireDB(t)
	r := newRateLimitTestRouter(middleware.RateLimit("rl-allow", 3, time.Minute))

	for i := 1; i <= 3; i++ {
		w := doRequestFrom(r, "203.0.113.1")
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200 (limit not yet reached)", i, w.Code)
		}
	}
}

func TestRateLimitBlocksOverTheLimit(t *testing.T) {
	testutil.RequireDB(t)
	r := newRateLimitTestRouter(middleware.RateLimit("rl-block", 3, time.Minute))

	for i := 1; i <= 3; i++ {
		doRequestFrom(r, "203.0.113.2")
	}
	w := doRequestFrom(r, "203.0.113.2")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("4th request: status = %d, want 429", w.Code)
	}
}

func TestRateLimitTracksIPsIndependently(t *testing.T) {
	testutil.RequireDB(t)
	r := newRateLimitTestRouter(middleware.RateLimit("rl-per-ip", 1, time.Minute))

	w1 := doRequestFrom(r, "203.0.113.10")
	if w1.Code != http.StatusOK {
		t.Fatalf("first IP's first request: status = %d, want 200", w1.Code)
	}
	// Same IP again should now be blocked...
	w2 := doRequestFrom(r, "203.0.113.10")
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("first IP's second request: status = %d, want 429", w2.Code)
	}
	// ...but a different IP must not be affected by the first IP's usage.
	w3 := doRequestFrom(r, "203.0.113.11")
	if w3.Code != http.StatusOK {
		t.Fatalf("second IP's first request: status = %d, want 200 (must not share the first IP's bucket)", w3.Code)
	}
}

func TestRateLimitResetsAfterTheWindowElapses(t *testing.T) {
	testutil.RequireDB(t)
	r := newRateLimitTestRouter(middleware.RateLimit("rl-window-reset", 1, 50*time.Millisecond))

	w1 := doRequestFrom(r, "203.0.113.20")
	if w1.Code != http.StatusOK {
		t.Fatalf("first request: status = %d, want 200", w1.Code)
	}
	w2 := doRequestFrom(r, "203.0.113.20")
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request (same window): status = %d, want 429", w2.Code)
	}

	time.Sleep(75 * time.Millisecond)

	w3 := doRequestFrom(r, "203.0.113.20")
	if w3.Code != http.StatusOK {
		t.Fatalf("request after window reset: status = %d, want 200", w3.Code)
	}
}

func TestRateLimitTwoRoutesWithSameLimitDoNotShareABucket(t *testing.T) {
	testutil.RequireDB(t)
	// Same limit/window, different names -- previously isolated for free by
	// each middleware.RateLimit call owning its own private map; now that
	// isolation depends on the name namespacing the shared table correctly.
	rA := newRateLimitTestRouter(middleware.RateLimit("rl-route-a", 1, time.Minute))
	rB := newRateLimitTestRouter(middleware.RateLimit("rl-route-b", 1, time.Minute))

	wA := doRequestFrom(rA, "203.0.113.30")
	if wA.Code != http.StatusOK {
		t.Fatalf("route A's first request: status = %d, want 200", wA.Code)
	}
	wB := doRequestFrom(rB, "203.0.113.30")
	if wB.Code != http.StatusOK {
		t.Fatalf("route B's first request (same IP, different route): status = %d, want 200 -- routes must not share a bucket", wB.Code)
	}
}
