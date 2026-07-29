package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ruleforge/test/testutil"
)

// TestMetricsIsUnauthenticatedAndPrometheusFormatted is the regression test
// for handlers.Metrics staying reachable without a bearer token (Prometheus
// scrape configs don't carry this app's JWTs) and staying in the text
// exposition format scrapers actually parse.
func TestMetricsIsUnauthenticatedAndPrometheusFormatted(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain prefix", ct)
	}

	body := w.Body.String()
	for _, want := range []string{
		"ruleforge_uptime_seconds",
		"ruleforge_goroutines",
		"ruleforge_db_open_connections",
		"ruleforge_orders_pending",
		"ruleforge_orders_rejected_24h",
		"ruleforge_market_open",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing metric %q, body: %s", want, body)
		}
	}
}
