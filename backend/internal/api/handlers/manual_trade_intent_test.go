package handlers

import (
	"testing"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
)

func TestCreateBrokerOrderIntentIsDurableAndIdempotent(t *testing.T) {
	database.DB = testdb.RequireDB(t, "handlers_manual_intent")
	userID := uuid.New()
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: "test"}
	if err := database.DB.Create(&conn).Error; err != nil {
		t.Fatalf("seed connection: %v", err)
	}
	intent := models.Order{
		ID: uuid.New(), UserID: userID, BrokerConnectionID: &conn.ID,
		Mode: "live", Symbol: "RELIANCE", Side: "buy", OrderType: "market",
		Qty: 2, Status: "submitting", IdempotencyKey: uuid.NewString(),
	}

	created, inserted, err := createBrokerOrderIntent(intent)
	if err != nil || !inserted {
		t.Fatalf("first create = inserted %v, err %v; want saved intent", inserted, err)
	}
	if created.Status != "submitting" || created.BrokerOrderID != "" {
		t.Fatalf("intent persisted in unexpected state: %+v", created)
	}

	duplicate := intent
	duplicate.ID = uuid.New()
	resolved, inserted, err := createBrokerOrderIntent(duplicate)
	if err != nil || inserted {
		t.Fatalf("duplicate create = inserted %v, err %v; want original intent", inserted, err)
	}
	if resolved.ID != created.ID {
		t.Fatalf("duplicate resolved to %s, want original intent %s", resolved.ID, created.ID)
	}
}

func TestLoadRiskSettingsForDefaultsOnlyForMissingRow(t *testing.T) {
	database.DB = testdb.RequireDB(t, "handlers_risk_settings")
	userID := uuid.New()

	settings, err := loadRiskSettingsFor(userID)
	if err != nil {
		t.Fatalf("loadRiskSettingsFor missing row: %v", err)
	}
	if settings.UserID != userID || settings.RiskProfile == "" {
		t.Fatalf("missing row returned incomplete defaults: %+v", settings)
	}

	_, err = loadRiskSettingsFrom(database.DB.Table("missing_risk_settings_for_test"), uuid.New())
	if err == nil {
		t.Fatal("loadRiskSettingsFrom returned defaults after a database query failure")
	}
}
