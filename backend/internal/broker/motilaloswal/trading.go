package motilaloswal

import (
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"fmt"
	"math"
	"strings"

	"go.uber.org/zap"
)

// Everything in this file is account-shaped: positions, holdings, balance,
// and orders. Per docs/motilal-oswal-openapi-reference.md, response field
// names for positions/holdings/balance/order-book aren't fully specified
// (only Place Order's request body is) -- parsed defensively via
// extractField/extractString/extractFloat, with a zap.Warn log of the raw
// row on a parse miss OR a shape that decoded fine but matched none of the
// candidate field names (extractFloat has no way to distinguish "genuinely
// zero" from "wrong key guessed" on its own -- see its doc comment -- so
// that second case needs a caller-side check against the real response).
// Was zap.Debug for the decode-failure case until 2026-08-30: this app logs
// at zap.NewProduction's default level (INFO), so every one of those debug
// logs had been silently dropped since this file was written -- a genuine
// live account showing an unchanging (in practice, stuck-at-zero) balance
// traced back to exactly this: MO's real getreportmarginsummary response
// apparently uses different field names than any of Balance's candidates,
// and there was no visible signal that had happened. Place Order's fields
// ARE documented and implemented with higher confidence; still worth a
// small test order before relying on it for size.

func (c *Client) Positions(ctx context.Context, session broker.Session) ([]broker.Position, error) {
	body := map[string]any{"userid": session.ExternalUserID}
	data, err := c.do(ctx, "/rest/book/v4/getposition", body, &session)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching positions: %w", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Warn("motilaloswal: unexpected positions shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("motilaloswal: decoding positions: %w", err)
	}
	if len(rows) > 0 && extractString(rows[0], "symbol", "tradingsymbol", "scripname") == "" {
		// Decoded as an array of objects fine, but not ONE candidate symbol
		// key matched on the first row -- every position in this response is
		// about to be silently dropped (the symbol=="" skip below), not just
		// under-populated. Logging the real row is the only way to learn
		// MO's actual field names here rather than guessing again.
		if raw, err := json.Marshal(rows[0]); err == nil {
			zap.L().Warn("motilaloswal: positions row matched none of the expected symbol keys",
				zap.ByteString("row", truncate(raw, 500)))
		}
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
		zap.L().Warn("motilaloswal: unexpected holdings shape", zap.ByteString("data", truncate(data, 500)))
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

// marginSummaryRow is getreportmarginsummary's real shape, confirmed
// 2026-08-30 against a live production account -- NOT a flat object with
// pre-named balance fields (what this originally, incorrectly, assumed),
// but a ledger: one row per line item, e.g.
// {"srno":102,"particulars":"Total Available Margin for Cash","amount":-3296.64}.
// "particulars" is a free-text label, so matching it is substring/keyword
// based (see marginRowValue), not an exact-string map key.
type marginSummaryRow struct {
	Particulars string  `json:"particulars"`
	Amount      float64 `json:"amount"`
}

// marginRowValue sums the amount of every row whose particulars contains
// needle (case-insensitive) -- sum, not first-match, in case MO ever splits
// one figure across more than one row (e.g. per-segment cash lines) the way
// some of its other report endpoints do. found reports whether ANY row
// matched, so callers can distinguish "genuinely zero" from "this label
// isn't in the ledger at all" the same way extractFloat's callers need to
// (see that function's own doc comment) -- summing silently to 0 for a
// label that plain doesn't exist would reintroduce the exact bug this
// replaced.
func marginRowValue(rows []marginSummaryRow, needle string) (sum float64, found bool) {
	needle = strings.ToLower(needle)
	for _, r := range rows {
		if strings.Contains(strings.ToLower(r.Particulars), needle) {
			sum += r.Amount
			found = true
		}
	}
	return sum, found
}

func (c *Client) Balance(ctx context.Context, session broker.Session) (broker.Balance, error) {
	body := map[string]any{"userid": session.ExternalUserID}
	data, err := c.do(ctx, "/rest/report/v3/getreportmarginsummary", body, &session)
	if err != nil {
		return broker.Balance{}, fmt.Errorf("motilaloswal: fetching balance: %w", err)
	}

	// A single-object fallback stays here defensively -- some MO report
	// endpoints return a bare object instead of a ledger array for certain
	// account states (e.g. genuinely no margin activity yet) -- but the
	// ledger-of-rows form below is the real, confirmed shape, not this.
	var rows []marginSummaryRow
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) == 0 {
		var obj map[string]any
		if err := json.Unmarshal(data, &obj); err != nil {
			zap.L().Warn("motilaloswal: unexpected balance shape", zap.ByteString("data", truncate(data, 500)))
			return broker.Balance{}, fmt.Errorf("motilaloswal: decoding balance")
		}
		return broker.Balance{
			AvailableCash: extractFloat(obj, "availablecash", "cashavailable", "netavailablemargin"),
			MarginUsed:    extractFloat(obj, "marginused", "utilizedmargin", "marginutilized"),
			Total:         extractFloat(obj, "totalmargin", "netmarginavailable", "total"),
		}, nil
	}

	// "available margin for cash" confirmed live 2026-08-30 (see this
	// function's own history). "margin used"/"total margin" are still a
	// best-effort keyword guess -- not yet confirmed against a real ledger
	// that has a nonzero used-margin line, hence the same
	// log-the-real-thing-on-a-miss treatment extractFloat's callers get.
	cash, cashFound := marginRowValue(rows, "available margin for cash")
	used, usedFound := marginRowValue(rows, "margin used")
	total, totalFound := marginRowValue(rows, "total margin")
	if !cashFound || !usedFound || !totalFound {
		if raw, err := json.Marshal(rows); err == nil {
			zap.L().Warn("motilaloswal: margin summary ledger missing an expected particulars label",
				zap.Bool("cash_found", cashFound), zap.Bool("used_found", usedFound), zap.Bool("total_found", totalFound),
				zap.ByteString("rows", truncate(raw, 2000)))
		}
	}
	return broker.Balance{AvailableCash: cash, MarginUsed: used, Total: total}, nil
}

