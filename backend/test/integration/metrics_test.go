package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"flowtrade/internal/config"
	"flowtrade/test/testutil"
)

// withMetricsToken sets config.AppConfig.MetricsToken for the duration of a
// test and restores the previous value on cleanup -- same pattern as
// testutil's other config-mutating helpers (see EnableEarlyAccess).
func withMetricsToken(t *testing.T, token string) {
	t.Helper()
	prev := config.AppConfig.MetricsToken
	config.AppConfig.MetricsToken = token
	t.Cleanup(func() { config.AppConfig.MetricsToken = prev })
}

// TestMetricsRequiresBearerToken is the regression test for handlers.Metrics
// staying gated: no MetricsToken configured, no Authorization header, and
// the wrong token must all fail closed with 404 (not 401/403 -- an
// unauthenticated prober shouldn't learn the route exists at all).
func TestMetricsRequiresBearerToken(t *testing.T) {
	testutil.RequireDB(t)

	t.Run("no token configured", func(t *testing.T) {
		withMetricsToken(t, "")
		r := testutil.NewRouter()

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Fatalf("GET /metrics with no MetricsToken configured: status = %d, want 404", w.Code)
		}
	})

	t.Run("no Authorization header", func(t *testing.T) {
		withMetricsToken(t, "the-real-token")
		r := testutil.NewRouter()

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Fatalf("GET /metrics with no Authorization header: status = %d, want 404", w.Code)
		}
	})

	t.Run("wrong token", func(t *testing.T) {
		withMetricsToken(t, "the-real-token")
		r := testutil.NewRouter()

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Authorization", "Bearer wrong-token")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Fatalf("GET /metrics with wrong token: status = %d, want 404", w.Code)
		}
	})
}

// TestMetricsWithValidTokenIsPrometheusFormatted confirms the happy path
// still works and stays in the text exposition format scrapers parse.
func TestMetricsWithValidTokenIsPrometheusFormatted(t *testing.T) {
	testutil.RequireDB(t)
	withMetricsToken(t, "the-real-token")
	r := testutil.NewRouter()

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer the-real-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics with valid token: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain prefix", ct)
	}

	body := w.Body.String()
	for _, want := range []string{
		"flowtrade_uptime_seconds",
		"flowtrade_goroutines",
		"flowtrade_db_open_connections",
		"flowtrade_orders_pending",
		"flowtrade_orders_rejected_24h",
		"flowtrade_market_open",
		"flowtrade_market_data_freshest_bar_age_seconds",
		"flowtrade_engine_simulation_last_tick_duration_seconds",
		"flowtrade_engine_live_last_tick_duration_seconds",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing metric %q, body: %s", want, body)
		}
	}
}
