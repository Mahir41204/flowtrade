// Package razorpay implements a real recurring-subscription adapter against
// Razorpay's Subscriptions API (https://razorpay.com/docs/api/payments/subscriptions/),
// mirroring internal/kyc/cashfree and internal/kyc/persona's "ready but not
// activated" pattern: RazorpayKeyID/Secret/PlanID are unset in every
// environment today, which keeps Configured() false until a real Razorpay
// account and a Plan (created once, by hand, in the Razorpay dashboard --
// there is no API call in this package to create one, matching how
// PersonaInquiryTemplateID also assumes dashboard setup happened first)
// exist.
//
// This is the payment gateway SPEC.md's Phase 2 growth-plan bullet calls
// for -- gates continued paper-trial access once the 7-day/strategy-count/
// trade-count caps are hit (see internal/billing's trial-limit logic,
// which reads Subscription.Status from this package's webhook results, not
// from this package directly).
//
// Confidence note, matching cashfree/persona's own precedent: the
// endpoint, auth scheme, and webhook shapes below come from Razorpay's own
// published documentation (fetched 2026-08-21), not from a real account --
// there isn't one yet. Verify against a real test-mode account before
// trusting this in production; Razorpay's test mode is available
// immediately on signup; no business verification is required to get test
// API keys and place a test subscription.
package razorpay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrNotConfigured mirrors cashfree.ErrNotConfigured/persona.ErrNotConfigured's
// role: returned whenever this app has no Razorpay credentials/plan, so
// callers can tell "this vendor isn't wired up yet" apart from "the vendor
// call itself failed."
var ErrNotConfigured = errors.New("razorpay: key id/secret/plan not configured")

const apiBaseURL = "https://api.razorpay.com/v1"

// totalBillingCycles is set high enough to functionally mean "until
// cancelled" -- Razorpay's Subscriptions API requires a fixed total_count
// (number of billing cycles), there is no "indefinite" value. 120 monthly
// cycles is 10 years; a real cancellation (customer-initiated or admin-
// initiated) ends billing long before this would ever matter.
const totalBillingCycles = 120

// Config is the subset of config.Config this adapter needs, passed in
// explicitly -- same shape and reasoning as cashfree.Config/persona.Config.
type Config struct {
	KeyID         string
	KeySecret     string
	WebhookSecret string
	// PlanID is created once, by hand, in the Razorpay dashboard (Settings
	// > Subscriptions > Plans) -- this package only ever references it, it
	// never creates one.
	PlanID string
}

// Client is the Razorpay Subscriptions API client. Holds no per-user state
// -- one instance is shared process-wide, constructed once in cmd/api/main.go
// and referenced via the package-level Svc var, matching cashfree.Svc/persona.Svc.
type Client struct {
	cfg        Config
	httpClient *http.Client
	baseURL    string
}

// Svc is the process-wide billing client, initialized once in
// cmd/api/main.go.
var Svc *Client

type Option func(*Client)

func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = baseURL }
}

func New(cfg Config, opts ...Option) *Client {
	c := &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		baseURL:    apiBaseURL,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Configured reports whether this app's Razorpay credentials AND a plan ID
// are set -- mirrors cashfree.Client.Configured/persona.Client.Configured.
func (c *Client) Configured() bool {
	return c.cfg.KeyID != "" && c.cfg.KeySecret != "" && c.cfg.PlanID != ""
}

// Subscription is the subset of Razorpay's subscription resource this app
// acts on.
type Subscription struct {
	ID     string
	Status string
	// ShortURL is the hosted checkout link Razorpay returns when
	// customer_notify is set -- open this in a new tab/redirect the user
	// there to authorize the subscription. See this package's own doc
	// comment on why this isn't confirmed against a live account yet.
	ShortURL string
}

type createSubscriptionRequest struct {
	PlanID         string            `json:"plan_id"`
	TotalCount     int               `json:"total_count"`
	CustomerNotify int               `json:"customer_notify"`
	Notes          map[string]string `json:"notes"`
}

type subscriptionResponse struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	ShortURL string `json:"short_url"`
}

