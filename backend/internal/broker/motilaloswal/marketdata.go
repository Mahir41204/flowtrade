package motilaloswal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"ruleforge/internal/broker"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Quotes fetches current touchline quotes for one or more bare NSE symbols.
//
// XTS's quote endpoint has a well-known quirk across its white-label
// deployments: result.listQuotes is an array where each element may be
// either a JSON object or a JSON-encoded *string* containing an object.
// Both shapes are handled below.
func (c *Client) Quotes(ctx context.Context, symbols []string) (map[string]broker.Quote, error) {
	if !c.Configured() {
		return nil, broker.ErrNotConfigured
	}
	token, err := c.marketDataToken(ctx)
	if err != nil {
		return nil, err
	}

	type instrumentRef struct {
		ExchangeSegment      int    `json:"exchangeSegment"`
		ExchangeInstrumentID string `json:"exchangeInstrumentID"`
	}
	refs := make([]instrumentRef, 0, len(symbols))
	bySegAndID := make(map[string]string, len(symbols)) // "segment:id" -> bare symbol
	for _, sym := range symbols {
		inst, err := c.resolveInstrument(ctx, sym)
		if err != nil {
			zap.L().Warn("motilaloswal: skipping unresolvable symbol", zap.String("symbol", sym), zap.Error(err))
			continue
		}
		refs = append(refs, instrumentRef{ExchangeSegment: inst.ExchangeSegment, ExchangeInstrumentID: inst.InstrumentID})
		bySegAndID[fmt.Sprintf("%d:%s", inst.ExchangeSegment, inst.InstrumentID)] = strings.ToUpper(sym)
	}
	if len(refs) == 0 {
		return map[string]broker.Quote{}, nil
	}

	body := map[string]any{
		"instruments":    refs,
		"xtsMessageCode": 1512, // touchline; standard XTS message code for LTP+OHLC snapshot
		"publishFormat":  "JSON",
	}
	respBody, err := c.do(ctx, http.MethodPost, "/apimarketdata/instruments/quotes", body, token)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching quotes: %w", err)
	}

	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return nil, fmt.Errorf("motilaloswal: decoding quotes response: %w", err)
	}
	var result struct {
		ListQuotes []json.RawMessage `json:"listQuotes"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		zap.L().Debug("motilaloswal: unexpected quotes result shape", zap.ByteString("result", env.Result))
		return nil, fmt.Errorf("motilaloswal: decoding quotes result: %w", err)
	}

	out := make(map[string]broker.Quote, len(result.ListQuotes))
	now := time.Now()
	for _, raw := range result.ListQuotes {
		row, ok := decodeQuoteRow(raw)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%d:%s", row.ExchangeSegment, row.ExchangeInstrumentID)
		sym, ok := bySegAndID[key]
		if !ok {
			continue
		}
		ts := now
		if row.LastTradedTime != 0 {
			ts = time.Unix(row.LastTradedTime, 0)
		}
		out[sym] = broker.Quote{
			Symbol:        sym,
			Price:         row.LastTradedPrice,
			Open:          row.Open,
			High:          row.High,
			Low:           row.Low,
			PreviousClose: row.Close, // XTS touchline names the prior session's close "Close"
			Volume:        row.TotalTradedQuantity,
			Timestamp:     ts,
		}
	}
	return out, nil
}

// quoteRow is the touchline shape inside each listQuotes entry. Field names
// follow the standard XTS touchline response; verify against a real
// response if parsing yields all-zero rows (zap.Debug logs the raw result
// on failure above).
type quoteRow struct {
	ExchangeSegment      int     `json:"ExchangeSegment"`
	ExchangeInstrumentID string  `json:"ExchangeInstrumentID"`
	LastTradedPrice      float64 `json:"LastTradedPrice"`
	Open                 float64 `json:"Open"`
	High                 float64 `json:"High"`
	Low                  float64 `json:"Low"`
	Close                float64 `json:"Close"`
	TotalTradedQuantity  int64   `json:"TotalTradedQuantity"`
	LastTradedTime       int64   `json:"LastTradedTime"`
}

// decodeQuoteRow handles both the "plain object" and "JSON-encoded string"
// shapes XTS is known to return for listQuotes entries.
func decodeQuoteRow(raw json.RawMessage) (quoteRow, bool) {
	var row quoteRow
	if err := json.Unmarshal(raw, &row); err == nil && row.ExchangeInstrumentID != "" {
		return row, true
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		if err := json.Unmarshal([]byte(asString), &row); err == nil {
			return row, true
		}
	}
	return quoteRow{}, false
}

// Candles fetches recent OHLCV bars for a single bare NSE symbol.
// interval is one of "1min", "5min", "15min", "1day" -- converted to XTS's
// compressionValue (seconds).
func (c *Client) Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]broker.Candle, error) {
	if !c.Configured() {
		return nil, broker.ErrNotConfigured
	}
	token, err := c.marketDataToken(ctx)
	if err != nil {
		return nil, err
	}
	inst, err := c.resolveInstrument(ctx, symbol)
	if err != nil {
		return nil, err
	}

	compression := compressionSeconds(interval)
	end := time.Now()
	start := candleWindowStart(end, compression, outputSize)

	const xtsTimeLayout = "Jan 2 2006 150405"
	query := url.Values{
		"exchangeSegment":      {strconv.Itoa(inst.ExchangeSegment)},
		"exchangeInstrumentID": {inst.InstrumentID},
		"startTime":            {start.Format(xtsTimeLayout)},
		"endTime":              {end.Format(xtsTimeLayout)},
		"compressionValue":     {strconv.Itoa(compression)},
	}
	path := "/apimarketdata/instruments/ohlc?" + query.Encode()
	respBody, err := c.do(ctx, http.MethodGet, path, nil, token)
	if err != nil {
		return nil, fmt.Errorf("motilaloswal: fetching candles: %w", err)
	}

	var env xtsEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		return nil, fmt.Errorf("motilaloswal: decoding candles response: %w", err)
	}
	// XTS's historical-data field name has a well-documented typo
	// ("dataReponse") in most deployments; some fix it to "dataResponse".
	// Both are checked.
	var result struct {
		DataReponse  string `json:"dataReponse"`
		DataResponse string `json:"dataResponse"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		zap.L().Debug("motilaloswal: unexpected candles result shape", zap.ByteString("result", env.Result))
		return nil, fmt.Errorf("motilaloswal: decoding candles result: %w", err)
	}
	raw := result.DataReponse
	if raw == "" {
		raw = result.DataResponse
	}
	return parseCandleSeries(raw), nil
}

