package upstox

import (
	"context"
	"encoding/json"
	"flowtrade/internal/broker"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Quotes fetches last-traded-price data for the given symbols via Upstox's
// LTP Quotes V3 endpoint (up to 500 instrument_keys per call, comma-
// separated). The response's top-level `data` map is keyed by a
// broker-chosen string (documented examples show "NSE_EQ:RELIANCE"-style
// keys, but this isn't guaranteed stable) -- rather than depend on that key
// format, this matches each returned row back to a requested symbol via its
// own instrument_token/instrument_key field, the same defensive posture
// motilaloswal's marketdata.go takes for MO's own underspecified rows.
func (c *Client) Quotes(ctx context.Context, session broker.Session, symbols []string) (map[string]broker.Quote, error) {
	if len(symbols) == 0 {
		return map[string]broker.Quote{}, nil
	}

	keyToSymbol := make(map[string]string, len(symbols))
	keys := make([]string, 0, len(symbols))
	for _, s := range symbols {
		key, err := c.resolveInstrumentKey(ctx, s)
		if err != nil {
			zap.L().Debug("upstox: skipping unresolvable symbol in quote request", zap.String("symbol", s), zap.Error(err))
			continue
		}
		keyToSymbol[key] = strings.ToUpper(s)
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return map[string]broker.Quote{}, nil
	}

	path := "/v3/market-quote/ltp?instrument_key=" + strings.Join(keys, ",")
	data, err := c.do(ctx, "GET", apiBaseURL, path, nil, &session, nil)
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching quotes: %w", err)
	}

	var rows map[string]map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		zap.L().Debug("upstox: unexpected quotes shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("upstox: decoding quotes: %w", err)
	}

	out := make(map[string]broker.Quote, len(rows))
	for _, row := range rows {
		instrumentKey := extractString(row, "instrument_token", "instrument_key")
		symbol, ok := keyToSymbol[instrumentKey]
		if !ok {
			continue
		}
		// The LTP v3 quote payload commonly nests open/high/low/close under
		// an "ohlc" object rather than as flat fields -- extractField only
		// does a flat top-level lookup, so pull that nested object out first
		// (falling back to an empty map, which just makes every field below
		// resolve to 0 rather than panic) before reading from it.
		ohlc, _ := extractField(row, "ohlc")
		ohlcMap, _ := ohlc.(map[string]any)
		prevClose := extractFloat(row, "cp")
		if prevClose == 0 {
			prevClose = extractFloat(ohlcMap, "close")
		}
		out[symbol] = broker.Quote{
			Symbol:        symbol,
			Price:         extractFloat(row, "last_price", "ltp"),
			Open:          extractFloat(ohlcMap, "open"),
			High:          extractFloat(ohlcMap, "high"),
			Low:           extractFloat(ohlcMap, "low"),
			PreviousClose: prevClose,
			Volume:        int64(extractFloat(row, "volume")),
			Timestamp:     time.Now(),
		}
	}
	return out, nil
}

// Candles fetches historical OHLCV bars via Upstox's Historical Candle Data
// V3 endpoint. interval follows this app's existing convention ("1min",
// "5min", "15min", "1day" -- see marketdata.Symbol/marketfeed's own
// IntradayInterval) and is translated to Upstox's separate unit+interval
// pair. from_date is derived from outputSize with a generous calendar-day
// buffer for weekends/holidays -- this endpoint is a secondary,
// account-level "look at this via your broker" path (see brokers.tsx's
// MotilalQuoteLookup, which this mirrors for Upstox), not the app's primary
// chart data source (that's internal/livemarket's Yahoo feed), so an
// approximate window that occasionally returns a few extra bars is fine;
// callers already handle a longer-than-requested slice.
func (c *Client) Candles(ctx context.Context, session broker.Session, symbol string, interval string, outputSize int) ([]broker.Candle, error) {
	instrumentKey, err := c.resolveInstrumentKey(ctx, symbol)
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching candles: %w", err)
	}

	unit, unitInterval, barsPerDay := upstoxCandleUnit(interval)

	now := time.Now().In(ist)
	toDate := now.Format("2006-01-02")
	daysNeeded := outputSize/barsPerDay + 1
	// Buffer for weekends/holidays: at ~5 trading days/week, this comfortably
	// over-covers rather than under-covers -- same "approximate, not exact"
	// posture as the rest of this function.
	calendarDays := daysNeeded*2 + 10
	fromDate := now.AddDate(0, 0, -calendarDays).Format("2006-01-02")

	// URL path segments, not query params -- see this package's doc comment
	// for the exact documented pattern. instrument_key contains "|", which
	// must be percent-encoded in the path.
	path := fmt.Sprintf("/v3/historical-candle/%s/%s/%s/%s/%s",
		strings.ReplaceAll(instrumentKey, "|", "%7C"), unit, unitInterval, toDate, fromDate)

	data, err := c.do(ctx, "GET", apiBaseURL, path, nil, &session, nil)
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching candles for %s: %w", symbol, err)
	}

	var body struct {
		Candles [][]any `json:"candles"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		zap.L().Debug("upstox: unexpected candles shape", zap.ByteString("data", truncate(data, 500)))
		return nil, fmt.Errorf("upstox: decoding candles for %s: %w", symbol, err)
	}

	out := make([]broker.Candle, 0, len(body.Candles))
	for _, row := range body.Candles {
		if len(row) < 6 {
			continue
		}
		ts, ok := row[0].(string)
		if !ok {
			continue
		}
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			continue
		}
		out = append(out, broker.Candle{
			Time:   t,
			Open:   toFloat(row[1]),
			High:   toFloat(row[2]),
			Low:    toFloat(row[3]),
			Close:  toFloat(row[4]),
			Volume: int64(toFloat(row[5])),
		})
	}
	// Upstox returns newest-first per its documented example; this app's
	// other candle sources (marketdata.GetCandles, livemarket) are
	// oldest-first, so callers comparing/concatenating across sources need
	// the same order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if len(out) > outputSize {
		out = out[len(out)-outputSize:]
	}
	return out, nil
}

func toFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	default:
		return 0
	}
}

// upstoxCandleUnit translates this app's interval strings to Upstox's
// unit+interval pair, plus a rough bars-per-trading-day figure used only to
// size the from_date window above (not sent to Upstox).
func upstoxCandleUnit(interval string) (unit string, unitInterval string, barsPerDay int) {
	switch interval {
	case "1min":
		return "minutes", "1", 375
	case "5min":
		return "minutes", "5", 75
	case "15min":
		return "minutes", "15", 25
	case "1day", "":
		return "days", "1", 1
	default:
		// Unrecognized interval string -- default to daily rather than
		// guessing a minute count that might silently request far too little
		// history.
		return "days", "1", 1
	}
}
