package engine

import (
	"testing"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

func TestLoadRiskSettingsDefaultsOnlyWhenNoRowExists(t *testing.T) {
	db := requireEngineTestDB(t)
	userID := uuid.New()

	got, err := loadRiskSettingsFrom(db, userID)
	if err != nil {
		t.Fatalf("loadRiskSettingsFrom for missing row: %v", err)
	}
	want := models.RiskSetting{}
	// Check representative limits so this test also protects the explicitly
	// supported first-run behavior for users who have not saved settings yet.
	if got.UserID != userID || got.MaxOpenPositions == want.MaxOpenPositions || got.RiskProfile == "" {
		t.Fatalf("missing row returned incomplete defaults: %+v", got)
	}
}

func TestLoadRiskSettingsPropagatesDatabaseReadFailure(t *testing.T) {
	db := requireEngineTestDB(t)
	_, err := loadRiskSettingsFrom(db.Table("missing_risk_settings_for_test"), uuid.New())
	if err == nil {
		t.Fatal("loadRiskSettingsFrom returned defaults after a database query failure; want fail closed")
	}
}