// resolveOrder bundles what PlaceOrder and ModifyOrder both need from a
// broker.OrderRequest before building their request body: the resolved
// scrip/token, and the final ordertype/price after MARKET->LIMIT and
// STOPLOSS trigger resolution (see the switch below for why neither can be
// sent to MO as-is). Shared so a modify uses the exact same price-derivation
// rules a fresh placement would, rather than a second, driftable copy.
func (c *Client) resolveOrder(ctx context.Context, session broker.Session, req broker.OrderRequest) (scrip scripEntry, token int64, orderType string, price float64, err error) {
	scrip, err = c.resolveScrip(ctx, session, req.Symbol)
	if err != nil {
		return
	}
	// Numeric, not the quoted string: getltpdata provably rejects a quoted
	// token with MO1050 "Invalid Input Parameter" (see scripEntry.tokenNumber).
	// Applied here by consistency rather than live proof -- verifying it
	// against placeorder would mean submitting a real order for real money.
	token, err = scrip.tokenNumber()
	if err != nil {
		return
	}

	orderType = moOrderType(req.OrderType)
	price = req.Price

	switch orderType {
	case "MARKET":
		if scrip.TickSize <= 0 || math.IsNaN(scrip.TickSize) || math.IsInf(scrip.TickSize, 0) {
			err = fmt.Errorf("motilaloswal: instrument %q has no valid tick size; refusing to guess a marketable limit price", req.Symbol)
			return
		}
		// MO rejects ordertype=MARKET outright on this endpoint -- "Cannot
		// place Market orders for Algo Orders" (M01108), verified live.
		// There is no real market order on the API/algo channel, so a
		// "market" request here is placed as a marketable LIMIT instead:
		// priced just through the current LTP (see marketableLimitPrice)
		// so it fills immediately like a market order would, while still
		// giving the exchange the definite price an algo order requires.
		var ltp float64
		ltp, err = c.ltpFor(ctx, session, scrip, token)
		if err != nil {
			err = fmt.Errorf("motilaloswal: fetching reference price for market order: %w", err)
			return
		}
		orderType = "LIMIT"
		price = marketableLimitPrice(ltp, req.Side, scrip.TickSize)
	case "STOPLOSS":
		// req.TriggerPrice is the level the caller wants this to arm at
		// ("sell if it falls to 1030") -- MO's STOPLOSS type is a
		// stop-LIMIT, not stop-market, so it still needs a real execution
		// price alongside the trigger. Derived the same way a market
		// order's price is: just through the trigger (see
		// marketableLimitPrice) so it fills promptly once armed, rather
		// than asking the caller to reason about a second number.
		if req.TriggerPrice <= 0 {
			err = fmt.Errorf("motilaloswal: a stop order needs a trigger price")
			return
		}
		if scrip.TickSize <= 0 || math.IsNaN(scrip.TickSize) || math.IsInf(scrip.TickSize, 0) {
			err = fmt.Errorf("motilaloswal: instrument %q has no valid tick size; refusing to guess a stop-limit price", req.Symbol)
			return
		}
		price = marketableLimitPrice(req.TriggerPrice, req.Side, scrip.TickSize)
	}
	return
}

