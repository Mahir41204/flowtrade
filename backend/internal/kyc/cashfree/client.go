// Package cashfree implements a real PAN-verification adapter against
// Cashfree Payments' published Verification Suite API
// (https://www.cashfree.com/docs/api-reference/vrs/v2/pan/verify-pan-sync),
// mirroring internal/broker/upstox's "ready but not activated" pattern:
// CashfreeClientID/Secret are unset in every environment until a real
// Cashfree merchant account exists, which keeps Configured() false and
// handlers.SubmitKYC's existing manual-review flow the only path a
// submission goes through until then. See internal/config/config.go's
// CashfreeClientID doc comment for the env vars and the boot-time warning
// this app already emits once they're set but incomplete.
//
// This exists to make KYC review evidence-based rather than purely
// self-attested: SubmitKYC still records exactly what the user typed and
// still requires a human decision (see handlers.ReviewKYC) -- nothing here
// auto-approves or auto-rejects an account. What changes is that the
// reviewer sees whether the PAN itself is real/active and whether the name
// on it matches what the user typed, instead of taking the submission on
// faith alone.
//
// Confidence note, in the same spirit as the upstox/motilaloswal packages'
// own doc comments: the endpoint, headers, and both request/response field
// names below come from Cashfree's own public API reference (fetched
// 2026-08-04), not from a real merchant account -- there isn't one yet.
// Verify against a real sandbox response before trusting this in
// production; the sandbox and production hosts differ only by domain
// (sandbox.cashfree.com vs api.cashfree.com), so that first real check
// costs nothing but a sandbox signup.
package cashfree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNotConfigured mirrors broker.ErrNotConfigured's role for this package:
// returned by VerifyPAN whenever CashfreeClientID/Secret aren't set, so
// callers can tell "this vendor isn't wired up yet" apart from "the vendor
// call itself failed."
var ErrNotConfigured = errors.New("cashfree: client id/secret not configured")

const (
	sandboxBaseURL    = "https://sandbox.cashfree.com/verification"
	productionBaseURL = "https://api.cashfree.com/verification"
	// apiVersion is sent as x-api-version on every call -- Cashfree's docs
	// recommend pinning this rather than floating on whatever "latest"
	// resolves to, so a vendor-side default change can't silently alter this
	// app's request/response shape underneath it.
	apiVersion = "2022-10-26"
)

// Config is the subset of config.Config this adapter needs, passed in
// explicitly so this package has no dependency on the rest of the app --
// same shape and reasoning as upstox.Config/motilaloswal.Config.
type Config struct {
	ClientID     string
	ClientSecret string
	// Environment: "sandbox" or "production" (case-insensitive). Anything
	// other than exactly "production" is treated as sandbox -- see
	// config.LoadConfig's CashfreeEnvironment default, which is "sandbox"
	// unless explicitly overridden, the safer default for a vendor whose
	// wrong host can't place a trade but can still hit a paying merchant
	// account.
	Environment string
}

// Client is the Cashfree Verification Suite HTTP client. Holds no per-user
// state -- one instance is shared process-wide (same design as
// upstox.Client/motilaloswal.Client), constructed once in cmd/api/main.go
// and referenced via the package-level Svc var, matching
// livemarket.Svc's convention.
type Client struct {
	cfg        Config
	httpClient *http.Client
	baseURL    string
}

// Svc is the process-wide PAN-verification client, initialized once in
// cmd/api/main.go. handlers.SubmitKYC calls cashfree.Svc.VerifyPAN directly,
// matching this codebase's existing convention (database.DB,
// livemarket.Svc) rather than dependency-injecting it into every handler.
var Svc *Client

// Option configures a Client beyond Config -- currently only WithBaseURL,
// which exists for tests (point at an httptest.Server instead of a real
// Cashfree host) rather than any production need.
type Option func(*Client)

// WithBaseURL overrides the sandbox/production host Environment would
// otherwise select. Test-only in practice: production wiring
// (cmd/api/main.go) never sets this, since Environment already fully
// determines the right real host.
func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = baseURL }
}

