package integration

import (
	"testing"

	"flowtrade/internal/models"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// TestRegisterRecordsAgreementAcceptance confirms the registration form's
// "by creating an account you agree to..." copy is backed by a real
// compliance record -- see models.AgreementAcceptance's doc comment for why
// registration itself is the capture point.
func TestRegisterRecordsAgreementAcceptance(t *testing.T) {
	db := testutil.RequireDB(t)
	r := testutil.NewRouter()

	_, userID := testutil.RegisterAndLogin(t, r, "agreement-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var rows []models.AgreementAcceptance
	if err := db.Where("user_id = ?", userID).Find(&rows).Error; err != nil {
		t.Fatalf("query agreement acceptances: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 agreement acceptance rows (terms + privacy), got %d", len(rows))
	}

	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.AgreementType] = true
		if row.Version != models.AgreementCurrentVersion {
			t.Errorf("row %s version = %q, want %q", row.AgreementType, row.Version, models.AgreementCurrentVersion)
		}
	}
	if !seen[models.AgreementTermsOfService] {
		t.Error("no terms_of_service acceptance recorded")
	}
	if !seen[models.AgreementPrivacyPolicy] {
		t.Error("no privacy_policy acceptance recorded")
	}
}