type razorpayError struct {
	Error struct {
		Description string `json:"description"`
		Code        string `json:"code"`
	} `json:"error"`
}

// CreateSubscription starts a fresh Razorpay subscription for one user.
// userID is stamped into the subscription's notes (Razorpay's own "attach
// your own metadata" field) so a later webhook event can be matched back
// to the right profile without this app keeping its own separate
// subscription-ID-to-user-ID index -- see handlers.RazorpaySubscriptionWebhook,
// which reads it back out.
//
// Returns ErrNotConfigured (not an HTTP error) when this app has no
// Razorpay credentials/plan -- callers should treat that as "billing isn't
// available yet," not as a failed check.
func (c *Client) CreateSubscription(ctx context.Context, userID string) (*Subscription, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}

	body, err := json.Marshal(createSubscriptionRequest{
		PlanID: c.cfg.PlanID, TotalCount: totalBillingCycles, CustomerNotify: 1,
		Notes: map[string]string{"user_id": userID},
	})
	if err != nil {
		return nil, fmt.Errorf("razorpay: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/subscriptions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("razorpay: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// Basic Auth, key_id as username, key_secret as password -- Razorpay's
	// documented scheme, distinct from Cashfree's x-client-id/x-client-secret
	// headers and Persona's Bearer token.
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(c.cfg.KeyID+":"+c.cfg.KeySecret)))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("razorpay: request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("razorpay: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		var rErr razorpayError
		if jsonErr := json.Unmarshal(respBody, &rErr); jsonErr == nil && rErr.Error.Description != "" {
			return nil, fmt.Errorf("razorpay: %s (%d, code=%s)", rErr.Error.Description, resp.StatusCode, rErr.Error.Code)
		}
		return nil, fmt.Errorf("razorpay: unexpected status %d: %s", resp.StatusCode, string(respBody))
	}

	var parsed subscriptionResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("razorpay: decode response: %w", err)
	}

	return &Subscription{ID: parsed.ID, Status: parsed.Status, ShortURL: parsed.ShortURL}, nil
}

// VerifyWebhookSignature checks an X-Razorpay-Signature header value
// against the raw request body, per Razorpay's documented scheme:
// HMAC-SHA256 (hex) over the raw body, keyed by the webhook secret set in
// the Razorpay dashboard -- simpler than Persona's timestamp-based scheme,
// no "t=/v1=" wrapper, just the hex digest directly. Compared in constant
// time. Returns false (never panics) on an empty secret or a mismatch.
func (c *Client) VerifyWebhookSignature(rawBody []byte, signature string) bool {
	if c.cfg.WebhookSecret == "" || signature == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(c.cfg.WebhookSecret))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

// WebhookEvent is the subset of a Razorpay webhook payload this app acts
// on -- Razorpay's own envelope shape: {"event": "...", "payload":
// {"subscription": {"entity": {...}}}}.
type WebhookEvent struct {
	Name           string // e.g. "subscription.activated", "subscription.charged", "subscription.cancelled"
	SubscriptionID string
	Status         string
	UserID         string // from the subscription's notes.user_id, set at CreateSubscription time
}

type webhookPayload struct {
	Event   string `json:"event"`
	Payload struct {
		Subscription struct {
			Entity struct {
				ID     string            `json:"id"`
				Status string            `json:"status"`
				Notes  map[string]string `json:"notes"`
			} `json:"entity"`
		} `json:"subscription"`
	} `json:"payload"`
}

// ParseWebhookEvent decodes a verified webhook body -- call
// VerifyWebhookSignature first; this does no verification of its own.
func ParseWebhookEvent(rawBody []byte) (*WebhookEvent, error) {
	var parsed webhookPayload
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, fmt.Errorf("razorpay: decode webhook payload: %w", err)
	}
	entity := parsed.Payload.Subscription.Entity
	return &WebhookEvent{
		Name: parsed.Event, SubscriptionID: entity.ID, Status: entity.Status,
		UserID: entity.Notes["user_id"],
	}, nil
}