func (c *Client) PlaceOrder(ctx context.Context, session broker.Session, req broker.OrderRequest) (broker.OrderResult, error) {
	scrip, token, orderType, price, err := c.resolveOrder(ctx, session, req)
	if err != nil {
		return broker.OrderResult{}, err
	}

	product := req.Product
	if product == "" {
		product = "DELIVERY" // equity-cash default -- MO's equivalent of a plain delivery buy
	}

	tag := "rf-manual"
	if req.AlgoID != "" {
		tag = "rf-auto"
	}
	body := map[string]any{
		"exchange":          scrip.Exchange,
		"symboltoken":       token,
		"buyorsell":         strings.ToUpper(req.Side),
		"ordertype":         orderType,
		"producttype":       product,
		"orderduration":     "DAY",
		"price":             price,
		"triggerprice":      req.TriggerPrice,
		"quantityinlot":     req.Qty,
		"disclosedquantity": 0,
		"amoorder":          "N",
		// MO caps this field at 10 characters -- "flowtrade-manual" (16)
		// was rejected outright with M01080 "Tag Field can not be More
		// then 10 character" on a real placeorder call before this fix.
		"tag": tag,
	}
	// req.AlgoID is a FlowTrade audit identifier, not an ID issued by the
	// exchange. The broker docs make algoid optional; do not send a local
	// value in that exchange-assigned identifier field.
	// doObject, not do(): a SUCCESS envelope on this endpoint has been
	// observed live with uniqueorderid on the envelope itself and no
	// `data` member at all -- the same shape doObject's doc comment
	// already documents for the login endpoints. Using do() here (only
	// `data`) meant a genuinely ACCEPTED order with an empty `data` field
	// decoded as "unexpected end of JSON input" and got recorded as
	// rejected in this app's own orders table while the real order sat
	// live at the broker -- exactly the false-negative this adapter can't
	// afford. See docs/motilal-oswal-openapi-reference.md's Place Order
	// section; MO's response shape here still isn't fully documented, so
	// keep doObject's flat-envelope fallback rather than reverting to do().
	obj, err := c.doObject(ctx, "/rest/trans/v2/placeorder", body, &session)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: placing order: %w", err)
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

// ModifyOrder uses MO's documented new* request fields and the order-book
// concurrency values required by its Modify Order API. It refuses to guess
// those values or modify an order in an unknown state.
func (c *Client) ModifyOrder(ctx context.Context, session broker.Session, brokerOrderID string, req broker.OrderRequest) (broker.OrderResult, error) {
	platformOrderType := strings.ToLower(strings.TrimSpace(req.OrderType))
	if platformOrderType != "limit" && platformOrderType != "stop" {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: modify supports only limit and stop orders")
	}
	req.OrderType = platformOrderType
	_, _, orderType, price, err := c.resolveOrder(ctx, session, req)
	if err != nil {
		return broker.OrderResult{}, err
	}
	orders, err := c.OrderBook(ctx, session)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: verify order %s before modifying: %w", brokerOrderID, err)
	}
	var current *broker.OrderResult
	for i := range orders {
		if orders[i].BrokerOrderID == brokerOrderID {
			current = &orders[i]
			break
		}
	}
	if current == nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: order %s was not found in the broker order book", brokerOrderID)
	}
	switch strings.ToLower(strings.TrimSpace(current.Status)) {
	case "sent", "confirm", "partial":
	default:
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: order %s has non-modifiable or unknown status %q", brokerOrderID, current.Status)
	}
	lastModifiedTime := strings.TrimSpace(current.LastModifiedTime)
	if lastModifiedTime == "" || lastModifiedTime == "0" || !current.HasTradedToday {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: order %s is missing required order-book fields for a safe modification", brokerOrderID)
	}

	body := map[string]any{
		"uniqueorderid":        brokerOrderID,
		"newordertype":         orderType,
		"neworderduration":     "DAY",
		"newprice":             price,
		"newtriggerprice":      req.TriggerPrice,
		"newquantityinlot":     req.Qty,
		"newdisclosedquantity": 0,
		"newgoodtilldate":      "",
		"lastmodifiedtime":     lastModifiedTime,
		"qtytradedtoday":       current.TradedToday,
	}

	obj, err := c.doObject(ctx, "/rest/trans/v5/modifyorder", body, &session)
	if err != nil {
		return broker.OrderResult{}, fmt.Errorf("motilaloswal: modifying order %s: %w", brokerOrderID, err)
	}

	// A successful modify may echo the same uniqueorderid back, or MO may
	// issue a fresh one for the modified order -- try both, falling back to
	// the original ID (order identity unchanged) if neither is present.
	newID := extractString(obj, "uniqueorderid", "orderid")
	if newID == "" {
		newID = brokerOrderID
	}
	return broker.OrderResult{BrokerOrderID: newID, Status: "submitted"}, nil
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
			BrokerOrderID:    id,
			Status:           extractString(row, "orderstatus", "status"),
			OrderQty:         extractFloat(row, "orderqty", "quantityinlot", "quantity", "orderquantity", "totalquantity"),
			FilledQty:        extractFloat(row, "totalqtytraded", "filledquantity", "tradedquantity"),
			AvgPrice:         extractFloat(row, "averageprice", "averagetradedprice", "avgprice"),
			Reason:           extractString(row, "error", "rejectionreason", "reason"),
			LastModifiedTime: extractString(row, "lastmodifiedtime"),
			TradedToday:      extractFloat(row, "qtytradedtoday"),
			HasTradedToday:   hasField(row, "qtytradedtoday"),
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

