package integration

import (
	"net/http"
	"testing"
	"time"

	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These cover handlers.parseAndValidateDOB: a format-only regex previously
// let "00/00/0000" (and any other impossible date) through, and there was
// no minimum-age check at all.

func TestSubmitKYCRejectsImpossibleDOB(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-baddob-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": "00/00/0000",
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("submit kyc with dob=00/00/0000: status = %d, want 400, body: %s", w.Code, w.Body.String())
	}
}

func TestSubmitKYCRejectsUnder18(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-minor-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	// 17 years and a day old -- unambiguously under 18 regardless of when
	// this test runs.
	dob := time.Now().AddDate(-17, 0, -1).Format("02/01/2006")
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": dob,
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("submit kyc for a 17-year-old (dob=%s): status = %d, want 400, body: %s", dob, w.Code, w.Body.String())
	}
}

func TestSubmitKYCAcceptsExactly18(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-adult-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	// Turned 18 yesterday -- unambiguously old enough regardless of when
	// this test runs.
	dob := time.Now().AddDate(-18, 0, -1).Format("02/01/2006")
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": dob,
	}, token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("submit kyc for someone who turned 18 yesterday (dob=%s): status = %d, want 200, body: %s", dob, w.Code, w.Body.String())
	}
}

func TestSubmitKYCRejectsFutureDOB(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-future-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	dob := time.Now().AddDate(0, 0, 1).Format("02/01/2006")
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": dob,
	}, token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("submit kyc with a future dob (%s): status = %d, want 400, body: %s", dob, w.Code, w.Body.String())
	}
}
