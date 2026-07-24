// Package motilaloswal implements the platform's Motilal Oswal broker
// adapter (backend/internal/broker.Broker). Motilal Oswal's OpenAPI is
// built on Symphony Fintech's XTS framework, which splits credentials into
// two independent pairs:
//
//   - Market Data API (appKey/secretKey): read-only quotes, candles, and
//     the instrument master. This is what MOTILAL_APP_KEY/MOTILAL_APP_SECRET
//     authenticate against.
//   - Interactive API (a separate appKey/secretKey pair): everything
//     account-shaped -- orders, positions, holdings, balance. See trading.go.
//
// IMPORTANT: the exact endpoint paths, request/response field names, and
// instrument-master column layout below follow the standard, publicly
// documented XTS API shape used across most white-label brokers on this
// framework. Motilal Oswal's specific deployment may differ in minor ways
// (an extra field, a renamed key). Everything network-facing lives in this
// package so a correction stays localized -- verify against your MO
// developer portal docs/Postman collection the first time this runs
// against a real account, and check the zap.Debug logs this client emits
// (raw login response, first instrument-master line) if something 404s or
// fails to parse.
package motilaloswal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"ruleforge/internal/broker"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// Config is the subset of config.Config this adapter needs, passed in
// explicitly (rather than importing internal/config) so this package has
// no dependency on the rest of the app and can be unit tested standalone.
type Config struct {
	BaseURL              string
	AppKey               string
	AppSecret            string
	InteractiveAPIKey    string
	InteractiveAPISecret string
	ClientCode           string
}

// Client is the Motilal Oswal (XTS) HTTP client. It holds both the market
// data session (always attempted when AppKey/AppSecret are set) and the
// interactive/trading session (only attempted when InteractiveAPIKey/Secret
// are set -- see trading.go).
type Client struct {
	cfg        Config
	httpClient *http.Client

	mdMu     sync.Mutex
	mdToken  string
	mdExpiry time.Time

	instrMu    sync.Mutex
	instrBySym map[string]instrument // bare NSE symbol -> resolved instrument
	instrAt    time.Time

	interactiveMu           sync.Mutex
	interactiveSessionToken string
	interactiveExpiry       time.Time
}

type instrument struct {
	ExchangeSegment int
	InstrumentID    string
}

// instrumentMasterTTL controls how often the (large) instrument master is
// re-fetched. It changes only when new symbols list/delist, so a long TTL
// is appropriate -- this is not price data.
const instrumentMasterTTL = 12 * time.Hour

// mdSessionTTL is conservative on purpose: XTS market-data tokens are
// typically valid for a full trading day, but re-login is cheap and this
// avoids depending on an exact, unconfirmed expiry.
const mdSessionTTL = 6 * time.Hour

func New(cfg Config) *Client {
	return &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 15 * time.Second},
		instrBySym: make(map[string]instrument),
	}
}

// Configured reports whether market data credentials are present at all.
func (c *Client) Configured() bool {
	return c.cfg.BaseURL != "" && c.cfg.AppKey != "" && c.cfg.AppSecret != ""
}

