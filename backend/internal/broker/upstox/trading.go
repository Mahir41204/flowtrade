package upstox

import (
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"fmt"
	"strings"

	"go.uber.org/zap"
)

// Everything in this file is account-shaped: positions, holdings, balance,
// and orders. Place/Modify/Cancel Order's request fields are documented with
// specific names and are implemented with reasonable confidence; response
// field names for positions/holdings/funds/order-book are parsed
// defensively via extractField/extractString/extractFloat, with a zap.Debug
// log of the raw row on a parse miss -- same posture and same reason as
// motilaloswal's identical file.

func (c *Client) Positions(ctx context.Context, session broker.Session) ([]broker.Position, error) {
	data, err := c.do(ctx, "GET", apiBaseURL, "/v2/portfolio/short-term-positions", nil, &session, nil)
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching positions: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("upstox: unexpected positions shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("upstox: decoding positions: %w", err)
	}

	out := make([]broker.Position, 0, len(rows))
	for _, row := range rows {
		symbol := extractString(row, "trading_symbol", "tradingsymbol")
		if symbol == "" {
			continue
		}
		out = append(out, broker.Position{
			Symbol:   symbol,
			Qty:      extractFloat(row, "quantity"),
			AvgPrice: extractFloat(row, "average_price"),
			LTP:      extractFloat(row, "last_price"),
			Product:  extractString(row, "product"),
		})
	}
	return out, nil
}

func (c *Client) Holdings(ctx context.Context, session broker.Session) ([]broker.Holding, error) {
	data, err := c.do(ctx, "GET", apiBaseURL, "/v2/portfolio/long-term-holdings", nil, &session, nil)
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching holdings: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("upstox: unexpected holdings shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("upstox: decoding holdings: %w", err)
	}

	out := make([]broker.Holding, 0, len(rows))
	for _, row := range rows {
		symbol := extractString(row, "trading_symbol", "tradingsymbol")
		if symbol == "" {
			continue
		}
		out = append(out, broker.Holding{
			Symbol:   symbol,
			Qty:      extractFloat(row, "quantity"),
			AvgPrice: extractFloat(row, "average_price"),
			LTP:      extractFloat(row, "last_price"),
		})
	}
	return out, nil
}

// Balance calls the V3 Get Funds and Margin endpoint, which unlike v2
// returns one unified object covering every segment rather than a
// segment-scoped query -- see this package's doc comment for why the
// "equity" sub-object's exact field names below are a best-effort read
// (Upstox's public reference didn't confirm them at the time this was
// written) rather than a verified shape.
func (c *Client) Balance(ctx context.Context, session broker.Session) (broker.Balance, error) {
	data, err := c.do(ctx, "GET", apiBaseURL, "/v3/user/get-funds-and-margin", nil, &session,
		map[string]string{"Api-Version": "3.0"})
	if err != nil {
		return broker.Balance{}, fmt.Errorf("upstox: fetching balance: %w", err)
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		zap.L().Debug("upstox: unexpected funds-and-margin shape", zap.ByteString("data", truncate(data, 500)))
		return broker.Balance{}, fmt.Errorf("upstox: decoding balance: %w", err)
	}

	// The v3 response nests each segment (equity, commodity) under its own
	// key -- this app only trades NSE cash equity, so "equity" is the only
	// segment read. Falls back to the top-level object itself if "equity"
	// isn't present, in case the real response is flatter than expected.
	equity, ok := extractField(obj, "equity")
	equityMap, isMap := equity.(map[string]any)
	if !ok || !isMap {
		equityMap = obj
	}

	return broker.Balance{
		AvailableCash: extractFloat(equityMap, "available_margin"),
		MarginUsed:    extractFloat(equityMap, "used_margin"),
		Total:         extractFloat(equityMap, "notional_cash", "available_margin"),
	}, nil
}

// upstoxOrderType maps this platform's OrderRequest.OrderType ("market" |
// "limit" | "stop") to Upstox's own vocabulary. "stop" becomes Upstox's SL
// (stop-loss LIMIT, needs both price and trigger_price) rather than SL-M
// (stop-loss market) -- same semantic motilaloswal.moOrderType's STOPLOSS
// case uses, kept consistent across both real adapters so a strategy's
// "stop" order behaves the same way regardless of which broker executes it.
func upstoxOrderType(platformType string) string {
	switch platformType {
	case "market":
		return "MARKET"
	case "limit":
		return "LIMIT"
	case "stop":
		return "SL"
	default:
		return "MARKET"
	}
}

// upstoxProduct maps this app's one canonical product value ("DELIVERY",
// see broker.OrderRequest.Product's call sites -- every order this platform
// places is a plain NSE cash-equity delivery trade) to Upstox's single-
// letter product code.
func upstoxProduct(platformProduct string) string {
	if platformProduct == "" || platformProduct == "DELIVERY" {
		return "D"
	}
	return platformProduct
}

