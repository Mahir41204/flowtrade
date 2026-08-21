// Package persona implements a real identity-verification adapter against
// Persona's Inquiry API (https://docs.withpersona.com), mirroring
// internal/kyc/cashfree's "ready but not activated" pattern: PersonaAPIKey/
// PersonaInquiryTemplateID are unset in every environment today, which
// keeps Configured() false and handlers.SubmitKYC's existing self-attested,
// human-reviewed flow the only path a submission goes through until a real
// Persona account exists.
//
// Shaped differently from cashfree's single synchronous request/response
// check: a Persona inquiry is a multi-step flow (government ID upload +
// selfie/liveness match) the user completes on Persona's own hosted page,
// so this package only ever CREATES an inquiry and hands back a URL to
// send the user to -- the actual verification result arrives later via
// handlers.PersonaWebhook, asynchronously, once the user finishes it.
// Exactly like Cashfree, this is evidence for the human reviewer in
// handlers.ReviewKYC, never an auto-approve/auto-reject gate: nothing here
// changes Profile.KYCStatus on its own.
//
// Confidence note, matching cashfree's own doc comment and this codebase's
// general "ready but not activated" precedent: the endpoints, headers, and
// webhook-signature scheme below come from Persona's own published
// documentation (docs.withpersona.com, fetched 2026-08-21), not from a real
// Persona account -- there isn't one yet. Verify against a real sandbox
// account before trusting this in production, in particular: (1) whether
// Persona's generic government-ID verification template handles Indian
// documents (PAN/Aadhaar) well, or whether a custom template needs
// configuring in the Persona dashboard first, and (2) the exact hosted-flow
// redirect URL format (constructed here as best-effort from Persona's
// documented pattern, not confirmed against a live inquiry).
package persona

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNotConfigured mirrors cashfree.ErrNotConfigured's role for this
// package: returned whenever this app has no Persona credentials, so
// callers can tell "this vendor isn't wired up yet" apart from "the vendor
// call itself failed."
var ErrNotConfigured = errors.New("persona: api key/inquiry template not configured")

const (
	apiBaseURL = "https://api.withpersona.com/api/v1"
	// hostedFlowBaseURL is where a completed inquiry ID is redeemed into an
	// actual verification page for the user to complete -- see this
	// package's own doc comment on why the exact format isn't confirmed
	// against a live account yet.
	hostedFlowBaseURL = "https://withpersona.com/verify"
)

// Config is the subset of config.Config this adapter needs, passed in
// explicitly -- same shape and reasoning as cashfree.Config.
type Config struct {
	APIKey            string
	WebhookSecret     string
	InquiryTemplateID string
}

// Client is the Persona API client. Holds no per-user state -- one instance
// is shared process-wide, constructed once in cmd/api/main.go and
// referenced via the package-level Svc var, matching cashfree.Svc.
type Client struct {
	cfg        Config
	httpClient *http.Client
	baseURL    string
}

// Svc is the process-wide identity-verification client, initialized once in
// cmd/api/main.go. handlers.KYCHandler calls persona.Svc directly, matching
// this codebase's existing convention (database.DB, cashfree.Svc).
var Svc *Client

// Option configures a Client beyond Config -- currently only WithBaseURL,
// for tests (point at an httptest.Server instead of the real Persona host).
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

// Configured reports whether this app's Persona credentials are set --
// mirrors cashfree.Client.Configured.
func (c *Client) Configured() bool {
	return c.cfg.APIKey != "" && c.cfg.InquiryTemplateID != ""
}

// Inquiry is the subset of Persona's inquiry resource this app acts on.
type Inquiry struct {
	ID     string
	Status string
	// VerifyURL is where the user completes the inquiry -- open this in a
	// new tab/redirect them there. See this package's doc comment on why
	// the exact format isn't confirmed against a live account yet.
	VerifyURL string
}

type createInquiryRequest struct {
	Data struct {
		Attributes struct {
			InquiryTemplateID string `json:"inquiry-template-id"`
			ReferenceID       string `json:"reference-id"`
		} `json:"attributes"`
	} `json:"data"`
}

