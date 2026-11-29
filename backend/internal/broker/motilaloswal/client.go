// Package motilaloswal implements the platform's Motilal Oswal broker
// adapter (backend/internal/broker.Broker), against the actual documented
// API in docs/motilal-oswal-openapi-reference.md (Motilal Oswal's own
// proprietary REST API -- not an XTS/Symphony-framework broker, despite
// that being a reasonable first guess for an Indian discount broker).
//
// Every call except login requires a per-user session (authtoken +
// accesstoken from a completed login) -- there is no server-wide,
// credential-free market data path the way internal/livemarket has for
// TwelveData. One app key/secret pair is issued to this app as a vendor
// (MOTILAL_APP_KEY/SECRET); userid/password/2FA(DOB)/TOTP secret are
// per-user, captured through the Connect flow and stored encrypted (see
// models.BrokerCredential) -- never in env vars.
//
// Confidence note: login (authdirectapi + getaccesstoken) and place-order
// have documented request fields and are implemented with reasonable
// confidence. Positions/holdings/balance/order-book/cancel-order and the
// scrip master's exact response field names are NOT fully specified in the
// reference doc -- those are implemented with defensive, case-insensitive
// field matching (see extractField in marketdata.go/trading.go) and log the
// raw response via zap.Debug on a parse miss, so a mismatch is easy to spot
// and fix locally the first time this runs against a real account.
package motilaloswal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flowtrade/internal/broker"
	"flowtrade/internal/crypto"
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

const (
	baseURLProduction = "https://openapi.motilaloswal.com"
	baseURLUAT        = "https://openapi.motilaloswaluat.com"
)

// Config is the subset of config.Config this adapter needs, passed in
// explicitly so this package has no dependency on the rest of the app.
type Config struct {
	AppKey      string
	AppSecret   string
	Environment string // "uat" (default) or "production"
	// ClientIP/ClientDeviceID populate the ClientLocalIp/ClientPublicIp/
	// MacAddress headers (see commonHeaders). Empty in any deployment that
	// hasn't configured MO_CLIENT_IP/MO_CLIENT_DEVICE_ID -- config.go
	// refuses to start in production without them, but leaves UAT to run
	// on the honest placeholder these fall back to.
	ClientIP       string
	ClientDeviceID string
	// ProxyURL, if set, routes every request this client makes through an
	// HTTP CONNECT proxy instead of dialing openapi.motilaloswal.com
	// directly -- e.g. "http://user:token@1.2.3.4:8443". This exists
	// specifically so a deployment on a host with no static outbound IP
	// (Cloudflare Containers, Render's free/default tier) can still present
	// a fixed, MO_CLIENT_IP-matching source address: MO's own API traffic
	// alone routes through a small dedicated relay with a real static IP,
	// while every other outbound call this app makes (Supabase, Yahoo
	// Finance) stays direct. Empty means dial MO directly, same as before
	// this field existed.
	ProxyURL string
}

// Client is the Motilal Oswal HTTP client. It holds no per-user state --
// every user's Session is threaded through as a parameter (see broker.go's
// interface) since one Client instance is shared process-wide.
type Client struct {
	cfg        Config
	baseURL    string
	httpClient *http.Client

	scripMu sync.Mutex
	scripBy map[string]scripEntry // bare NSE symbol -> resolved scrip
	scripAt time.Time
}

type scripEntry struct {
	Exchange    string
	SymbolToken string
	TickSize    float64
}

const scripMasterTTL = 12 * time.Hour

func New(cfg Config) *Client {
	baseURL := baseURLUAT
	if strings.EqualFold(cfg.Environment, "production") {
		baseURL = baseURLProduction
	}
	httpClient := &http.Client{Timeout: 15 * time.Second}
	if cfg.ProxyURL != "" {
		proxyURL, err := url.Parse(cfg.ProxyURL)
		if err != nil {
			// Same posture as the MO_CLIENT_IP fail-fast this pairs with --
			// a malformed proxy URL silently falling back to a direct
			// connection would defeat the whole reason ProxyURL was set in
			// the first place (presenting a specific, allowlisted IP to
			// MO), so this is loud rather than a warning.
			zap.L().Fatal("motilaloswal: MOTILAL_PROXY_URL is set but not a valid URL", zap.Error(err))
		}
		httpClient.Transport = &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	}
	return &Client{
		cfg:        cfg,
		baseURL:    baseURL,
		httpClient: httpClient,
		scripBy:    make(map[string]scripEntry),
	}
}