func (c *Client) PlaceOrder(ctx context.Context, session broker.Session, req broker.OrderRequest) (broker.OrderResult, error) {
	instrumentKey, err := c.resolveInstrumentKey(ctx, req.Symbol)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("upstox: placing order: %w", err)
	}

	orderType := upstoxOrderType(req.OrderType)
	if orderType == "SL" && req.TriggerPrice <= 0 {
		return broker.OrderResult{}, fmt.Errorf("upstox: a stop order needs a trigger price")
	}
	if orderType == "SL" && req.Price <= 0 {
		return broker.OrderResult{}, fmt.Errorf("upstox: a stop-limit order needs both a positive limit price and trigger price")
	}

	tag := "flowtrade-manual"
	if req.AlgoID != "" {
		tag = req.AlgoID
	}

	// Field names and required-ness exactly as documented for POST
	// /v2/order/place (see this package's doc comment). instrument_token,
	// not instrument_key, is the field name this specific endpoint
	// documents -- Upstox is inconsistent about this across endpoints, not
	// a typo here.
	body := map[string]any{
		"quantity":           req.Qty,
		"product":            upstoxProduct(req.Product),
		"validity":           "DAY",
		"price":              req.Price,
		"tag":                tag,
		"instrument_token":   instrumentKey,
		"order_type":         orderType,
		"transaction_type":   strings.ToUpper(req.Side),
		"disclosed_quantity": 0,
		"trigger_price":      req.TriggerPrice,
		"is_amo":             false,
		"slice":              false,
		"market_protection":  -1,
	}

	data, err := c.do(ctx, "POST", tradeBaseURL, "/v3/order/place", body, &session, nil)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("upstox: placing order: %w", err)
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return broker.OrderResult{}, fmt.Errorf("upstox: decoding place-order response: %w", err)
	}
	var orderIDs []string
	if rawIDs, ok := extractField(obj, "order_ids"); ok {
		if values, ok := rawIDs.([]any); ok {
			for _, value := range values {
				if id := strings.TrimSpace(fmt.Sprint(value)); id != "" && id != "<nil>" {
					orderIDs = append(orderIDs, id)
				}
			}
		}
	}
	if len(orderIDs) != 1 {
		return broker.OrderResult{}, fmt.Errorf("upstox: v3 place-order response returned %d order IDs; adapter requires exactly one", len(orderIDs))
	}

	return broker.OrderResult{
		BrokerOrderID: orderIDs[0],
		Status:        "submitted", // Upstox confirms acceptance here; fill status comes via OrderBook
	}, nil
}

// ModifyOrder changes a still-resting order via the documented Modify Order
// V3 endpoint (PUT, not POST -- the one method this package uses besides
// GET/POST/DELETE).
func (c *Client) ModifyOrder(ctx context.Context, session broker.Session, brokerOrderID string, req broker.OrderRequest) (broker.OrderResult, error) {
	orderType := upstoxOrderType(req.OrderType)
	if orderType == "SL" && req.TriggerPrice <= 0 {
		return broker.OrderResult{}, fmt.Errorf("upstox: a stop order needs a trigger price")
	}

	body := map[string]any{
		"order_id":      brokerOrderID,
		"validity":      "DAY",
		"price":         req.Price,
		"order_type":    orderType,
		"trigger_price": req.TriggerPrice,
		"quantity":      req.Qty,
	}

	data, err := c.do(ctx, "PUT", tradeBaseURL, "/v3/order/modify", body, &session, nil)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("upstox: modifying order %s: %w", brokerOrderID, err)
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return broker.OrderResult{}, fmt.Errorf("upstox: decoding modify-order response: %w", err)
	}
	newID := extractString(obj, "order_id")
	if newID == "" {
		newID = brokerOrderID
	}
	return broker.OrderResult{BrokerOrderID: newID, Status: "submitted"}, nil
}

func (c *Client) CancelOrder(ctx context.Context, session broker.Session, brokerOrderID string) error {
	path := "/v3/order/cancel?order_id=" + brokerOrderID
	if _, err := c.do(ctx, "DELETE", tradeBaseURL, path, nil, &session, nil); err != nil {
		return fmt.Errorf("upstox: cancelling order %s: %w", brokerOrderID, err)
	}
	return nil
}

func (c *Client) OrderBook(ctx context.Context, session broker.Session) ([]broker.OrderResult, error) {
	data, err := c.do(ctx, "GET", apiBaseURL, "/v2/order/retrieve-all", nil, &session, nil)
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching order book: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("upstox: unexpected order book shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("upstox: decoding order book: %w", err)
	}

	out := make([]broker.OrderResult, 0, len(rows))
	for _, row := range rows {
		id := extractString(row, "order_id")
		if id == "" {
			continue
		}
		out = append(out, broker.OrderResult{
			BrokerOrderID: id,
			Status:        extractString(row, "status"),
			OrderQty:      extractFloat(row, "quantity", "order_quantity"),
			FilledQty:     extractFloat(row, "filled_quantity"),
			AvgPrice:      extractFloat(row, "average_price"),
			Reason:        extractString(row, "status_message"),
		})
	}
	return out, nil
}