func compressionSeconds(interval string) int {
	switch interval {
	case "1min":
		return 60
	case "5min":
		return 300
	case "15min":
		return 900
	case "1day", "":
		return 86400
	default:
		return 60
	}
}

func candleWindowStart(end time.Time, compressionSeconds int, outputSize int) time.Time {
	if outputSize <= 0 {
		outputSize = 30
	}
	span := time.Duration(compressionSeconds) * time.Second * time.Duration(outputSize)
	// Pad generously: markets are closed most hours of the day, so a naive
	// duration subtraction undershoots how far back to ask for intraday bars.
	return end.Add(-span * 4)
}

// parseCandleSeries parses XTS's semicolon-delimited candle series, each
// record comma-separated: timestamp,open,high,low,close,volume[,oi].
func parseCandleSeries(raw string) []broker.Candle {
	if raw == "" {
		return nil
	}
	records := strings.Split(raw, ";")
	out := make([]broker.Candle, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, ",")
		if len(fields) < 6 {
			continue
		}
		ts, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, broker.Candle{
			Time:   time.Unix(ts, 0),
			Open:   parseFloatSafe(fields[1]),
			High:   parseFloatSafe(fields[2]),
			Low:    parseFloatSafe(fields[3]),
			Close:  parseFloatSafe(fields[4]),
			Volume: int64(parseFloatSafe(fields[5])),
		})
	}
	return out
}

func parseFloatSafe(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}