func (c *Client) Code() string        { return "motilal_oswal" }
func (c *Client) DisplayName() string { return "Motilal Oswal" }

// Configured reports whether this app's vendor-level credentials are set.
func (c *Client) Configured() bool {
	return c.cfg.AppKey != "" && c.cfg.AppSecret != ""
}

// moEnvelope is the standard response shape documented for every endpoint:
// { "status": "SUCCESS", "message": "...", "errorcode": "", "data": {} }
type moEnvelope struct {
	Status    string          `json:"status"`
	Message   string          `json:"message"`
	ErrorCode string          `json:"errorcode"`
	Data      json.RawMessage `json:"data"`
}

// commonHeaders builds the header set documented as required on every call.
// session may be nil (the login call itself has no session yet). Client
// IP/device identity come from config.AppConfig.MOClientIP/MOClientDeviceID
// (see this package's Config.ClientIP/ClientDeviceID doc comment) -- flagged
// in docs/motilal-oswal-openapi-reference.md as thin on enforcement
// specifics; adjust here first if MO's server starts rejecting these.
//
// Confirmed live: MacAddress must be SHAPED like a MAC address
// (XX:XX:XX:XX:XX:XX), not merely non-empty -- an arbitrary hex string or
// UUID passes the config.go presence check but gets rejected by MO's
// actual API with "MacAddress is Invalid In Header Parameter (code
// MO2008)". See config.go's MOClientDeviceID doc comment for how to
// generate a correctly-shaped one.
func (c *Client) commonHeaders(session *broker.Session) http.Header {
	clientIP := c.cfg.ClientIP
	if clientIP == "" {
		clientIP = "127.0.0.1"
	}
	deviceID := c.cfg.ClientDeviceID
	if deviceID == "" {
		deviceID = "00:00:00:00:00:00"
	}

	h := http.Header{}
	h.Set("Accept", "application/json")
	h.Set("Content-Type", "application/json")
	// MO's server validates this against a specific expected format --
	// "FlowTrade/1.0" was rejected live with MO2004 ("UserAgent is Invalid
	// In Header Parameter"). Matching their own documented example value
	// exactly, since the validation rule itself isn't documented.
	h.Set("User-Agent", "MOSL/V.1.1.0")
	h.Set("ApiKey", c.cfg.AppKey)
	h.Set("apisecretkey", c.cfg.AppSecret)
	h.Set("ClientLocalIp", clientIP)
	h.Set("ClientPublicIp", clientIP)
	h.Set("MacAddress", deviceID)
	h.Set("SourceId", "WEB")
	h.Set("vendorinfo", "FlowTrade")
	h.Set("osname", "Linux")
	h.Set("osversion", "1.0")
	h.Set("devicemodel", "Server")
	h.Set("manufacturer", "FlowTrade")
	h.Set("productname", "FlowTrade")
	h.Set("productversion", "1.0")
	h.Set("installedappid", "flowtrade-backend")
	h.Set("browsername", "FlowTrade-Backend")
	h.Set("browserversion", "1.0")
	if session != nil {
		h.Set("Authorization", session.Token)
		if at, ok := session.Extra["accesstoken"]; ok {
			h.Set("accesstoken", at)
		}
	}
	return h
}

func (c *Client) do(ctx context.Context, path string, body map[string]any, session *broker.Session) (json.RawMessage, error) {
	data, _, err := c.doRaw(ctx, path, body, session)
	return data, err
}

