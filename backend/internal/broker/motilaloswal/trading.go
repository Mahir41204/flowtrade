package motilaloswal

import (
	"context"
	"encoding/json"
	"fmt"
	"ruleforge/internal/broker"
	"strings"

	"go.uber.org/zap"
)

// Everything in this file is account-shaped: positions, holdings, balance,
// and orders. Per docs/motilal-oswal-openapi-reference.md, response field
// names for positions/holdings/balance/order-book aren't fully specified
// (only Place Order's request body is) -- parsed defensively via
// extractField/extractString/extractFloat, with a zap.Debug log of the raw
// row on a parse miss. Place Order's fields ARE documented and implemented
// with higher confidence; still worth a small test order before relying on
// it for size.

func (c *Client) Positions(ctx context.Context, session broker.Session) ([]broker.Position, error) {
	body := map[string]any{"userid": session.ExternalUserID}
	data, err := c.do(ctx, "/rest/book/v4/getposition", body, &session)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching positions: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected positions shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("motilaloswal: decoding positions: %w", err)
	}

	out := make([]broker.Position, 0, len(rows))
	for _, row := range rows {
		symbol := extractString(row, "symbol", "tradingsymbol", "scripname")
		if symbol == "" {
			continue
		}
		out = append(out, broker.Position{
			Symbol:   bareSymbol(symbol),
			Qty:      extractFloat(row, "quantity", "netquantity", "buyquantity"),
			AvgPrice: extractFloat(row, "averageprice", "buyavgprice", "avgprice"),
			LTP:      extractFloat(row, "ltp", "lasttradedprice"),
			Product:  extractString(row, "producttype", "product"),
		})
	}
	return out, nil
}

func (c *Client) Holdings(ctx context.Context, session broker.Session) ([]broker.Holding, error) {
	body := map[string]any{"userid": session.ExternalUserID}
	data, err := c.do(ctx, "/rest/report/v3/getdpholding", body, &session)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching holdings: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected holdings shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("motilaloswal: decoding holdings: %w", err)
	}

	out := make([]broker.Holding, 0, len(rows))
	for _, row := range rows {
		symbol := extractString(row, "symbol", "scripname", "isin")
		if symbol == "" {
			continue
		}
		out = append(out, broker.Holding{
			Symbol:   bareSymbol(symbol),
			Qty:      extractFloat(row, "dpquantity", "quantity", "holdingquantity"),
			AvgPrice: extractFloat(row, "averageprice", "buyavgprice", "avgprice"),
			LTP:      extractFloat(row, "ltp", "lasttradedprice"),
		})
	}
	return out, nil
}

func (c *Client) Balance(ctx context.Context, session broker.Session) (broker.Balance, error) {
	body := map[string]any{"userid": session.ExternalUserID}
	data, err := c.do(ctx, "/rest/report/v3/getreportmarginsummary", body, &session)
	if err != nil {
		return broker.Balance{}, fmt.Errorf("motilaloswal: fetching balance: %w", err)
	}

	// Some MO report endpoints return a single object, others a one-element
	// array for the same shape of data -- handle both.
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		var rows []map[string]any
		if err := json.Unmarshal(data, &rows); err != nil || len(rows) == 0 {
			zap.L().Debug("motilaloswal: unexpected balance shape", zap.ByteString("data", truncate(data, 500)))
			return broker.Balance{}, fmt.Errorf("motilaloswal: decoding balance")
		}
		obj = rows[0]
	}

	return broker.Balance{
		AvailableCash: extractFloat(obj, "availablecash", "cashavailable", "netavailablemargin"),
		MarginUsed:    extractFloat(obj, "marginused", "utilizedmargin", "marginutilized"),
		Total:         extractFloat(obj, "totalmargin", "netmarginavailable", "total"),
	}, nil
}

func (c *Client) PlaceOrder(ctx context.Context, session broker.Session, req broker.OrderRequest) (broker.OrderResult, error) {
	scrip, err := c.resolveScrip(ctx, session, req.Symbol)
	if err != nil {
		return broker.OrderResult{}, err
	}

	product := req.Product
	if product == "" {
		product = "DELIVERY" // equity-cash default -- MO's equivalent of a plain delivery buy
	}

	// Numeric, not the quoted string: getltpdata provably rejects a quoted
	// token with MO1050 "Invalid Input Parameter" (see scripEntry.tokenNumber).
	// Applied here by consistency rather than live proof -- verifying it
	// against placeorder would mean submitting a real order for real money.
	token, err := scrip.tokenNumber()
	if err != nil {
		return broker.OrderResult{}, err
	}

	body := map[string]any{
		"exchange":          scrip.Exchange,
		"symboltoken":       token,
		"buyorsell":         strings.ToUpper(req.Side),
		"ordertype":         moOrderType(req.OrderType),
		"producttype":       product,
		"orderduration":     "DAY",
		"price":             req.Price,
		"triggerprice":      req.TriggerPrice,
		"quantityinlot":     req.Qty,
		"disclosedquantity": 0,
		"amoorder":          "N",
		"tag":               "ruleforge-manual",
	}
	data, err := c.do(ctx, "/rest/trans/v2/placeorder", body, &session)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: placing order: %w", err)
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		zap.L().Debug("motilaloswal: unexpected place-order response shape", zap.ByteString("data", truncate(data, 500)))
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: decoding place-order response: %w", err)
	}
	uniqueOrderID := extractString(obj, "uniqueorderid", "orderid")
	if uniqueOrderID == "" {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: place-order response had no uniqueorderid")
	}

	return broker.OrderResult{
		BrokerOrderID: uniqueOrderID,
		Status:        "submitted", // MO confirms acceptance here; fill status comes via the order book
	}, nil
}

func (c *Client) CancelOrder(ctx context.Context, session broker.Session, brokerOrderID string) error {
	body := map[string]any{
		"uniqueorderid": brokerOrderID,
		"userid":        session.ExternalUserID,
	}
	if _, err := c.do(ctx, "/rest/trans/v2/cancelorder", body, &session); err != nil {
		return fmt.Errorf("motilaloswal: cancelling order %s: %w", brokerOrderID, err)
	}
	return nil
}

func (c *Client) OrderBook(ctx context.Context, session broker.Session) ([]broker.OrderResult, error) {
	body := map[string]any{"userid": session.ExternalUserID}
	data, err := c.do(ctx, "/rest/book/v5/getorderbook", body, &session)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching order book: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("motilaloswal: unexpected order book shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("motilaloswal: decoding order book: %w", err)
	}

	out := make([]broker.OrderResult, 0, len(rows))
	for _, row := range rows {
		id := extractString(row, "uniqueorderid", "orderid")
		if id == "" {
			continue
		}
		out = append(out, broker.OrderResult{
			BrokerOrderID: id,
			Status:        extractString(row, "orderstatus", "status"),
			FilledQty:     extractFloat(row, "filledquantity", "tradedquantity"),
			AvgPrice:      extractFloat(row, "averagetradedprice", "avgprice"),
			Reason:        extractString(row, "rejectionreason", "reason"),
		})
	}
	return out, nil
}

func moOrderType(platformType string) string {
	switch platformType {
	case "limit":
		return "LIMIT"
	case "stop":
		return "STOPLOSS"
	default:
		return "MARKET"
	}
}
