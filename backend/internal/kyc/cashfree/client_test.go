package cashfree

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfigured(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want bool
	}{
		{"empty config", Config{}, false},
		{"only client id", Config{ClientID: "abc"}, false},
		{"only client secret", Config{ClientSecret: "xyz"}, false},
		{"both set", Config{ClientID: "abc", ClientSecret: "xyz"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(tc.cfg)
			if got := c.Configured(); got != tc.want {
				t.Errorf("Configured() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNewSelectsBaseURLByEnvironment(t *testing.T) {
	cases := []struct {
		env  string
		want string
	}{
		{"", sandboxBaseURL},
		{"sandbox", sandboxBaseURL},
		{"garbage", sandboxBaseURL},
		{"production", productionBaseURL},
		{"PRODUCTION", productionBaseURL},
	}
	for _, tc := range cases {
		c := New(Config{Environment: tc.env})
		if c.baseURL != tc.want {
			t.Errorf("Environment %q: baseURL = %q, want %q", tc.env, c.baseURL, tc.want)
		}
	}
}

func TestVerifyPANReturnsErrNotConfiguredWhenUnconfigured(t *testing.T) {
	c := New(Config{})
	_, err := c.VerifyPAN(context.Background(), "ABCDE1234F", "Test Name")
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("VerifyPAN() error = %v, want ErrNotConfigured", err)
	}
}

func TestVerifyPANParsesSuccessResponse(t *testing.T) {
	var gotMethod, gotPath, gotClientID, gotClientSecret, gotAPIVersion string
	var gotBody verifyPANRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotClientID = r.Header.Get("x-client-id")
		gotClientSecret = r.Header.Get("x-client-secret")
		gotAPIVersion = r.Header.Get("x-api-version")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("failed to decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(verifyPANResponse{
			Valid:           true,
			PANStatus:       "VALID",
			NameMatchResult: "DIRECT_MATCH",
			Message:         "PAN is valid",
		})
	}))
	defer srv.Close()

	c := New(Config{ClientID: "test-id", ClientSecret: "test-secret"})
	c.baseURL = srv.URL

	result, err := c.VerifyPAN(context.Background(), "ABCDE1234F", "Test Name")
	if err != nil {
		t.Fatalf("VerifyPAN() error = %v, want nil", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("request method = %q, want POST", gotMethod)
	}
	if gotPath != "/pan" {
		t.Errorf("request path = %q, want /pan", gotPath)
	}
	if gotClientID != "test-id" || gotClientSecret != "test-secret" {
		t.Errorf("auth headers = (%q, %q), want (test-id, test-secret)", gotClientID, gotClientSecret)
	}
	if gotAPIVersion != apiVersion {
		t.Errorf("x-api-version = %q, want %q", gotAPIVersion, apiVersion)
	}
	if gotBody.PAN != "ABCDE1234F" || gotBody.Name != "Test Name" {
		t.Errorf("request body = %+v, want pan=ABCDE1234F name=Test Name", gotBody)
	}

	if !result.Valid || result.PANStatus != "VALID" || result.NameMatch != "DIRECT_MATCH" || result.Message != "PAN is valid" {
		t.Errorf("VerifyPAN() result = %+v, want Valid=true PANStatus=VALID NameMatch=DIRECT_MATCH", result)
	}
}

func TestVerifyPANReturnsErrorOnNonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(cashfreeError{
			Message: "Invalid clientId and clientSecret combination",
			Code:    "authentication_failed",
			Type:    "invalid_request_error",
		})
	}))
	defer srv.Close()

	c := New(Config{ClientID: "wrong-id", ClientSecret: "wrong-secret"})
	c.baseURL = srv.URL

	_, err := c.VerifyPAN(context.Background(), "ABCDE1234F", "")
	if err == nil {
		t.Fatal("VerifyPAN() error = nil, want a non-nil error for a 401 response")
	}
}
