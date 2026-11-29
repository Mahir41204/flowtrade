// Package upstox implements the platform's second real broker adapter
// (backend/internal/broker.Broker), against Upstox's own published REST API
// (https://upstox.com/developer/api-documentation/). Added 2026-08-01,
// "ready but not activated": UpstoxClientID/Secret are unset in every
// environment until a real Upstox developer app exists, which keeps
// Configured() false and broker.RegisterStubs' placeholder authoritative
// for the "upstox" code until then -- see cmd/api/main.go's wiring, which
// mirrors motilaloswal's exactly.
//
// Unlike Motilal Oswal, Upstox's API is OAuth2/hosted-login only -- there is
// no direct-credentials ("Model B") flow to build, so this adapter only
// ever satisfies broker.HostedLoginBroker via the hosted path (auth.go).
// Login (the plain broker.Broker method) exists solely to satisfy the
// interface and always returns broker.ErrNotImplemented.
//
// Confidence note, in the same spirit as the motilaloswal package's own doc
// comment: every endpoint and field name here comes from Upstox's public
// API reference (fetched 2026-08-01), not from a real account -- there
// isn't one yet. The OAuth flow and Place/Cancel/Modify Order request
// shapes are documented with specific field names and were used as-is.
// Positions/Holdings/Funds response field names are Upstox's own documented
// names where confirmed; anywhere the reference was ambiguous, this uses
// defensive, case-insensitive lookups (extractField, mirroring
// motilaloswal's own) and logs the raw row at Debug on a miss, so a mismatch
// is easy to spot the first time this actually runs. Verify against a real
// sandbox/UAT response before trusting this for size in production. Upstox
// now publishes sandbox access for Place V3, Modify V3, and Cancel V3. The
// sandbox uses these same documented hosts with a sandbox app token, so this
// adapter exposes a separate, explicitly configured sandbox connection path.
// Other endpoints are not documented as sandbox-enabled and must not be
// assumed to work with the sandbox token.
package upstox

import (
	"bytes"
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// Two hosts: Upstox documents order placement/modification/cancellation as
// living on a dedicated low-latency host (api-hft.upstox.com), while every
// other endpoint (auth, quotes, candles, positions, holdings, funds, order
// book) is on the general api.upstox.com. Both are real, separately
// documented hosts, not a typo.
const (
	apiBaseURL   = "https://api.upstox.com"
	tradeBaseURL = "https://api-hft.upstox.com"
)

// Config is the subset of config.Config this adapter needs, passed in
// explicitly so this package has no dependency on the rest of the app --
// same shape and reasoning as motilaloswal.Config.
type Config struct {
	ClientID     string
	ClientSecret string
	// Environment is "production" (default) or "sandbox". Sandbox mode is
	// isolated to non-production deployments by config.LoadConfig.
	Environment string
	// SandboxAccessToken is issued to an Upstox sandbox app and must never be
	// a production OAuth token. It is used only for explicit sandbox sessions.
	SandboxAccessToken string
	// RedirectURI must exactly match what's registered in Upstox's own
	// developer dashboard -- see config.Config.UpstoxRedirectURI's doc
	// comment for the default this falls back to when unset.
	RedirectURI string
	// ProxyURL, same shape and purpose as motilaloswal.Config.ProxyURL: if
	// set, routes every request through an HTTP CONNECT proxy instead of
	// dialing Upstox directly, for a fixed outbound IP. Empty means dial
	// direct.
	ProxyURL string
}

// Client is the Upstox HTTP client. Holds no per-user state -- every user's
// Session threads through as a parameter, since one Client instance is
// shared process-wide (same design as motilaloswal.Client).
type Client struct {
	cfg        Config
	httpClient *http.Client

	instrumentsMu sync.Mutex
	instrumentsBy map[string]string // NSE trading symbol (upper) -> instrument_key
	instrumentsAt time.Time
}

func New(cfg Config) *Client {
	httpClient := &http.Client{Timeout: 15 * time.Second}
	if cfg.ProxyURL != "" {
		proxyURL, err := url.Parse(cfg.ProxyURL)
		if err != nil {
			// Same posture as motilaloswal.New's identical check: a
			// malformed proxy URL silently falling back to a direct
			// connection would defeat the whole reason it was set (presenting
			// a specific, allowlisted IP to Upstox), so this is loud.
			zap.L().Fatal("upstox: UPSTOX_PROXY_URL is set but not a valid URL", zap.Error(err))
		}
		httpClient.Transport = &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	}
	return &Client{cfg: cfg, httpClient: httpClient, instrumentsBy: make(map[string]string)}
}

func (c *Client) Code() string        { return "upstox" }
func (c *Client) DisplayName() string { return "Upstox" }

// Configured reports whether the selected Upstox environment has the
// credentials it requires: vendor OAuth credentials for production or a
// sandbox app token for sandbox.
func (c *Client) Configured() bool {
	if strings.EqualFold(c.cfg.Environment, "sandbox") {
		return c.cfg.SandboxAccessToken != ""
	}
	return c.cfg.ClientID != "" && c.cfg.ClientSecret != ""
}

// SandboxSession returns a session for an explicitly configured sandbox
// app token. Upstox sandbox tokens are documented as valid for 30 days; the
// one-day margin requires users to reconnect before its expiration.
func (c *Client) SandboxSession() (broker.Session, error) {
	if !strings.EqualFold(c.cfg.Environment, "sandbox") || c.cfg.SandboxAccessToken == "" {
		return broker.Session{}, broker.ErrNotConfigured
	}
	return broker.Session{
		Token:     c.cfg.SandboxAccessToken,
		ExpiresAt: time.Now().Add(29 * 24 * time.Hour),
		Extra:     map[string]string{"environment": "sandbox"},
	}, nil
}

// upstoxEnvelope is the standard response shape documented across Upstox's
// v2/v3 endpoints: {"status": "success"|"error", "data": {...}} on success,
// or an "errors" array on failure.
type upstoxEnvelope struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		ErrorCode string `json:"errorCode"`
		Message   string `json:"message"`
	} `json:"errors"`
}

