package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"flowtrade/internal/kyc/cashfree"
	"flowtrade/test/testutil"

	"github.com/google/uuid"
)

// These tests cover handlers.SubmitKYC's optional PAN-verification step
// (internal/kyc/cashfree): "ready but not activated" the same way the
// Upstox broker adapter is -- cashfree.Svc is nil in every other test in
// this package (nothing sets it), so SubmitKYC's existing self-attested,
// human-reviewed behavior is exactly what every other KYC-adjacent test
// already exercises. These specifically cover what changes when a vendor
// IS configured.

type kycVerificationResponse struct {
	PANVerificationChecked   bool   `json:"pan_verification_checked"`
	PANVerificationValid     bool   `json:"pan_verification_valid"`
	PANVerificationStatus    string `json:"pan_verification_status"`
	PANVerificationNameMatch string `json:"pan_verification_name_match"`
}

// withCashfreeSvc points the package-level cashfree.Svc at a test server for
// the duration of one test, restoring the prior value (nil in every other
// test) on cleanup so this can't leak into unrelated tests.
func withCashfreeSvc(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	prev := cashfree.Svc
	cashfree.Svc = cashfree.New(
		cashfree.Config{ClientID: "test-id", ClientSecret: "test-secret"},
		cashfree.WithBaseURL(srv.URL),
	)
	t.Cleanup(func() { cashfree.Svc = prev })
}

func TestSubmitKYCWithoutVendorConfiguredLeavesVerificationFieldsEmpty(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-noverify-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var resp kycVerificationResponse
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": "01/01/1990",
	}, token, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("submit kyc: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if resp.PANVerificationChecked {
		t.Errorf("pan_verification_checked = true with no vendor configured, want false")
	}
}

func TestSubmitKYCWithVendorConfiguredRecordsVerificationResult(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	withCashfreeSvc(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"valid": true, "pan_status": "VALID", "name_match_result": "DIRECT_MATCH", "message": "PAN is valid",
		})
	})

	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-verify-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var resp kycVerificationResponse
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": "01/01/1990",
	}, token, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("submit kyc: status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if !resp.PANVerificationChecked || !resp.PANVerificationValid ||
		resp.PANVerificationStatus != "VALID" || resp.PANVerificationNameMatch != "DIRECT_MATCH" {
		t.Errorf("verification fields = %+v, want checked=true valid=true status=VALID name_match=DIRECT_MATCH", resp)
	}
}

func TestSubmitKYCVendorFailureStillSucceeds(t *testing.T) {
	testutil.RequireDB(t)
	testutil.RequireCredentialEncryptionKey(t)
	withCashfreeSvc(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	r := testutil.NewRouter()
	token, _ := testutil.RegisterAndLogin(t, r, "kyc-vendorfail-"+uuid.NewString()[:8]+"@example.com", "correct-horse-battery-staple")

	var resp kycVerificationResponse
	w := testutil.DoJSON(t, r, http.MethodPost, "/api/user/kyc", map[string]string{
		"full_name": "Jane Doe", "pan": "ABCDE1234F", "dob": "01/01/1990",
	}, token, &resp)
	if w.Code != http.StatusOK {
		t.Fatalf("submit kyc with a failing vendor: status = %d, want 200 (submission must succeed regardless), body: %s",
			w.Code, w.Body.String())
	}
	if resp.PANVerificationChecked {
		t.Errorf("pan_verification_checked = true after a vendor error, want false")
	}
}
