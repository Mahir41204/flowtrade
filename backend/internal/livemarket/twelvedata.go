package livemarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const twelveDataBaseURL = "https://api.twelvedata.com"

type TwelveDataClient struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

func NewTwelveDataClient(apiKey string) *TwelveDataClient {
	return &TwelveDataClient{
		apiKey:     apiKey,
		baseURL:    twelveDataBaseURL,
		httpClient: &http.Client{Timeout: 8 * time.Second},
	}
}

// nseSymbol converts a bare ticker ("RELIANCE") into the exchange-qualified
// form Twelve Data expects ("RELIANCE:NSE"). Every symbol in this codebase
// is an NSE stock (see internal/marketdata's NSESymbols), so this is not
// configurable per-call -- if a non-NSE market is added later, this is the
// one place that needs to change.
func nseSymbol(ticker string) string {
	return ticker + ":NSE"
}

func bareSymbol(qualified string) string {
	return strings.TrimSuffix(qualified, ":NSE")
}

// twelveDataError is the shape Twelve Data uses for error responses. It
// returns these with HTTP 200 as often as with a non-2xx status, so both
// have to be checked.
type twelveDataError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

func classifyError(status int, body []byte) error {
	var apiErr twelveDataError
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Status == "error" {
		if apiErr.Code == 429 {
			return ErrRateLimited
		}
		return fmt.Errorf("twelvedata: %s (code %d)", apiErr.Message, apiErr.Code)
	}
	if status == http.StatusTooManyRequests {
		return ErrRateLimited
	}
	if status >= 300 {
		return fmt.Errorf("twelvedata: unexpected status %d", status)
	}
	return nil
}

// quoteResponse fields all arrive as JSON strings from Twelve Data (even
// numeric ones), so they're parsed as strings and converted explicitly
// rather than relying on json.Unmarshal's numeric coercion.
type quoteResponse struct {
	Symbol        string `json:"symbol"`
	Close         string `json:"close"`
	Open          string `json:"open"`
	High          string `json:"high"`
	Low           string `json:"low"`
	PreviousClose string `json:"previous_close"`
	Change        string `json:"change"`
	PercentChange string `json:"percent_change"`
	Volume        string `json:"volume"`
	Timestamp     int64  `json:"timestamp"`
}

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func parseInt(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

func (q quoteResponse) toQuote() Quote {
	ts := time.Now()
	if q.Timestamp > 0 {
		ts = time.Unix(q.Timestamp, 0)
	}
	return Quote{
		Symbol:        bareSymbol(q.Symbol),
		Price:         parseFloat(q.Close),
		Change:        parseFloat(q.Change),
		ChangePercent: parseFloat(q.PercentChange),
		Open:          parseFloat(q.Open),
		High:          parseFloat(q.High),
		Low:           parseFloat(q.Low),
		PreviousClose: parseFloat(q.PreviousClose),
		Volume:        parseInt(q.Volume),
		Timestamp:     ts,
		Source:        "live",
	}
}

func (c *TwelveDataClient) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	if c.apiKey == "" {
		return nil, ErrNotConfigured
	}
	params.Set("apikey", c.apiKey)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if err := classifyError(res.StatusCode, body); err != nil {
		return nil, err
	}
	return body, nil
}

// Quotes fetches quotes for one or more bare tickers in a single request.
// Twelve Data's /quote endpoint returns a bare object when exactly one
// symbol is requested, but a map keyed by the qualified symbol when more
// than one is requested -- both shapes are handled here.
func (c *TwelveDataClient) Quotes(ctx context.Context, symbols []string) (map[string]Quote, error) {
	if len(symbols) == 0 {
		return map[string]Quote{}, nil
	}
	qualified := make([]string, len(symbols))
	for i, s := range symbols {
		qualified[i] = nseSymbol(s)
	}

	params := url.Values{"symbol": {strings.Join(qualified, ",")}}
	body, err := c.get(ctx, "/quote", params)
	if err != nil {
		return nil, err
	}

	result := make(map[string]Quote, len(symbols))

	if len(symbols) == 1 {
		var single quoteResponse
		if err := json.Unmarshal(body, &single); err != nil {
			return nil, fmt.Errorf("twelvedata: decoding single quote: %w", err)
		}
		q := single.toQuote()
		result[q.Symbol] = q
		return result, nil
	}

	var multi map[string]quoteResponse
	if err := json.Unmarshal(body, &multi); err != nil {
		return nil, fmt.Errorf("twelvedata: decoding batch quotes: %w", err)
	}
	for _, v := range multi {
		q := v.toQuote()
		result[q.Symbol] = q
	}
	return result, nil
}

type timeSeriesResponse struct {
	Values []struct {
		Datetime string `json:"datetime"`
		Open     string `json:"open"`
		High     string `json:"high"`
		Low      string `json:"low"`
		Close    string `json:"close"`
		Volume   string `json:"volume"`
	} `json:"values"`
	Status string `json:"status"`
}

// Candles fetches recent OHLCV bars. Twelve Data returns most-recent-first;
// this reverses to chronological order (oldest first), matching what the
// synthetic engine's GetCandles already returns so the frontend chart
// component doesn't need to special-case either source.
func (c *TwelveDataClient) Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]Candle, error) {
	params := url.Values{
		"symbol":     {nseSymbol(symbol)},
		"interval":   {interval},
		"outputsize": {strconv.Itoa(outputSize)},
	}
	body, err := c.get(ctx, "/time_series", params)
	if err != nil {
		return nil, err
	}

	var parsed timeSeriesResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("twelvedata: decoding time series: %w", err)
	}
	if parsed.Status == "error" {
		return nil, fmt.Errorf("twelvedata: time series error for %s", symbol)
	}

	candles := make([]Candle, 0, len(parsed.Values))
	const layout = "2006-01-02 15:04:05"
	const dateOnlyLayout = "2006-01-02"
	for _, v := range parsed.Values {
		t, err := time.Parse(layout, v.Datetime)
		if err != nil {
			t, _ = time.Parse(dateOnlyLayout, v.Datetime)
		}
		candles = append(candles, Candle{
			Time:   t,
			Open:   parseFloat(v.Open),
			High:   parseFloat(v.High),
			Low:    parseFloat(v.Low),
			Close:  parseFloat(v.Close),
			Volume: parseInt(v.Volume),
		})
	}
	// Reverse: Twelve Data gives newest-first.
	for i, j := 0, len(candles)-1; i < j; i, j = i+1, j-1 {
		candles[i], candles[j] = candles[j], candles[i]
	}
	return candles, nil
}