func New(cfg Config, opts ...Option) *Client {
	baseURL := sandboxBaseURL
	if strings.EqualFold(cfg.Environment, "production") {
		baseURL = productionBaseURL
	}
	c := &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		baseURL:    baseURL,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Configured reports whether this app's Cashfree merchant credentials are
// set -- mirrors upstox.Client.Configured/motilaloswal.Client.Configured.
func (c *Client) Configured() bool {
	return c.cfg.ClientID != "" && c.cfg.ClientSecret != ""
}

// VerifyPANResult is the subset of Cashfree's response this app actually
// acts on. Deliberately excludes registered_name/name_pan_card/father_name:
// those are the Income Tax Department's own record of the person's name,
// which is sensitive personal data this app has no independent need to
// store or display verbatim -- NameMatch already tells a reviewer whether
// the user-provided name matches without persisting a second copy of a
// government record alongside it. See models.Profile's PANVerification*
// fields, which store exactly this result and nothing more.
type VerifyPANResult struct {
	// Valid reports whether Cashfree considers this PAN real and active
	// (Cashfree's own "valid" boolean, corroborated by PANStatus below).
	Valid bool
	// PANStatus is Cashfree's own status string: VALID, INVALID, DELETED,
	// or DEACTIVATED.
	PANStatus string
	// NameMatch is Cashfree's fuzzy-match verdict between the name supplied
	// and the name on record: DIRECT_MATCH, GOOD_PARTIAL_MATCH,
	// MODERATE_PARTIAL_MATCH, POOR_PARTIAL_MATCH, or NO_MATCH.
	NameMatch string
	// Message is Cashfree's own human-readable status message, shown to the
	// admin reviewer as-is.
	Message string
}

type verifyPANRequest struct {
	PAN  string `json:"pan"`
	Name string `json:"name,omitempty"`
}

// verifyPANResponse mirrors Cashfree's documented success shape. Only the
// fields VerifyPANResult actually surfaces are decoded -- the rest
// (reference_id, aadhaar_seeding_status, registered_name, father_name, ...)
// are accepted but dropped, not stored (see VerifyPANResult's doc comment).
type verifyPANResponse struct {
	Valid           bool   `json:"valid"`
	PANStatus       string `json:"pan_status"`
	NameMatchResult string `json:"name_match_result"`
	Message         string `json:"message"`
}

// cashfreeError mirrors the {message, code, type} shape Cashfree's docs
// describe for every non-2xx response.
type cashfreeError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
	Type    string `json:"type"`
}

// VerifyPAN checks a single PAN against Cashfree's real-time (sync)
// verification endpoint. name is optional -- an empty string still verifies
// the PAN itself, just without a name-match verdict.
//
// Returns ErrNotConfigured (not an HTTP error) when this app has no
// Cashfree credentials -- callers should treat that as "skip verification,"
// not as a failed check, since SubmitKYC's manual-review flow must keep
// working identically whether or not a vendor is wired in.
func (c *Client) VerifyPAN(ctx context.Context, pan, name string) (*VerifyPANResult, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}

	body, err := json.Marshal(verifyPANRequest{PAN: pan, Name: name})
	if err != nil {
		return nil, fmt.Errorf("cashfree: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/pan", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("cashfree: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-client-id", c.cfg.ClientID)
	req.Header.Set("x-client-secret", c.cfg.ClientSecret)
	req.Header.Set("x-api-version", apiVersion)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cashfree: request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("cashfree: read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var cfErr cashfreeError
		if jsonErr := json.Unmarshal(respBody, &cfErr); jsonErr == nil && cfErr.Message != "" {
			return nil, fmt.Errorf("cashfree: %s (%d, code=%s, type=%s)", cfErr.Message, resp.StatusCode, cfErr.Code, cfErr.Type)
		}
		return nil, fmt.Errorf("cashfree: unexpected status %d: %s", resp.StatusCode, string(respBody))
	}

	var parsed verifyPANResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("cashfree: decode response: %w", err)
	}

	return &VerifyPANResult{
		Valid:     parsed.Valid,
		PANStatus: parsed.PANStatus,
		NameMatch: parsed.NameMatchResult,
		Message:   parsed.Message,
	}, nil
}
