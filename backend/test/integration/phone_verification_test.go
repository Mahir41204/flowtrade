package integration

import (
	"net/http"
	"net/url"
	"testing"

	"flowtrade/test/testutil"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// registerWithUnverifiedPhone is RegisterAndLogin minus the phone-verify
// step -- these tests are specifically ABOUT that gate, so they need a user
// who's completed email verification (required just to reach any endpoint
// that checks role/ownership) but deliberately not phone verification.
func registerWithUnverifiedPhone(t *testing.T, r *gin.Engine, email, password string) (accessToken, userID string) {
	t.Helper()

	var registerResp struct {
		DevVerificationLink string `json:"dev_verification_link"`
	}
	wRegister := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/register", map[string]string{
		"email": email, "password": password, "phone": "9876543210",
	}, "", &registerResp)
	if wRegister.Code != http.StatusCreated {
		t.Fatalf("register: status = %d, want 201, body: %s", wRegister.Code, wRegister.Body.String())
	}
	u, err := url.Parse(registerResp.DevVerificationLink)
	if err != nil {
		t.Fatalf("failed to parse dev_verification_link: %v", err)
	}
	token := u.Query().Get("token")

	var verifyResp struct {
		AccessToken string `json:"access_token"`
		User        struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	wVerify := testutil.DoJSON(t, r, http.MethodPost, "/api/auth/verify-email", map[string]string{"token": token}, "", &verifyResp)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify-email: status = %d, want 200, body: %s", wVerify.Code, wVerify.Body.String())
	}
	return verifyResp.AccessToken, verifyResp.User.ID
}

func TestManualBuyBlockedUntilPhoneVerified(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "HDFCBANK", 1600)
	token, _ := registerWithUnverifiedPhone(t, r, "phone-buy-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)

	wBuy := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "buy", "qty": 1, "order_type": "market",
	}, token, nil)
	if wBuy.Code != http.StatusForbidden {
		t.Fatalf("buy with unverified phone: status = %d, want 403, body: %s", wBuy.Code, wBuy.Body.String())
	}

	wVerify := testutil.DoJSON(t, r, http.MethodPost, "/api/user/phone/verify", nil, token, nil)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify phone: status = %d, want 200, body: %s", wVerify.Code, wVerify.Body.String())
	}

	wBuyAfter := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "buy", "qty": 1, "order_type": "market",
	}, token, nil)
	if wBuyAfter.Code != http.StatusCreated {
		t.Fatalf("buy after verifying phone: status = %d, want 201, body: %s", wBuyAfter.Code, wBuyAfter.Body.String())
	}
}

// Mirrors TestManualTradingBlockedRestrictionBlocksBuyNotSell's own
// reasoning: an unverified phone must never trap someone in a position
// they can no longer close.
func TestManualSellAllowedWithUnverifiedPhone(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	testutil.SeedMarketBar(t, db, "HDFCBANK", 1600)
	token, _ := testutil.RegisterAndLogin(t, r, "phone-sell-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 1000000)

	wBuy := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "buy", "qty": 10, "order_type": "market",
	}, token, nil)
	if wBuy.Code != http.StatusCreated {
		t.Fatalf("initial buy: status = %d, want 201, body: %s", wBuy.Code, wBuy.Body.String())
	}

	// Editing the phone resets verification (see handlers.UpdateProfile) --
	// simulates a verified user who then changes their number.
	wUpdate := testutil.DoJSON(t, r, http.MethodPost, "/api/user/profile", map[string]any{
		"phone": "9123456780",
	}, token, nil)
	if wUpdate.Code != http.StatusOK {
		t.Fatalf("update phone: status = %d, want 200, body: %s", wUpdate.Code, wUpdate.Body.String())
	}

	wSell := testutil.DoJSON(t, r, http.MethodPost, "/api/trades/manual", map[string]any{
		"symbol": "HDFCBANK", "side": "sell", "qty": 10, "order_type": "market",
	}, token, nil)
	if wSell.Code != http.StatusCreated {
		t.Fatalf("sell with unverified phone: status = %d, want 201 (sells must still work), body: %s", wSell.Code, wSell.Body.String())
	}
}

func TestAutomationCreateBlockedUntilPhoneVerified(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := registerWithUnverifiedPhone(t, r, "phone-deploy-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 50000)
	strategyID := seedRegisteredStrategy(t, db, "registered")

	wCreate := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 5000,
	}, token, nil)
	if wCreate.Code != http.StatusForbidden {
		t.Fatalf("deploy paper automation with unverified phone: status = %d, want 403, body: %s", wCreate.Code, wCreate.Body.String())
	}

	wVerify := testutil.DoJSON(t, r, http.MethodPost, "/api/user/phone/verify", nil, token, nil)
	if wVerify.Code != http.StatusOK {
		t.Fatalf("verify phone: status = %d, want 200, body: %s", wVerify.Code, wVerify.Body.String())
	}

	wCreateAfter := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 5000,
	}, token, nil)
	if wCreateAfter.Code != http.StatusCreated {
		t.Fatalf("deploy paper automation after verifying phone: status = %d, want 201, body: %s", wCreateAfter.Code, wCreateAfter.Body.String())
	}
}

func TestVerifyPhoneRequiresAPhoneNumberOnFile(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, userID := registerWithUnverifiedPhone(t, r, "phone-empty-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	// Clear the phone this account registered with, so there's genuinely
	// nothing on file to verify.
	if err := db.Exec("UPDATE profiles SET phone = '' WHERE id = ?", userID).Error; err != nil {
		t.Fatalf("clear phone: %v", err)
	}

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/phone/verify", nil, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("verify with no phone on file: status = %d, want 400, body: %s", w.Code, w.Body.String())
	}
}
