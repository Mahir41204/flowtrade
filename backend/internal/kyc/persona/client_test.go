package persona

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
		{"only api key", Config{APIKey: "abc"}, false},
		{"only template id", Config{InquiryTemplateID: "itmpl_x"}, false},
		{"both set", Config{APIKey: "abc", InquiryTemplateID: "itmpl_x"}, true},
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

func TestCreateInquiryReturnsErrNotConfiguredWhenUnconfigured(t *testing.T) {
	c := New(Config{})
	_, err := c.CreateInquiry(context.Background(), "user-123")
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("CreateInquiry() error = %v, want ErrNotConfigured", err)
	}
}

func TestCreateInquiryParsesSuccessResponse(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	var gotBody createInquiryRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("failed to decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(inquiryResponse{
			Data: struct {
				ID         string `json:"id"`
				Attributes struct {
					Status string `json:"status"`
				} `json:"attributes"`
			}{
				ID: "inq_abc123",
				Attributes: struct {
					Status string `json:"status"`
				}{Status: "created"},
			},
		})
	}))
	defer srv.Close()

	c := New(Config{APIKey: "test-key", InquiryTemplateID: "itmpl_test"}, WithBaseURL(srv.URL))

	inquiry, err := c.CreateInquiry(context.Background(), "user-123")
	if err != nil {
		t.Fatalf("CreateInquiry() error = %v, want nil", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("request method = %q, want POST", gotMethod)
	}
	if gotPath != "/inquiries" {
		t.Errorf("request path = %q, want /inquiries", gotPath)
	}
	if gotAuth != "Bearer test-key" {
		t.Errorf("Authorization header = %q, want %q", gotAuth, "Bearer test-key")
	}
	if gotBody.Data.Attributes.InquiryTemplateID != "itmpl_test" {
		t.Errorf("request inquiry-template-id = %q, want itmpl_test", gotBody.Data.Attributes.InquiryTemplateID)
	}
	if gotBody.Data.Attributes.ReferenceID != "user-123" {
		t.Errorf("request reference-id = %q, want user-123", gotBody.Data.Attributes.ReferenceID)
	}

	if inquiry.ID != "inq_abc123" {
		t.Errorf("inquiry.ID = %q, want inq_abc123", inquiry.ID)
	}
	if inquiry.Status != "created" {
		t.Errorf("inquiry.Status = %q, want created", inquiry.Status)
	}
	wantURL := hostedFlowBaseURL + "?inquiry-id=inq_abc123"
	if inquiry.VerifyURL != wantURL {
		t.Errorf("inquiry.VerifyURL = %q, want %q", inquiry.VerifyURL, wantURL)
	}
}

func TestCreateInquiryReturnsErrorOnNonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(personaError{
			Errors: []struct {
				Title  string `json:"title"`
				Detail string `json:"detail"`
			}{{Title: "unauthorized", Detail: "invalid API key"}},
		})
	}))
	defer srv.Close()

	c := New(Config{APIKey: "wrong-key", InquiryTemplateID: "itmpl_test"}, WithBaseURL(srv.URL))

	_, err := c.CreateInquiry(context.Background(), "user-123")
	if err == nil {
		t.Fatal("CreateInquiry() error = nil, want a non-nil error for a 401 response")
	}
}

// sign is a test helper computing a valid Persona-Signature header value
// for a given body/secret/timestamp, mirroring VerifyWebhookSignature's own
// documented scheme (HMAC-SHA256 over "<timestamp>.<rawBody>", hex-encoded).
func sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + string(body)))
	return fmt.Sprintf("t=%s,v1=%s", timestamp, hex.EncodeToString(mac.Sum(nil)))
}

func TestVerifyWebhookSignature(t *testing.T) {
	c := New(Config{WebhookSecret: "whsec_test"})
	body := []byte(`{"data":{"attributes":{"name":"inquiry.approved"}}}`)

	t.Run("valid signature", func(t *testing.T) {
		header := sign("whsec_test", "1700000000", body)
		if !c.VerifyWebhookSignature(header, body) {
			t.Error("VerifyWebhookSignature() = false, want true for a correctly signed payload")
		}
	})

	t.Run("wrong secret", func(t *testing.T) {
		header := sign("whsec_wrong", "1700000000", body)
		if c.VerifyWebhookSignature(header, body) {
			t.Error("VerifyWebhookSignature() = true, want false for a signature made with the wrong secret")
		}
	})

	t.Run("tampered body", func(t *testing.T) {
		header := sign("whsec_test", "1700000000", body)
		tampered := []byte(`{"data":{"attributes":{"name":"inquiry.declined"}}}`)
		if c.VerifyWebhookSignature(header, tampered) {
			t.Error("VerifyWebhookSignature() = true, want false when the body doesn't match what was signed")
		}
	})

	t.Run("malformed header", func(t *testing.T) {
		if c.VerifyWebhookSignature("not-a-valid-header", body) {
			t.Error("VerifyWebhookSignature() = true, want false for a malformed header")
		}
	})

	t.Run("empty header", func(t *testing.T) {
		if c.VerifyWebhookSignature("", body) {
			t.Error("VerifyWebhookSignature() = true, want false for an empty header")
		}
	})

	t.Run("no webhook secret configured", func(t *testing.T) {
		unconfigured := New(Config{})
		header := sign("whsec_test", "1700000000", body)
		if unconfigured.VerifyWebhookSignature(header, body) {
			t.Error("VerifyWebhookSignature() = true, want false when this app has no webhook secret set")
		}
	})
}

func TestParseWebhookEvent(t *testing.T) {
	body := []byte(`{
		"data": {
			"attributes": {
				"name": "inquiry.approved",
				"payload": {
					"data": {
						"id": "inq_xyz789",
						"attributes": {
							"status": "approved",
							"reference-id": "user-456"
						}
					}
				}
			}
		}
	}`)

	event, err := ParseWebhookEvent(body)
	if err != nil {
		t.Fatalf("ParseWebhookEvent() error = %v, want nil", err)
	}
	if event.Name != "inquiry.approved" {
		t.Errorf("event.Name = %q, want inquiry.approved", event.Name)
	}
	if event.InquiryID != "inq_xyz789" {
		t.Errorf("event.InquiryID = %q, want inq_xyz789", event.InquiryID)
	}
	if event.ReferenceID != "user-456" {
		t.Errorf("event.ReferenceID = %q, want user-456", event.ReferenceID)
	}
	if event.Status != "approved" {
		t.Errorf("event.Status = %q, want approved", event.Status)
	}
}

func TestParseWebhookEventReturnsErrorOnMalformedJSON(t *testing.T) {
	_, err := ParseWebhookEvent([]byte("not json"))
	if err == nil {
		t.Fatal("ParseWebhookEvent() error = nil, want a non-nil error for malformed JSON")
	}
}
