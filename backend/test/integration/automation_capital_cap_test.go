package integration

import (
	"net/http"
	"testing"
	"time"

	"flowtrade/internal/broker"
	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// These tests cover handlers.committedCapitalExceedsPortfolio: capital
// assigned to a running automation is a sizing ceiling, not a segregated
// reservation (every automation in a mode shares that book's one cash
// pool), so nothing previously stopped the SUM of every running
// automation's own target from promising more than the book could ever
// actually fund. Create and UpdateCapital now block that outright instead
// of allowing it with an after-the-fact notification.

func TestCreateAutomationBlocksCapitalExceedingPortfolioValue(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "capcap-block-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	wFirst := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 60000,
	}, token, nil)
	if wFirst.Code != http.StatusCreated {
		t.Fatalf("first deploy (within budget): status = %d, want 201, body: %s", wFirst.Code, wFirst.Body.String())
	}

	wSecond := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 60000,
	}, token, nil)
	if wSecond.Code != http.StatusUnprocessableEntity {
		t.Fatalf("second deploy (60k+60k against a 100k portfolio): status = %d, want 422, body: %s",
			wSecond.Code, wSecond.Body.String())
	}
}

func TestCreateAutomationAllowsCapitalWithinPortfolioValue(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "capcap-allow-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	for i := 0; i < 2; i++ {
		w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
			"strategy_id": strategyID.String(), "mode": "paper", "capital": 40000,
		}, token, nil)
		if w.Code != http.StatusCreated {
			t.Fatalf("deploy %d (40k+40k against a 100k portfolio): status = %d, want 201, body: %s", i, w.Code, w.Body.String())
		}
	}
}

// TestCreateAutomationBlocksDeployingWithNoDeposit covers the edge case at
// the other end of committedCapitalExceedsPortfolio: registration seeds
// every new account with an empty (Cash: 0) paper portfolio (see
// handlers.AuthHandler.Register), so a portfolio row always exists by the
// time Create runs -- there's no "brand new mode, skip the check" case for
// paper in practice. A fresh account with no deposit at all has a
// portfolio worth Rs.0, so any positive capital correctly exceeds it.
func TestCreateAutomationBlocksDeployingWithNoDeposit(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "capcap-nodeposit-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 5000,
	}, token, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("deploy with zero deposit: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

func TestUpdateCapitalBlocksRaiseExceedingPortfolioValue(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "capcap-raise-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var auto struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 50000,
	}, token, &auto)

	wRaise := testutil.DoJSON(t, r, http.MethodPatch, "/api/automations/"+auto.ID+"/capital",
		map[string]any{"capital": 150000}, token, nil)
	if wRaise.Code != http.StatusUnprocessableEntity {
		t.Fatalf("raise to 150k against a 100k portfolio: status = %d, want 422, body: %s", wRaise.Code, wRaise.Body.String())
	}
}

func TestUpdateCapitalAllowsLoweringEvenWhenAlreadyOverCommitted(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, userID := testutil.RegisterAndLogin(t, r, "capcap-lower-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	testutil.DepositPaper(t, r, token, 100000)
	strategyID := seedRegisteredStrategy(t, db, "unregistered")

	var auto struct {
		ID string `json:"id"`
	}
	testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "paper", "capital": 50000,
	}, token, &auto)

	// Simulate the book's value dropping after deployment (real trading
	// losses, not anything this endpoint controls) -- the automation is now
	// over-committed relative to the smaller book without ever having taken
	// an action that itself crossed the line.
	if err := db.Model(&models.Portfolio{}).
		Where("user_id = ? AND mode = ?", userID, "paper").
		Update("cash", 20000).Error; err != nil {
		t.Fatalf("failed to shrink portfolio cash for the test: %v", err)
	}

	wLower := testutil.DoJSON(t, r, http.MethodPatch, "/api/automations/"+auto.ID+"/capital",
		map[string]any{"capital": 30000}, token, nil)
	if wLower.Code != http.StatusOK {
		t.Errorf("lowering capital while over-committed: status = %d, want 200 (a decrease must never be blocked), body: %s",
			wLower.Code, wLower.Body.String())
	}
}

// seedConnectedFakeBroker registers a non-stub fake broker adapter reporting
// availableCash and gives userID a "connected" BrokerConnection plus a
// still-valid cached-session credential for it -- everything
// handlers.aggregateLivePortfolio needs to read a real balance for a "live"
// deploy. A "live" book has no local models.Portfolio row, so
// committedCapitalExceedsPortfolio validates a live deploy's capital against
// this figure instead. Returns the connection ID.
func seedConnectedFakeBroker(t *testing.T, db *gorm.DB, userID uuid.UUID, availableCash float64) uuid.UUID {
	t.Helper()
	code := "capcap_live_" + uuid.NewString()[:8]
	broker.Register(&fakeReconcileBroker{code: code, balance: broker.Balance{AvailableCash: availableCash}})

	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("seed broker connection: %v", err)
	}
	expiry := time.Now().Add(time.Hour)
	cred := models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "cached-session", SessionExpiresAt: &expiry, SessionExtra: "{}",
	}
	if err := db.Create(&cred).Error; err != nil {
		t.Fatalf("seed broker credential: %v", err)
	}
	return conn.ID
}

// TestCreateLiveAutomationBlocksCapitalExceedingBrokerBalance covers
// committedCapitalExceedsPortfolio's "live" branch: with no local portfolio
// row for live, the account value comes from the connected broker's reported
// AvailableCash + open-position value (aggregateLivePortfolio).
func TestCreateLiveAutomationBlocksCapitalExceedingBrokerBalance(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, userID := adminTokenFor(t, r, "capcap-live-block-"+uuid.NewString()[:8]+"@example.com")
	uid, _ := uuid.Parse(userID)
	strategyID := seedRegisteredStrategy(t, db, "registered")
	seedPaperTrackRecord(t, db, uid, strategyID, 30)
	verifyKYC(t, db, userID)
	connID := seedConnectedFakeBroker(t, db, uid, 50000)

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 120000,
		"broker_connection_id": connID.String(),
	}, tokenAdmin, nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("live deploy of 120k against a 50k broker balance: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

func TestCreateLiveAutomationAllowsCapitalWithinBrokerBalance(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	tokenAdmin, userID := adminTokenFor(t, r, "capcap-live-allow-"+uuid.NewString()[:8]+"@example.com")
	uid, _ := uuid.Parse(userID)
	strategyID := seedRegisteredStrategy(t, db, "registered")
	seedPaperTrackRecord(t, db, uid, strategyID, 30)
	verifyKYC(t, db, userID)
	connID := seedConnectedFakeBroker(t, db, uid, 200000)

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 120000,
		"broker_connection_id": connID.String(),
	}, tokenAdmin, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("live deploy of 120k against a 200k broker balance: status = %d, want 201, body: %s", w.Code, w.Body.String())
	}
}
