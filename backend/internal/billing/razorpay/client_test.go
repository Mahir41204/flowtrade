package razorpay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
		{"missing plan", Config{KeyID: "k", KeySecret: "s"}, false},
		{"missing secret", Config{KeyID: "k", PlanID: "plan_x"}, false},
		{"all set", Config{KeyID: "k", KeySecret: "s", PlanID: "plan_x"}, true},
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

func TestCreateSubscriptionReturnsErrNotConfiguredWhenUnconfigured(t *testing.T) {
	c := New(Config{})
	_, err := c.CreateSubscription(context.Background(), "user-123")
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("CreateSubscription() error = %v, want ErrNotConfigured", err)
	}
}

func TestCreateSubscriptionParsesSuccessResponse(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	var gotBody createSubscriptionRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("failed to decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(subscriptionResponse{
			ID: "sub_abc123", Status: "created", ShortURL: "https://rzp.io/i/abc123",
		})
	}))
	defer srv.Close()

	c := New(Config{KeyID: "test-key", KeySecret: "test-secret", PlanID: "plan_test"}, WithBaseURL(srv.URL))

	sub, err := c.CreateSubscription(context.Background(), "user-123")
	if err != nil {
		t.Fatalf("CreateSubscription() error = %v, want nil", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("request method = %q, want POST", gotMethod)
	}
	if gotPath != "/subscriptions" {
		t.Errorf("request path = %q, want /subscriptions", gotPath)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("test-key:test-secret"))
	if gotAuth != wantAuth {
		t.Errorf("Authorization header = %q, want %q", gotAuth, wantAuth)
	}
	if gotBody.PlanID != "plan_test" {
		t.Errorf("request plan_id = %q, want plan_test", gotBody.PlanID)
	}
	if gotBody.TotalCount != totalBillingCycles {
		t.Errorf("request total_count = %d, want %d", gotBody.TotalCount, totalBillingCycles)
	}
	if gotBody.Notes["user_id"] != "user-123" {
		t.Errorf("request notes.user_id = %q, want user-123", gotBody.Notes["user_id"])
	}

	if sub.ID != "sub_abc123" || sub.Status != "created" || sub.ShortURL != "https://rzp.io/i/abc123" {
		t.Errorf("CreateSubscription() result = %+v, want ID=sub_abc123 Status=created ShortURL=https://rzp.io/i/abc123", sub)
	}
}

func TestCreateSubscriptionReturnsErrorOnNonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(razorpayError{
			Error: struct {
				Description string `json:"description"`
				Code        string `json:"code"`
			}{Description: "Authentication failed", Code: "BAD_REQUEST_ERROR"},
		})
	}))
	defer srv.Close()

	c := New(Config{KeyID: "wrong", KeySecret: "wrong", PlanID: "plan_test"}, WithBaseURL(srv.URL))

	_, err := c.CreateSubscription(context.Background(), "user-123")
	if err == nil {
		t.Fatal("CreateSubscription() error = nil, want a non-nil error for a 401 response")
	}
}

func TestVerifyWebhookSignature(t *testing.T) {
	c := New(Config{WebhookSecret: "whsec_test"})
	body := []byte(`{"event":"subscription.activated"}`)

	sign := func(secret string, body []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		return hex.EncodeToString(mac.Sum(nil))
	}

	t.Run("valid signature", func(t *testing.T) {
		if !c.VerifyWebhookSignature(body, sign("whsec_test", body)) {
			t.Error("VerifyWebhookSignature() = false, want true for a correctly signed payload")
		}
	})
	t.Run("wrong secret", func(t *testing.T) {
		if c.VerifyWebhookSignature(body, sign("whsec_wrong", body)) {
			t.Error("VerifyWebhookSignature() = true, want false for a signature made with the wrong secret")
		}
	})
	t.Run("tampered body", func(t *testing.T) {
		sig := sign("whsec_test", body)
		tampered := []byte(`{"event":"subscription.cancelled"}`)
		if c.VerifyWebhookSignature(tampered, sig) {
			t.Error("VerifyWebhookSignature() = true, want false when the body doesn't match what was signed")
		}
	})
	t.Run("empty signature", func(t *testing.T) {
		if c.VerifyWebhookSignature(body, "") {
			t.Error("VerifyWebhookSignature() = true, want false for an empty signature")
		}
	})
	t.Run("no webhook secret configured", func(t *testing.T) {
		unconfigured := New(Config{})
		if unconfigured.VerifyWebhookSignature(body, sign("whsec_test", body)) {
			t.Error("VerifyWebhookSignature() = true, want false when this app has no webhook secret set")
		}
	})
}

func TestParseWebhookEvent(t *testing.T) {
	body := []byte(`{
		"event": "subscription.activated",
		"payload": {
			"subscription": {
				"entity": {
					"id": "sub_xyz789",
					"status": "active",
					"notes": {"user_id": "user-456"}
				}
			}
		}
	}`)

	event, err := ParseWebhookEvent(body)
	if err != nil {
		t.Fatalf("ParseWebhookEvent() error = %v, want nil", err)
	}
	if event.Name != "subscription.activated" {
		t.Errorf("event.Name = %q, want subscription.activated", event.Name)
	}
	if event.SubscriptionID != "sub_xyz789" {
		t.Errorf("event.SubscriptionID = %q, want sub_xyz789", event.SubscriptionID)
	}
	if event.Status != "active" {
		t.Errorf("event.Status = %q, want active", event.Status)
	}
	if event.UserID != "user-456" {
		t.Errorf("event.UserID = %q, want user-456", event.UserID)
	}
}

func TestParseWebhookEventReturnsErrorOnMalformedJSON(t *testing.T) {
	_, err := ParseWebhookEvent([]byte("not json"))
	if err == nil {
		t.Fatal("ParseWebhookEvent() error = nil, want a non-nil error for malformed JSON")
	}
}