// ltpFor fetches the current last-traded price for an already-resolved
// scrip, used to convert a "market" order into a marketable limit order
// (see PlaceOrder) -- a standalone helper rather than reusing Quotes since
// Quotes re-resolves the scrip per symbol, which PlaceOrder has already
// done. getltpdata reports paisa, not rupees (same /100 conversion as
// Quotes, verified live against the same endpoint).
func (c *Client) ltpFor(ctx context.Context, session broker.Session, scrip scripEntry, token int64) (float64, error) {
	body := map[string]any{
		"userid":    session.ExternalUserID,
		"exchange":  scrip.Exchange,
		"scripcode": token,
	}
	data, err := c.do(ctx, "/rest/report/v3/getltpdata", body, &session)
	if err != nil {
		return 0, err
	}
	var row map[string]any
	if err := json.Unmarshal(data, &row); err != nil {
		zap.L().Debug("motilaloswal: unexpected LTP shape", zap.ByteString("data", truncate(data, 300)))
		return 0, fmt.Errorf("motilaloswal: decoding LTP response")
	}
	ltp := extractFloat(row, "ltp", "lasttradedprice") / 100
	if ltp <= 0 {
		return 0, fmt.Errorf("motilaloswal: no LTP available for this symbol")
	}
	return ltp, nil
}

// marketableLimitPrice turns a reference price into a LIMIT price 0.5%
// through the reference, rounded away from it to the instrument tick size
// supplied by the broker's scrip master.
func marketableLimitPrice(ltp float64, side string, tick float64) float64 {
	const buffer = 0.005
	if ltp <= 0 || tick <= 0 || math.IsNaN(ltp) || math.IsInf(ltp, 0) || math.IsNaN(tick) || math.IsInf(tick, 0) {
		return 0
	}
	if strings.EqualFold(side, "sell") {
		price := math.Floor(ltp*(1-buffer)/tick+1e-10) * tick
		return math.Round(price*1e8) / 1e8
	}
	price := math.Ceil(ltp*(1+buffer)/tick-1e-10) * tick
	return math.Round(price*1e8) / 1e8
}
