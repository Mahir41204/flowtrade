package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"flowtrade/internal/billing/razorpay"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// withRazorpayConfigured mirrors withPersonaConfigured -- saves/restores
// the package-level razorpay.Svc for the duration of one test.
func withRazorpayConfigured(t *testing.T, cfg razorpay.Config, baseURL string) {
	t.Helper()
	prev := razorpay.Svc
	var opts []razorpay.Option
	if baseURL != "" {
		opts = append(opts, razorpay.WithBaseURL(baseURL))
	}
	razorpay.Svc = razorpay.New(cfg, opts...)
	t.Cleanup(func() { razorpay.Svc = prev })
}

// fakeRazorpayServer stands in for Razorpay's real /subscriptions endpoint,
// always succeeding with the given subscription fields -- the actual
// request/response shape is already covered by internal/billing/razorpay's
// own unit tests; this only needs to be good enough for the HTTP-route-
// wiring tests in this file.
func fakeRazorpayServer(t *testing.T, subscriptionID, status, shortURL string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": subscriptionID, "status": status, "short_url": shortURL,
		})
	}))
}

// TestBillingGateOpensWhenFlagEnabled mirrors every other Phase 2 gate test
// in this package: a plain customer is blocked by default, an admin can
// always reach it (past the gate, though still 503 since razorpay.Svc is
// unconfigured -- the default in every real environment today), and
// flipping featureflags.FlagPaidTrial through the real HTTP API opens the
// subscribe endpoint to that same customer.
func TestBillingGateOpensWhenFlagEnabled(t *testing.T) {
	testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagPaidTrial, "paid trial"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() {
		adminToken, _ := adminTokenForScope(t, r, "billing-cleanup-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
		testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagPaidTrial,
			map[string]bool{"enabled": false}, adminToken, nil)
	})

	customerToken, _ := testutil.RegisterAndLogin(t, r, "billing-customer-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	wBlocked := testutil.DoJSON(t, r, http.MethodPost, "/api/user/billing/subscribe", nil, customerToken, nil)
	if wBlocked.Code != http.StatusForbidden {
		t.Errorf("customer subscribe before flag enabled: status = %d, want 403", wBlocked.Code)
	}

	adminToken, _ := adminTokenForScope(t, r, "billing-admin-"+uuid.NewString()[:8]+"@example.com", "platform_admin")
	wAdmin := testutil.DoJSON(t, r, http.MethodPost, "/api/user/billing/subscribe", nil, adminToken, nil)
	if wAdmin.Code != http.StatusServiceUnavailable {
		t.Errorf("admin subscribe (unconfigured vendor): status = %d, want 503, body: %s", wAdmin.Code, wAdmin.Body.String())
	}

	wEnable := testutil.DoJSON(t, r, http.MethodPatch, "/api/admin/feature-flags/"+featureflags.FlagPaidTrial,
		map[string]bool{"enabled": true}, adminToken, nil)
	if wEnable.Code != http.StatusOK {
		t.Fatalf("enable flag: status = %d, want 200, body: %s", wEnable.Code, wEnable.Body.String())
	}

	wCustomerAfter := testutil.DoJSON(t, r, http.MethodPost, "/api/user/billing/subscribe", nil, customerToken, nil)
	if wCustomerAfter.Code != http.StatusServiceUnavailable {
		t.Errorf("customer subscribe after flag enabled (unconfigured vendor): status = %d, want 503, body: %s", wCustomerAfter.Code, wCustomerAfter.Body.String())
	}
}