// do issues an authenticated JSON request against baseURL+path. method
// determines whether body is sent as a JSON request body (POST/PUT) or
// ignored (GET/DELETE, where query params belong in path already).
func (c *Client) do(ctx context.Context, method, baseURL, path string, body any, session *broker.Session, extraHeaders map[string]string) (json.RawMessage, error) {
	if !c.Configured() {
		return nil, broker.ErrNotConfigured
	}
	if session == nil || session.Token == "" {
		return nil, broker.ErrTradingNotConfigured
	}
	if strings.EqualFold(c.cfg.Environment, "sandbox") && session.Extra["environment"] != "sandbox" {
		return nil, fmt.Errorf("upstox: refusing non-sandbox session in sandbox mode")
	}

	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("upstox: encoding request to %s: %w", path, err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("upstox: building request to %s: %w", path, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+session.Token)
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upstox: request to %s failed: %w", path, err)
	}
	defer res.Body.Close()

	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("upstox: reading response from %s: %w", path, err)
	}

	var env upstoxEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		zap.L().Debug("upstox: response did not match the standard envelope",
			zap.String("path", path), zap.ByteString("body", truncate(respBody, 500)))
		return nil, fmt.Errorf("upstox: decoding response from %s: %w", path, err)
	}
	if res.StatusCode >= 300 || !strings.EqualFold(env.Status, "success") {
		msg := "unknown error"
		if len(env.Errors) > 0 {
			msg = fmt.Sprintf("%s (%s)", env.Errors[0].Message, env.Errors[0].ErrorCode)
		}
		zap.L().Warn("upstox: request failed", zap.String("path", path),
			zap.Int("status", res.StatusCode), zap.String("message", msg))
		return nil, fmt.Errorf("upstox: %s failed: %s", path, msg)
	}
	return env.Data, nil
}

func truncate(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// extractField/extractString/extractFloat mirror motilaloswal's identically
// named helpers -- same case-insensitive defensive lookup, used wherever
// this package's confidence in an exact response field name is lower than
// the documented Place/Modify/Cancel Order request shapes.
func extractField(obj map[string]any, candidates ...string) (any, bool) {
	lower := make(map[string]any, len(obj))
	for k, v := range obj {
		lower[strings.ToLower(k)] = v
	}
	for _, c := range candidates {
		if v, ok := lower[strings.ToLower(c)]; ok {
			return v, true
		}
	}
	return nil, false
}

func extractString(obj map[string]any, candidates ...string) string {
	v, ok := extractField(obj, candidates...)
	if !ok {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func extractFloat(obj map[string]any, candidates ...string) float64 {
	v, ok := extractField(obj, candidates...)
	if !ok {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return t
	case string:
		var f float64
		fmt.Sscanf(t, "%f", &f)
		return f
	default:
		return 0
	}
}
