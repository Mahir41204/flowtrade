package surveillance

import (
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// requireTestDB mirrors ledger.requireTestDB's own doc comment: an
// in-package test here can't import test/testutil (import cycle through
// internal/api), so it connects directly via internal/testdb instead.
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "surveillance")
	database.DB = db
	return db
}

func seedRiskEvents(t *testing.T, db *gorm.DB, userID uuid.UUID, n int, kind, decision string, age time.Duration) {
	t.Helper()
	for i := 0; i < n; i++ {
		e := models.RiskEvent{
			ID: uuid.New(), UserID: userID, Kind: kind, Decision: decision,
			Payload:   "{}", // RiskEvent.Payload has no gorm default -- see Order.RiskEval's own doc comment on why the Go zero value ("") fails as invalid jsonb
			CreatedAt: time.Now().Add(-age),
		}
		if err := db.Create(&e).Error; err != nil {
			t.Fatalf("seed risk event: %v", err)
		}
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.RiskEvent{}, "user_id = ?", userID) })
}

func seedTrades(t *testing.T, db *gorm.DB, userID uuid.UUID, n int, age time.Duration) {
	t.Helper()
	for i := 0; i < n; i++ {
		tr := models.Trade{
			ID: uuid.New(), UserID: userID, Symbol: "RELIANCE", Side: "buy",
			Qty: 1, Price: 100, ExecutedAt: time.Now().Add(-age),
		}
		if err := db.Create(&tr).Error; err != nil {
			t.Fatalf("seed trade: %v", err)
		}
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Trade{}, "user_id = ?", userID) })
}

func seedAuditLogs(t *testing.T, db *gorm.DB, userID uuid.UUID, n int, action string, age time.Duration) {
	t.Helper()
	for i := 0; i < n; i++ {
		a := models.AuditLog{
			ID: uuid.New(), ActorUserID: &userID, Action: action,
			CreatedAt: time.Now().Add(-age),
		}
		if err := db.Create(&a).Error; err != nil {
			t.Fatalf("seed audit log: %v", err)
		}
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.AuditLog{}, "actor_user_id = ?", userID) })
}

func TestCheckRapidRejectionsFiresAtThreshold(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedRiskEvents(t, db, userID, rapidRejectionThreshold-1, "trade", "rejected", 10*time.Minute)
	if f := checkRapidRejections(userID); f != nil {
		t.Errorf("checkRapidRejections below threshold = %+v, want nil", f)
	}

	seedRiskEvents(t, db, userID, 1, "trade", "rejected", 10*time.Minute)
	f := checkRapidRejections(userID)
	if f == nil {
		t.Fatal("checkRapidRejections at threshold = nil, want a finding")
	}
	if f.Rule != "rapid_rejections" {
		t.Errorf("Rule = %q, want rapid_rejections", f.Rule)
	}
}

func TestCheckRapidRejectionsIgnoresOldEvents(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedRiskEvents(t, db, userID, rapidRejectionThreshold+5, "trade", "rejected", rapidRejectionWindow+time.Hour)
	if f := checkRapidRejections(userID); f != nil {
		t.Errorf("checkRapidRejections with only stale rejections = %+v, want nil", f)
	}
}

func TestCheckRapidRejectionsIgnoresApprovals(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedRiskEvents(t, db, userID, rapidRejectionThreshold+5, "trade", "approved", 10*time.Minute)
	if f := checkRapidRejections(userID); f != nil {
		t.Errorf("checkRapidRejections with only approvals = %+v, want nil", f)
	}
}

func TestCheckTradeVelocityFiresAtThreshold(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedTrades(t, db, userID, tradeVelocityThreshold-1, time.Hour)
	if f := checkTradeVelocity(userID); f != nil {
		t.Errorf("checkTradeVelocity below threshold = %+v, want nil", f)
	}

	seedTrades(t, db, userID, 1, time.Hour)
	if f := checkTradeVelocity(userID); f == nil {
		t.Error("checkTradeVelocity at threshold = nil, want a finding")
	}
}

func TestCheckRepeatedAutoSuspensionsFiresAtThreshold(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedRiskEvents(t, db, userID, repeatedSuspensionThreshold-1, "StrategyPaused", "suspended", 24*time.Hour)
	if f := checkRepeatedAutoSuspensions(userID); f != nil {
		t.Errorf("checkRepeatedAutoSuspensions below threshold = %+v, want nil", f)
	}

	seedRiskEvents(t, db, userID, 1, "StrategyPaused", "suspended", 24*time.Hour)
	if f := checkRepeatedAutoSuspensions(userID); f == nil {
		t.Error("checkRepeatedAutoSuspensions at threshold = nil, want a finding")
	}
}

func TestCheckRepeatedAutoSuspensionsIgnoresOtherKinds(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedRiskEvents(t, db, userID, repeatedSuspensionThreshold+5, "trade", "suspended", time.Hour)
	if f := checkRepeatedAutoSuspensions(userID); f != nil {
		t.Errorf("checkRepeatedAutoSuspensions with wrong Kind = %+v, want nil", f)
	}
}

func TestCheckBrokerChurnFiresAtThreshold(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()

	seedAuditLogs(t, db, userID, brokerChurnThreshold-1, "broker.disconnect", time.Hour)
	if f := checkBrokerChurn(userID); f != nil {
		t.Errorf("checkBrokerChurn below threshold = %+v, want nil", f)
	}

	seedAuditLogs(t, db, userID, 1, "broker.disconnect", time.Hour)
	if f := checkBrokerChurn(userID); f == nil {
		t.Error("checkBrokerChurn at threshold = nil, want a finding")
	}
}

func TestSchedulerDedupesWithinWindow(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()
	s := &Scheduler{logger: zap.NewNop()}
	title := "Unusually many rejected orders"

	if s.alreadyReported(userID, title) {
		t.Fatal("alreadyReported before anything was ever reported = true, want false")
	}

	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityWarning,
		Source: models.AlertSourceSuspiciousActivity, Title: title,
		Body: "test finding", UserID: &userID,
	}
	if err := db.Create(&alert).Error; err != nil {
		t.Fatalf("seed ops alert: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.OpsAlert{}, "id = ?", alert.ID) })

	if !s.alreadyReported(userID, title) {
		t.Error("alreadyReported after a matching alert was just created = false, want true")
	}
	if s.alreadyReported(userID, "Unusually high trade volume") {
		t.Error("alreadyReported for a DIFFERENT rule's title = true, want false (dedup must be per-rule)")
	}
}
