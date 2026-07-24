package motilaloswal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"ruleforge/internal/broker"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Everything in this file talks to XTS's Interactive API -- the trading/
// account side, gated behind MOTILAL_INTERACTIVE_API_KEY/SECRET (a
// separate credential pair from the Market Data API in client.go/
// marketdata.go). Until those are configured, every method here returns
// broker.ErrTradingNotConfigured without making a network call.
//
// Endpoint paths and payload shapes follow the standard, publicly
// documented XTS Interactive API contract. This is less battle-tested in
// this codebase than the Market Data side (client.go) since it can't be
// exercised without real interactive credentials -- verify against your MO
// developer portal docs/Postman collection once you have them, starting
// with placeOrder (the highest-stakes call) before relying on it for real
// money.

// TradingConfigured reports whether interactive (trading) credentials are
// present. Market data can be fully configured while this is false.
func (c *Client) TradingConfigured() bool {
	return c.cfg.BaseURL != "" && c.cfg.InteractiveAPIKey != "" && c.cfg.InteractiveAPISecret != ""
}

const interactiveSessionTTL = 6 * time.Hour

func (c *Client) interactiveToken(ctx context.Context) (string, error) {
	if !c.TradingConfigured() {
		return "", broker.ErrTradingNotConfigured
	}

	c.interactiveMu.Lock()
	defer c.interactiveMu.Unlock()

	if c.interactiveSessionToken != "" && time.Now().Before(c.interactiveExpiry) {
		return c.interactiveSessionToken, nil
	}

	loginBody := map[string]string{
		"appKey":    c.cfg.InteractiveAPIKey,
		"secretKey": c.cfg.InteractiveAPISecret,
		"source":    "WebAPI",
	}
	respBody, err := c.do(ctx, http.MethodPost, "/interactive/user/session", loginBody, "")
	if err != nil {
		return "", fmt.Errorf("motilaloswal: interactive login: %w", err)
	}
	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return "", fmt.Errorf("motilaloswal: decoding interactive login response: %w", err)
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil || result.Token == "" {
		zap.L().Debug("motilaloswal: interactive login result missing token", zap.ByteString("result", env.Result))
		return "", fmt.Errorf("motilaloswal: interactive login response had no token")
	}

	c.interactiveSessionToken = result.Token
	c.interactiveExpiry = time.Now().Add(interactiveSessionTTL)
	zap.L().Info("motilaloswal: interactive (trading) session established")
	return c.interactiveSessionToken, nil
}

func (c *Client) Positions(ctx context.Context) ([]broker.Position, error) {
	token, err := c.interactiveToken(ctx)
	if err != nil {
		return nil, err
	}
	path := "/interactive/portfolio/positions?" + url.Values{
		"dayOrNet": {"NetWise"},
		"clientID": {c.cfg.ClientCode},
	}.Encode()
	respBody, err := c.do(ctx, http.MethodGet, path, nil, token)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching positions: %w", err)
	}
	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return nil, fmt.Errorf("motilaloswal: decoding positions response: %w", err)
	}
	var result struct {
		PositionList []struct {
			TradingSymbol   string `json:"TradingSymbol"`
			Quantity        string `json:"Quantity"`
			AvgPrice        string `json:"AveragePrice"`
			LastTradedPrice string `json:"LastTradedPrice"`
			ProductType     string `json:"ProductType"`
		} `json:"positionList"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		zap.L().Debug("motilaloswal: unexpected positions result shape", zap.ByteString("result", env.Result))
		return nil, fmt.Errorf("motilaloswal: decoding positions result: %w", err)
	}

	out := make([]broker.Position, 0, len(result.PositionList))
	for _, p := range result.PositionList {
		out = append(out, broker.Position{
			Symbol:   bareTradingSymbol(p.TradingSymbol),
			Qty:      parseFloatSafe(p.Quantity),
			AvgPrice: parseFloatSafe(p.AvgPrice),
			LTP:      parseFloatSafe(p.LastTradedPrice),
			Product:  p.ProductType,
		})
	}
	return out, nil
}

func (c *Client) Holdings(ctx context.Context) ([]broker.Holding, error) {
	token, err := c.interactiveToken(ctx)
	if err != nil {
		return nil, err
	}
	path := "/interactive/portfolio/holdings?" + url.Values{"clientID": {c.cfg.ClientCode}}.Encode()
	respBody, err := c.do(ctx, http.MethodGet, path, nil, token)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching holdings: %w", err)
	}
	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return nil, fmt.Errorf("motilaloswal: decoding holdings response: %w", err)
	}
	var result struct {
		HoldingsList []struct {
			TradingSymbol   string `json:"TradingSymbol"`
			Quantity        string `json:"Quantity"`
			AvgPrice        string `json:"AveragePrice"`
			LastTradedPrice string `json:"LastTradedPrice"`
		} `json:"holdingsList"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		zap.L().Debug("motilaloswal: unexpected holdings result shape", zap.ByteString("result", env.Result))
		return nil, fmt.Errorf("motilaloswal: decoding holdings result: %w", err)
	}

	out := make([]broker.Holding, 0, len(result.HoldingsList))
	for _, h := range result.HoldingsList {
		out = append(out, broker.Holding{
			Symbol:   bareTradingSymbol(h.TradingSymbol),
			Qty:      parseFloatSafe(h.Quantity),
			AvgPrice: parseFloatSafe(h.AvgPrice),
			LTP:      parseFloatSafe(h.LastTradedPrice),
		})
	}
	return out, nil
}