// TestCreateSubscriptionRecordsRow confirms a successful CreateSubscription
// call (against a fake Razorpay server) gets recorded on the caller's own
// Subscription row.
func TestCreateSubscriptionRecordsRow(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagPaidTrial, "paid trial"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}

	srv := fakeRazorpayServer(t, "sub_test123", "created", "https://rzp.io/i/test123")
	defer srv.Close()
	withRazorpayConfigured(t, razorpay.Config{KeyID: "k", KeySecret: "s", PlanID: "plan_test"}, srv.URL)

	adminToken, adminID := adminTokenForScope(t, r, "billing-record-"+uuid.NewString()[:8]+"@example.com", "platform_admin")

	var resp struct {
		SubscriptionID string `json:"subscription_id"`
		CheckoutURL    string `json:"checkout_url"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/billing/subscribe", nil, adminToken, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("create subscription: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if resp.SubscriptionID != "sub_test123" {
		t.Errorf("response subscription_id = %q, want sub_test123", resp.SubscriptionID)
	}

	var sub models.Subscription
	if err := db.Where("user_id = ?", adminID).First(&sub).Error; err != nil {
		t.Fatalf("reload subscription: %v", err)
	}
	if sub.RazorpaySubscriptionID != "sub_test123" {
		t.Errorf("sub.RazorpaySubscriptionID = %q, want sub_test123", sub.RazorpaySubscriptionID)
	}
}

// deployPaperAutomation is a small helper for the trial-cap test below --
// registers+verifies a fresh customer (automation Create requires a
// verified phone regardless of trial gating) and returns a function that
// attempts to deploy a paper automation for a given strategy.
func deployPaperAutomationSetup(t *testing.T, r *gin.Engine, email string) (token, userID string) {
	t.Helper()
	token, userID = testutil.RegisterAndLogin(t, r, email, "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 500000)
	wVerify := testutil.DoJSON(t, r, http.MethodPost, "/api/user/phone/verify", nil, token, nil)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify phone: status = %d, want 200, body: %s", wVerify.Code, wVerify.Body.String())
	}
	return token, userID
}

// TestAutomationLimitBlocksThirdStrategyDuringTrial confirms
// CheckAutomationLimit's strategy-count cap actually refuses a third
// distinct paper strategy once the flag is on, that it's a pure no-op (no
// admin bypass -- FlagPaidTrial deliberately has none) when the flag is
// off, and that an active subscription bypasses it entirely.
func TestAutomationLimitBlocksThirdStrategyDuringTrial(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	if err := featureflags.EnsureDefined(featureflags.FlagPaidTrial, "paid trial"); err != nil {
		t.Fatalf("EnsureDefined: %v", err)
	}
	t.Cleanup(func() {
		_ = featureflags.SetEnabled(featureflags.FlagPaidTrial, false, uuid.Nil)
	})

	token, userID := deployPaperAutomationSetup(t, r, "trial-cap-"+uuid.NewString()[:8]+"@example.com")
	uid, err := uuid.Parse(userID)
	if err != nil {
		t.Fatalf("parse user id: %v", err)
	}

	s1 := seedPublicStrategy(t, db, "Trial Cap Strategy One")
	s2 := seedPublicStrategy(t, db, "Trial Cap Strategy Two")
	s3 := seedPublicStrategy(t, db, "Trial Cap Strategy Three")

	deploy := func(strategyID uuid.UUID) *httptest.ResponseRecorder {
		return testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
			"strategy_id": strategyID.String(), "mode": "paper", "capital": 100000,
		}, token, nil)
	}

	// Flag still off -- no cap applies, deploying the first strategy must
	// not be blocked by the cap (it may still fail for unrelated reasons,
	// but never with a 403 from CheckAutomationLimit specifically).
	if w := deploy(s1); w.Code == http.StatusForbidden {
		t.Fatalf("deploy 1 with flag off: status = 403 (cap should be a no-op), body: %s", w.Body.String())
	}

	// SetEnabled, not a raw SQL UPDATE: featureflags.Enabled() serves a
	// process-wide 10s cache (see featureflags.go's cacheTTL) that only
	// SetEnabled's write path invalidates immediately -- a direct DB write
	// leaves the cache stale for the rest of this test's (well under 10s)
	// lifetime, which is exactly why deploy 3 below used to silently pass
	// straight through the cap instead of being blocked.
	if err := featureflags.SetEnabled(featureflags.FlagPaidTrial, true, uuid.Nil); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}

	if w := deploy(s2); w.Code == http.StatusForbidden {
		t.Fatalf("deploy 2 (within the strategy cap): status = 403, body: %s", w.Body.String())
	}
	w3 := deploy(s3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("deploy 3 (exceeds the strategy cap): status = %d, want 403, body: %s", w3.Code, w3.Body.String())
	}

	// A subscribed user is never capped.
	sub := models.Subscription{ID: uuid.New(), UserID: uid, RazorpaySubscriptionID: "sub_x", Status: "active"}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	if w := deploy(s3); w.Code == http.StatusForbidden {
		t.Fatalf("deploy 3 with an active subscription: status = 403 (should bypass the cap), body: %s", w.Body.String())
	}
}
