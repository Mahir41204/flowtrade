package engine

import (
	"testing"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

func TestCreateLiveOrderIntentIsIdempotent(t *testing.T) {
	db := requireEngineTestDB(t)
	userID := uuid.New()
	autoID := uuid.New()
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: "test"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("seed broker connection: %v", err)
	}
	intent := models.Order{
		ID: uuid.New(), UserID: userID, AutomationID: &autoID, BrokerConnectionID: &conn.ID,
		Mode: "live", Symbol: "RELIANCE", Side: "buy", Qty: 3, Status: "submitting",
		IdempotencyKey: "engine-live-intent-" + uuid.NewString(),
	}

	created, inserted, err := createLiveOrderIntent(intent)
	if err != nil || !inserted {
		t.Fatalf("first create = inserted %v, err %v; want inserted intent", inserted, err)
	}
	duplicate := intent
	duplicate.ID = uuid.New()
	resolved, inserted, err := createLiveOrderIntent(duplicate)
	if err != nil || inserted {
		t.Fatalf("duplicate create = inserted %v, err %v; want existing intent", inserted, err)
	}
	if resolved.ID != created.ID || resolved.Status != "submitting" {
		t.Fatalf("duplicate resolved to %+v, want original submitting intent %s", resolved, created.ID)
	}

	blocked, err := unresolvedLiveOrder(autoID, "RELIANCE")
	if err != nil || !blocked {
		t.Fatalf("unresolvedLiveOrder = blocked %v, err %v; want blocked while broker submission has no ID", blocked, err)
	}
	if err := db.Model(&models.Order{}).Where("id = ?", created.ID).Update("status", "traded").Error; err != nil {
		t.Fatalf("mark intent terminal: %v", err)
	}
	blocked, err = unresolvedLiveOrder(autoID, "RELIANCE")
	if err != nil || blocked {
		t.Fatalf("unresolvedLiveOrder after terminal status = blocked %v, err %v; want unblocked", blocked, err)
	}
}

func TestUnresolvedProtectiveStopSubmissionBlocksNewAction(t *testing.T) {
	db := requireEngineTestDB(t)
	userID, autoID := uuid.New(), uuid.New()
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: "test"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("seed broker connection: %v", err)
	}
	stop := models.Order{
		ID: uuid.New(), UserID: userID, AutomationID: &autoID, BrokerConnectionID: &conn.ID,
		Mode: "live", Symbol: "RELIANCE", Side: "sell", Qty: 3,
		Purpose: "protective_stop", Status: "protection_submission_unknown",
		IdempotencyKey: "protective-stop-gate-" + uuid.NewString(),
	}
	if err := db.Create(&stop).Error; err != nil {
		t.Fatalf("seed unresolved protective stop: %v", err)
	}
	blocked, err := unresolvedLiveOrder(autoID, "RELIANCE")
	if err != nil || !blocked {
		t.Fatalf("unresolvedLiveOrder with unknown stop = (%v, %v), want blocked", blocked, err)
	}

	if err := db.Model(&stop).Updates(map[string]any{
		"status": "submitted", "broker_order_id": "BO-STOP-RECONCILED",
	}).Error; err != nil {
		t.Fatalf("mark stop submission reconciled: %v", err)
	}
	blocked, err = unresolvedLiveOrder(autoID, "RELIANCE")
	if err != nil || blocked {
		t.Fatalf("unresolvedLiveOrder with confirmed resting stop = (%v, %v), want allowed", blocked, err)
	}
}