// doObject decodes a response into one flat map, preferring the documented
// `data` object but falling back to the envelope's own top-level fields.
// MO's login endpoints (authdirectapi, getaccesstoken) return their tokens
// directly on the envelope with no `data` member at all -- verified live,
// where an authdirectapi response came back as
// {"status":"ERROR","message":"...","errorcode":"MO1001","AuthToken":"",
// "isAuthTokenVerified":"FALSE"}. Reading only `data` there fails with
// "unexpected end of JSON input", so any endpoint whose response shape is
// uncertain should go through this rather than do().
func (c *Client) doObject(ctx context.Context, path string, body map[string]any, session *broker.Session) (map[string]any, error) {
	data, raw, err := c.doRaw(ctx, path, body, session)
	if err != nil {
		return nil, err
	}

	if len(data) > 0 {
		obj := map[string]any{}
		if err := json.Unmarshal(data, &obj); err == nil && len(obj) > 0 {
			return obj, nil
		}
	}

	obj := map[string]any{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		zap.L().Debug("motilaloswal: response was neither a data object nor a flat envelope",
			zap.String("path", path), zap.ByteString("body", redactedBody(path, raw)))
		return nil, fmt.Errorf("motilaloswal: decoding response from %s: %w", path, err)
	}
	return obj, nil
}

func (c *Client) doRaw(ctx context.Context, path string, body map[string]any, session *broker.Session) (json.RawMessage, []byte, error) {
	if !c.Configured() {
		return nil, nil, broker.ErrNotConfigured
	}

	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, fmt.Errorf("motilaloswal: encoding request: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, reader)
	if err != nil {
		return nil, nil, fmt.Errorf("motilaloswal: building request: %w", err)
	}
	req.Header = c.commonHeaders(session)

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("motilaloswal: request to %s failed: %w", path, err)
	}
	defer res.Body.Close()

	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("motilaloswal: reading response from %s: %w", path, err)
	}

	if res.StatusCode >= 300 {
		zap.L().Warn("motilaloswal: non-2xx response",
			zap.String("path", path), zap.Int("status", res.StatusCode),
			zap.ByteString("body", redactedBody(path, respBody)))
		return nil, nil, fmt.Errorf("motilaloswal: %s returned status %d", path, res.StatusCode)
	}

	var env moEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		zap.L().Debug("motilaloswal: response did not match the standard envelope",
			zap.String("path", path), zap.ByteString("body", redactedBody(path, respBody)))
		return nil, nil, fmt.Errorf("motilaloswal: decoding response from %s: %w", path, err)
	}
	if !strings.EqualFold(env.Status, "SUCCESS") {
		return nil, nil, fmt.Errorf("motilaloswal: %s failed: %s (code %s)", path, env.Message, env.ErrorCode)
	}
	return env.Data, respBody, nil
}

func truncate(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// sensitiveResponsePaths are endpoints whose response body can carry a
// session/auth token -- these are never logged even truncated, since a
// malformed-response failure is exactly the case where the body might
// contain a token under a field name this client doesn't recognize.
var sensitiveResponsePaths = []string{"login", "accesstoken", "authdirectapi", "getprofile"}

// redactedBody returns b unchanged for logging unless path looks like an
// auth/session endpoint, in which case it returns a fixed placeholder --
// see sensitiveResponsePaths.
func redactedBody(path string, b []byte) []byte {
	lower := strings.ToLower(path)
	for _, p := range sensitiveResponsePaths {
		if strings.Contains(lower, p) {
			return []byte(fmt.Sprintf("[redacted -- %d bytes from a session/auth endpoint]", len(b)))
		}
	}
	return truncate(b, 500)
}

// hashPassword implements the documented password field:
// SHA256(password + apikey), hex-encoded.
func hashPassword(password, appKey string) string {
	sum := sha256.Sum256([]byte(password + appKey))
	return hex.EncodeToString(sum[:])
}

// generateTOTP computes a login code from the base32 secret MO's 2FA setup
// gives you (e.g. shown as a QR code's manual-entry key). RFC 6238 itself
// now lives in internal/crypto.TOTPCode, shared with platform-login MFA
// (see handlers.AuthHandler.EnrollMFA) rather than implemented twice.
func generateTOTP(secretBase32 string) (string, error) {
	code, err := crypto.TOTPCode(secretBase32, time.Now())
	if err != nil {
		return "", fmt.Errorf("motilaloswal: %w", err)
	}
	return code, nil
}

// extractField looks up the first present key in obj, tried
// case-insensitively (response field casing isn't fully documented for
// several endpoints -- see the package doc comment).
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

func hasField(obj map[string]any, name string) bool {
	_, ok := extractField(obj, name)
	return ok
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
		// Not %v: every JSON number decodes to float64, and %v renders a
		// large one in scientific notation ("2.6038506076e+10"), which is
		// useless as a scrip token / order id.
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