func (c *Client) Balance(ctx context.Context) (broker.Balance, error) {
	token, err := c.interactiveToken(ctx)
	if err != nil {
		return broker.Balance{}, err
	}
	path := "/interactive/user/balance?" + url.Values{"clientID": {c.cfg.ClientCode}}.Encode()
	respBody, err := c.do(ctx, http.MethodGet, path, nil, token)
	if err != nil {
		return broker.Balance{}, fmt.Errorf("motilaloswal: fetching balance: %w", err)
	}
	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return broker.Balance{}, fmt.Errorf("motilaloswal: decoding balance response: %w", err)
	}
	var result struct {
		AvailableCash      string `json:"AvailableCash"`
		MarginUsed         string `json:"MarginUtilized"`
		NetMarginAvailable string `json:"NetMarginAvailable"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		zap.L().Debug("motilaloswal: unexpected balance result shape", zap.ByteString("result", env.Result))
		return broker.Balance{}, fmt.Errorf("motilaloswal: decoding balance result: %w", err)
	}
	return broker.Balance{
		AvailableCash: parseFloatSafe(result.AvailableCash),
		MarginUsed:    parseFloatSafe(result.MarginUsed),
		Total:         parseFloatSafe(result.NetMarginAvailable),
	}, nil
}

func (c *Client) PlaceOrder(ctx context.Context, req broker.OrderRequest) (broker.OrderResult, error) {
	token, err := c.interactiveToken(ctx)
	if err != nil {
		return broker.OrderResult{}, err
	}
	inst, err := c.resolveInstrument(ctx, req.Symbol)
	if err != nil {
		return broker.OrderResult{}, err
	}

	product := req.Product
	if product == "" {
		product = "CNC" // delivery -- the safest default for a manual equity order
	}

	body := map[string]any{
		"exchangeSegment":       inst.ExchangeSegment,
		"exchangeInstrumentID":  inst.InstrumentID,
		"orderSide":             strings.ToUpper(req.Side),
		"orderType":             xtsOrderType(req.OrderType),
		"productType":           product,
		"orderQuantity":         req.Qty,
		"limitPrice":            req.Price,
		"stopPrice":             req.TriggerPrice,
		"timeInForce":           "DAY",
		"disclosedQuantity":     0,
		"clientID":              c.cfg.ClientCode,
		"orderUniqueIdentifier": fmt.Sprintf("rf-%d", time.Now().UnixNano()),
	}

	respBody, err := c.do(ctx, http.MethodPost, "/interactive/orders", body, token)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: placing order: %w", err)
	}
	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: decoding place-order response: %w", err)
	}
	var result struct {
		AppOrderID json.Number `json:"AppOrderID"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		zap.L().Debug("motilaloswal: unexpected place-order result shape", zap.ByteString("result", env.Result))
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: decoding place-order result: %w", err)
	}

	return broker.OrderResult{
		BrokerOrderID: result.AppOrderID.String(),
		Status:        "submitted", // XTS confirms acceptance here; fill status comes via order book/callback
	}, nil
}

func (c *Client) CancelOrder(ctx context.Context, brokerOrderID string) error {
	token, err := c.interactiveToken(ctx)
	if err != nil {
		return err
	}
	path := "/interactive/orders?" + url.Values{
		"appOrderID": {brokerOrderID},
		"clientID":   {c.cfg.ClientCode},
	}.Encode()
	_, err = c.do(ctx, http.MethodDelete, path, nil, token)
	if err != nil {
		return fmt.Errorf("motilaloswal: cancelling order %s: %w", brokerOrderID, err)
	}
	return nil
}

func (c *Client) OrderBook(ctx context.Context) ([]broker.OrderResult, error) {
	token, err := c.interactiveToken(ctx)
	if err != nil {
		return nil, err
	}
	path := "/interactive/orders?" + url.Values{"clientID": {c.cfg.ClientCode}}.Encode()
	respBody, err := c.do(ctx, http.MethodGet, path, nil, token)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching order book: %w", err)
	}
	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return nil, fmt.Errorf("motilaloswal: decoding order book response: %w", err)
	}
	var rows []struct {
		AppOrderID              json.Number `json:"AppOrderID"`
		OrderStatus             string      `json:"OrderStatus"`
		OrderQuantity           string      `json:"OrderQuantity"`
		OrderAverageTradedPrice string      `json:"OrderAverageTradedPrice"`
		CancelRejectReason      string      `json:"CancelRejectReason"`
	}
	if err := json.Unmarshal(env.Result, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected order book result shape", zap.ByteString("result", env.Result))
		return nil, fmt.Errorf("motilaloswal: decoding order book result: %w", err)
	}

	out := make([]broker.OrderResult, 0, len(rows))
	for _, r := range rows {
		out = append(out, broker.OrderResult{
			BrokerOrderID: r.AppOrderID.String(),
			Status:        r.OrderStatus,
			FilledQty:     parseFloatSafe(r.OrderQuantity),
			AvgPrice:      parseFloatSafe(r.OrderAverageTradedPrice),
			Reason:        r.CancelRejectReason,
		})
	}
	return out, nil
}

func xtsOrderType(platformType string) string {
	switch platformType {
	case "limit":
		return "LIMIT"
	case "stop":
		return "STOPMARKET"
	default:
		return "MARKET"
	}
}

// bareTradingSymbol strips XTS's series suffix ("RELIANCE-EQ" -> "RELIANCE")
// so positions/holdings key against the same bare symbols used everywhere
// else in this codebase (see internal/marketdata.NSESymbols).
func bareTradingSymbol(tradingSymbol string) string {
	return strings.TrimSuffix(strings.ToUpper(tradingSymbol), "-EQ")
}