type xtsEnvelope struct {
	Type        string          `json:"type"`
	Code        string          `json:"code"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
}

func (c *Client) do(ctx context.Context, method, path string, body any, authToken string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("motilaloswal: encoding request: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.cfg.BaseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if authToken != "" {
		// XTS's convention: the session token goes in the Authorization
		// header with no "Bearer " prefix.
		req.Header.Set("Authorization", authToken)
	}

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: request to %s failed: %w", path, err)
	}
	defer res.Body.Close()

	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: reading response from %s: %w", path, err)
	}

	if res.StatusCode >= 300 {
		zap.L().Warn("motilaloswal: non-2xx response",
			zap.String("path", path), zap.Int("status", res.StatusCode),
			zap.ByteString("body", truncate(respBody, 500)))
		return nil, fmt.Errorf("motilaloswal: %s returned status %d", path, res.StatusCode)
	}

	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err == nil && env.Type == "error" {
		return nil, fmt.Errorf("motilaloswal: %s (code %s)", env.Description, env.Code)
	}

	return respBody, nil
}

func truncate(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// marketDataToken returns a valid Market Data API session token, logging in
// (or re-logging in, if expired) as needed.
func (c *Client) marketDataToken(ctx context.Context) (string, error) {
	if !c.Configured() {
		return "", broker.ErrNotConfigured
	}

	c.mdMu.Lock()
	defer c.mdMu.Unlock()

	if c.mdToken != "" && time.Now().Before(c.mdExpiry) {
		return c.mdToken, nil
	}

	loginBody := map[string]string{
		"appKey":    c.cfg.AppKey,
		"secretKey": c.cfg.AppSecret,
		"source":    "WebAPI",
	}
	respBody, err := c.do(ctx, http.MethodPost, "/apimarketdata/auth/login", loginBody, "")
	if err != nil {
		return "", fmt.Errorf("motilaloswal: market data login: %w", err)
	}

	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		zap.L().Debug("motilaloswal: unexpected login response shape", zap.ByteString("body", truncate(respBody, 500)))
		return "", fmt.Errorf("motilaloswal: decoding market data login response: %w", err)
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil || result.Token == "" {
		zap.L().Debug("motilaloswal: login result missing token", zap.ByteString("result", env.Result))
		return "", fmt.Errorf("motilaloswal: market data login response had no token")
	}

	c.mdToken = result.Token
	c.mdExpiry = time.Now().Add(mdSessionTTL)
	zap.L().Info("motilaloswal: market data session established")
	return c.mdToken, nil
}

// --- Instrument master -------------------------------------------------

// resolveInstrument maps a bare NSE symbol ("RELIANCE") to the XTS
// exchangeSegment + exchangeInstrumentID the quote/candle endpoints need,
// refreshing the cached instrument master if it's stale or empty.
func (c *Client) resolveInstrument(ctx context.Context, symbol string) (instrument, error) {
	c.instrMu.Lock()
	stale := time.Since(c.instrAt) > instrumentMasterTTL || len(c.instrBySym) == 0
	c.instrMu.Unlock()

	if stale {
		if err := c.refreshInstrumentMaster(ctx); err != nil {
			return instrument{}, err
		}
	}

	c.instrMu.Lock()
	defer c.instrMu.Unlock()
	inst, ok := c.instrBySym[strings.ToUpper(symbol)]
	if !ok {
		return instrument{}, fmt.Errorf("motilaloswal: symbol %q not found in instrument master", symbol)
	}
	return inst, nil
}

// refreshInstrumentMaster fetches and parses the NSE cash-market instrument
// master. XTS returns this as newline-delimited, pipe-separated records.
// The exact column layout is broker/deployment-specific: if the response
// includes a header line, columns are resolved by name (robust to reordering);
// otherwise this falls back to the commonly documented XTS default order
// (ExchangeSegment, ExchangeInstrumentID, InstrumentType, Name, ...).
// If neither matches your account's actual output, check the zap.Debug log
// below for the first raw line and adjust the fallback indices here.
func (c *Client) refreshInstrumentMaster(ctx context.Context) error {
	token, err := c.marketDataToken(ctx)
	if err != nil {
		return err
	}

	body := map[string]any{"exchangeSegmentList": []string{"NSECM"}}
	respBody, err := c.do(ctx, http.MethodPost, "/apimarketdata/instruments/master", body, token)
	if err != nil {
		return fmt.Errorf("motilaloswal: fetching instrument master: %w", err)
	}

	var env xtsEnvelope
	var raw string
	if err := json.Unmarshal(respBody, &env); err == nil && len(env.Result) > 0 {
		_ = json.Unmarshal(env.Result, &raw)
		if raw == "" {
			raw = string(env.Result)
		}
	} else {
		raw = string(respBody)
	}

	parsed, err := parseInstrumentMaster(raw)
	if err != nil {
		return err
	}
	if len(parsed) == 0 {
		return fmt.Errorf("motilaloswal: instrument master response parsed to zero rows")
	}

	c.instrMu.Lock()
	c.instrBySym = parsed
	c.instrAt = time.Now()
	c.instrMu.Unlock()

	zap.L().Info("motilaloswal: instrument master refreshed", zap.Int("symbols", len(parsed)))
	return nil
}

var defaultMasterColumns = []string{"ExchangeSegment", "ExchangeInstrumentID", "InstrumentType", "Name"}

func parseInstrumentMaster(raw string) (map[string]instrument, error) {
	out := make(map[string]instrument)
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var columns []string
	first := true

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Split(line, "|")

		if first {
			first = false
			zap.L().Debug("motilaloswal: instrument master first line", zap.String("line", line))
			if looksLikeHeader(fields) {
				columns = fields
				continue // header consumed, not a data row
			}
			columns = defaultMasterColumns // no header present; use documented default order
		}

		idx := columnIndex(columns)
		if idx.segment < 0 || idx.instrumentID < 0 || idx.name < 0 {
			continue
		}
		if idx.segment >= len(fields) || idx.instrumentID >= len(fields) || idx.name >= len(fields) {
			continue
		}

		segment, err := strconv.Atoi(strings.TrimSpace(fields[idx.segment]))
		if err != nil {
			continue
		}
		name := strings.ToUpper(strings.TrimSpace(fields[idx.name]))
		if name == "" {
			continue
		}
		out[name] = instrument{
			ExchangeSegment: segment,
			InstrumentID:    strings.TrimSpace(fields[idx.instrumentID]),
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("motilaloswal: scanning instrument master: %w", err)
	}
	return out, nil
}

func looksLikeHeader(fields []string) bool {
	for _, f := range fields {
		if strings.EqualFold(strings.TrimSpace(f), "ExchangeInstrumentID") {
			return true
		}
	}
	return false
}

type columnIndices struct {
	segment      int
	instrumentID int
	name         int
}

func columnIndex(columns []string) columnIndices {
	idx := columnIndices{segment: -1, instrumentID: -1, name: -1}
	for i, col := range columns {
		switch strings.ToLower(strings.TrimSpace(col)) {
		case "exchangesegment":
			idx.segment = i
		case "exchangeinstrumentid":
			idx.instrumentID = i
		case "name":
			if idx.name == -1 { // prefer the first "Name"-labeled column over e.g. "NameWithSeries"
				idx.name = i
			}
		}
	}
	return idx
}
