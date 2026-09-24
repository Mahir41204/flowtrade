package livemarket

import (
	"context"
	"errors"
	"time"
)

// ErrRateLimited is returned by a Provider when the upstream API has
// rejected a request for exceeding its rate limit. Service treats this
// distinctly from other errors: it serves stale cache or falls back to
// the synthetic engine instead of surfacing an error to the caller.
var ErrRateLimited = errors.New("livemarket: upstream rate limit exceeded")

// ErrNotConfigured is returned when no API key is configured. Service
// treats this the same way as ErrRateLimited (fall back silently) --
// running with no key at all is a fully supported mode, not a failure.
var ErrNotConfigured = errors.New("livemarket: no API key configured")

type Quote struct {
	Symbol        string    `json:"symbol"`
	Price         float64   `json:"price"`
	Change        float64   `json:"change"`
	ChangePercent float64   `json:"change_percent"`
	Open          float64   `json:"open"`
	High          float64   `json:"high"`
	Low           float64   `json:"low"`
	PreviousClose float64   `json:"previous_close"`
	Volume        int64     `json:"volume"`
	Timestamp     time.Time `json:"timestamp"`
	// Source is "live" for a real upstream quote, "eod" for a real but
	// end-of-day-only series (single-stock futures -- see
	// handlers.futuresQuoteFromStore, NSE bhavcopy is published once daily,
	// there is no intraday tick to serve), or "synthetic" when served from
	// the fallback engine (no API key, rate-limited, or the upstream call
	// failed) -- always shown in the API response so the frontend can label
	// it honestly rather than imply everything is real or everything is live.
	Source string `json:"source"`
}

type Candle struct {
	Time   time.Time `json:"time"`
	Open   float64   `json:"open"`
	High   float64   `json:"high"`
	Low    float64   `json:"low"`
	Close  float64   `json:"close"`
	Volume int64     `json:"volume"`
}

// Provider fetches real market data from an upstream vendor. The only
// implementation today is Twelve Data (twelvedata.go), but Service depends
// on this interface, not the concrete type, so tests can inject a fake.
type Provider interface {
	// Quotes fetches current quotes for one or more symbols in a single
	// upstream call where the provider supports batching.
	Quotes(ctx context.Context, symbols []string) (map[string]Quote, error)
	// Candles fetches recent OHLCV bars, most recent last.
	Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]Candle, error)
}