type inquiryResponse struct {
	Data struct {
		ID         string `json:"id"`
		Attributes struct {
			Status string `json:"status"`
		} `json:"attributes"`
	} `json:"data"`
}

type personaError struct {
	Errors []struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	} `json:"errors"`
}

// CreateInquiry starts a fresh identity-verification inquiry for one user.
// referenceID should be the user's own ID (string form) -- Persona's own
// "your internal identifier" field, so a webhook event can be matched back
// to the right profile without this app having to keep its own separate
// inquiry-ID-to-user-ID index (see handlers.PersonaWebhook, which looks the
// profile up by ReferenceID first and falls back to Inquiry.ID).
//
// Returns ErrNotConfigured (not an HTTP error) when this app has no Persona
// credentials -- callers should treat that as "this feature isn't
// available yet," not as a failed check.
func (c *Client) CreateInquiry(ctx context.Context, referenceID string) (*Inquiry, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}

	var req createInquiryRequest
	req.Data.Attributes.InquiryTemplateID = c.cfg.InquiryTemplateID
	req.Data.Attributes.ReferenceID = referenceID
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("persona: encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/inquiries", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("persona: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("persona: request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("persona: read response: %w", err)
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		var pErr personaError
		if jsonErr := json.Unmarshal(respBody, &pErr); jsonErr == nil && len(pErr.Errors) > 0 {
			return nil, fmt.Errorf("persona: %s: %s (%d)", pErr.Errors[0].Title, pErr.Errors[0].Detail, resp.StatusCode)
		}
		return nil, fmt.Errorf("persona: unexpected status %d: %s", resp.StatusCode, string(respBody))
	}

	var parsed inquiryResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("persona: decode response: %w", err)
	}

	return &Inquiry{
		ID:        parsed.Data.ID,
		Status:    parsed.Data.Attributes.Status,
		VerifyURL: hostedFlowBaseURL + "?inquiry-id=" + parsed.Data.ID,
	}, nil
}

// VerifyWebhookSignature checks a Persona-Signature header value
// ("t=<unix-ts>,v1=<hex-hmac>") against the raw request body, per Persona's
// documented scheme: HMAC-SHA256 over "<timestamp>.<rawBody>", keyed by the
// webhook secret, compared in constant time. Returns false (never panics)
// on any malformed header, missing secret, or mismatch.
func (c *Client) VerifyWebhookSignature(header string, rawBody []byte) bool {
	if c.cfg.WebhookSecret == "" {
		return false
	}
	var timestamp, signature string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			timestamp = v
		case "v1":
			signature = v
		}
	}
	if timestamp == "" || signature == "" {
		return false
	}

	mac := hmac.New(sha256.New, []byte(c.cfg.WebhookSecret))
	mac.Write([]byte(timestamp + "." + string(rawBody)))
	expected := hex.EncodeToString(mac.Sum(nil))

	return hmac.Equal([]byte(expected), []byte(signature))
}

// WebhookEvent is the subset of a Persona webhook payload this app acts on.
type WebhookEvent struct {
	Name        string // e.g. "inquiry.approved", "inquiry.declined", "inquiry.completed"
	InquiryID   string
	ReferenceID string
	Status      string
}

type webhookPayload struct {
	Data struct {
		Attributes struct {
			Name    string `json:"name"`
			Payload struct {
				Data struct {
					ID         string `json:"id"`
					Attributes struct {
						Status      string `json:"status"`
						ReferenceID string `json:"reference-id"`
					} `json:"attributes"`
				} `json:"data"`
			} `json:"payload"`
		} `json:"attributes"`
	} `json:"data"`
}

// ParseWebhookEvent decodes a verified webhook body -- call
// VerifyWebhookSignature first; this does no verification of its own.
func ParseWebhookEvent(rawBody []byte) (*WebhookEvent, error) {
	var parsed webhookPayload
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return nil, fmt.Errorf("persona: decode webhook payload: %w", err)
	}
	attrs := parsed.Data.Attributes
	return &WebhookEvent{
		Name:        attrs.Name,
		InquiryID:   attrs.Payload.Data.ID,
		ReferenceID: attrs.Payload.Data.Attributes.ReferenceID,
		Status:      attrs.Payload.Data.Attributes.Status,
	}, nil
}
