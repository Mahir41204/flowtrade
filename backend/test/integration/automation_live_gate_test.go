package integration

import (
	"net/http"
	"testing"
	"time"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// These tests exist because api/handlers/automation.go's mode "live" gate
// (KYC verified, strategy SEBI-registered, connected broker, and a 14-day
// paper track record for the (user, strategy) pair) previously had zero
// automated coverage -- this is the exact gate standing between a user and
// a strategy placing real, unattended orders, and until now it was verified
// by manual code review only.

// seedRegisteredStrategy creates a minimal, deployable Strategy row:
// DataQuality left at its zero value so the 'real' DB default applies (not
// simulated_fundamentals, which would trip a different, earlier gate),
// SEBIRegistrationStatus explicitly set so each test controls it.
func seedRegisteredStrategy(t *testing.T, db *gorm.DB, sebiStatus string) uuid.UUID {
	t.Helper()
	strategy := models.Strategy{
		ID: uuid.New(), Name: "Test Live-Gate Strategy " + uuid.NewString()[:8],
		EngineKey: "test_live_gate", Category: "test", Description: "test fixture",
		MinCapital: 1000, IsPublic: true, SEBIRegistrationStatus: sebiStatus,
	}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("failed to seed strategy: %v", err)
	}
	return strategy.ID
}

// seedPaperTrackRecord gives (userID, strategyID) a paper Automation row
// started daysAgo ago -- see automation.go's paperTrackRecordAge, which
// this satisfies or fails to satisfy depending on daysAgo vs
// shadowModeMinDays (14).
func seedPaperTrackRecord(t *testing.T, db *gorm.DB, userID uuid.UUID, strategyID uuid.UUID, daysAgo int) {
	t.Helper()
	auto := models.Automation{
		ID: uuid.New(), UserID: userID, StrategyID: strategyID, Mode: "paper",
		Capital: 1000, Status: "stopped", StartedAt: time.Now().AddDate(0, 0, -daysAgo),
	}
	if err := db.Create(&auto).Error; err != nil {
		t.Fatalf("failed to seed paper track record: %v", err)
	}
}

func verifyKYC(t *testing.T, db *gorm.DB, userID string) {
	t.Helper()
	if err := db.Model(&models.Profile{}).Where("id = ?", userID).
		Update("kyc_status", "verified").Error; err != nil {
		t.Fatalf("failed to mark KYC verified: %v", err)
	}
}

func TestCreateLiveAutomationRequiresPaperTrackRecord(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, userID := testutil.RegisterAndLogin(t, r, "livegate-track-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	strategyID := seedRegisteredStrategy(t, db, "registered")
	verifyKYC(t, db, userID)
	// Deliberately no paper track record seeded at all.

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 5000,
	}, token, &resp)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("live deploy with zero paper track record: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

func TestCreateLiveAutomationRequiresKYC(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	// A non-admin would be turned away by the admin-only rollout gate before
	// ever reaching this check, which would make the 403 this test asserts
	// come from the wrong gate -- see the two tests below for the same
	// reasoning spelled out. An admin identity keeps this test honest about
	// what it's actually verifying.
	token, userID := adminTokenFor(t, r, "livegate-kyc-"+uuid.NewString()[:8]+"@example.com")
	uid, _ := uuid.Parse(userID)
	strategyID := seedRegisteredStrategy(t, db, "registered")
	seedPaperTrackRecord(t, db, uid, strategyID, 30)
	// KYC deliberately left at its "pending" default from registration.

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 5000,
	}, token, &resp)

	if w.Code != http.StatusForbidden {
		t.Fatalf("live deploy without KYC: status = %d, want 403, body: %s", w.Code, w.Body.String())
	}
}

func TestCreateLiveAutomationRequiresSEBIRegistration(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	// Live mode is admin-only during rollout (see automation.go's Create) --
	// an admin identity is needed here so the request actually reaches the
	// SEBI check this test is about, rather than being turned away earlier
	// by that rollout gate.
	token, userID := adminTokenFor(t, r, "livegate-sebi-"+uuid.NewString()[:8]+"@example.com")
	uid, _ := uuid.Parse(userID)
	// Strategy explicitly NOT SEBI-registered.
	strategyID := seedRegisteredStrategy(t, db, "unregistered")
	seedPaperTrackRecord(t, db, uid, strategyID, 30)
	verifyKYC(t, db, userID)

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 5000,
	}, token, &resp)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("live deploy against a non-SEBI-registered strategy: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}

func TestCreateLiveAutomationRequiresBrokerConnection(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	// Same rollout-gate reasoning as TestCreateLiveAutomationRequiresSEBIRegistration.
	token, userID := adminTokenFor(t, r, "livegate-broker-"+uuid.NewString()[:8]+"@example.com")
	uid, _ := uuid.Parse(userID)
	strategyID := seedRegisteredStrategy(t, db, "registered")
	seedPaperTrackRecord(t, db, uid, strategyID, 30)
	verifyKYC(t, db, userID)
	// broker_connection_id deliberately omitted entirely.

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live", "capital": 5000,
	}, token, &resp)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("live deploy with no broker connection: status = %d, want 400, body: %s", w.Code, w.Body.String())
	}
}

// TestCreateLiveSimAutomationSharesTheSameTrackRecordGate confirms
// live_sim isn't a lighter-weight bypass of the paper probation -- the doc
// comment on shadowModeMinDays says live and live_sim share the same bar
// rather than live_sim requiring less.
func TestCreateLiveSimAutomationSharesTheSameTrackRecordGate(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "livegate-sim-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")
	strategyID := seedRegisteredStrategy(t, db, "registered")
	// No paper track record.

	var resp struct {
		Error string `json:"error"`
	}
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/automations", map[string]any{
		"strategy_id": strategyID.String(), "mode": "live_sim", "capital": 5000,
	}, token, &resp)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("live_sim deploy with zero paper track record: status = %d, want 422, body: %s", w.Code, w.Body.String())
	}
}
