// Package broker defines the platform's single Broker Adapter Layer: one
// interface every brokerage integration implements, so strategy/risk/OMS
// code never depends on a specific broker's API shape. See
// docs/description.md's "Broker Integration Layer" section: authentication,
// session management, order submission/cancellation, position/portfolio/
// balance retrieval, execution confirmation, error handling -- all hidden
// behind this contract. Adding a new broker means implementing Broker once;
// no other package should import a broker-specific SDK.
package broker

import (
	"context"
	"errors"
	"time"
)

// ErrNotConfigured is returned when a broker has no credentials at all.
var ErrNotConfigured = errors.New("broker: not configured")

// ErrTradingNotConfigured is returned by any account-shaped operation
// (positions, holdings, balance, orders) when a broker has market-data
// credentials but not trading credentials yet -- distinct from
// ErrNotConfigured because for XTS-based brokers (Motilal Oswal) these are
// two independent credential pairs, and market data can work while trading
// stays disabled.
var ErrTradingNotConfigured = errors.New("broker: trading credentials not configured yet")

// ErrNotImplemented is returned by every method on a broker that has no
// real adapter yet -- a placeholder registered so the broker is selectable
// ahead of a real integration being built (see stub.go).
var ErrNotImplemented = errors.New("broker: not implemented for this broker yet")

type Quote struct {
	Symbol        string    `json:"symbol"`
	Price         float64   `json:"price"`
	Open          float64   `json:"open"`
	High          float64   `json:"high"`
	Low           float64   `json:"low"`
	PreviousClose float64   `json:"previous_close"`
	Volume        int64     `json:"volume"`
	Timestamp     time.Time `json:"timestamp"`
}

type Candle struct {
	Time   time.Time `json:"time"`
	Open   float64   `json:"open"`
	High   float64   `json:"high"`
	Low    float64   `json:"low"`
	Close  float64   `json:"close"`
	Volume int64     `json:"volume"`
}

// Position is a broker-reported intraday/derivative position -- distinct
// from Holding (settled, T+1 demat holdings).
type Position struct {
	Symbol   string  `json:"symbol"`
	Qty      float64 `json:"qty"`
	AvgPrice float64 `json:"avg_price"`
	LTP      float64 `json:"ltp"`
	Product  string  `json:"product"` // broker's own product code, e.g. "CNC", "MIS", "NRML"
}

type Holding struct {
	Symbol   string  `json:"symbol"`
	Qty      float64 `json:"qty"`
	AvgPrice float64 `json:"avg_price"`
	LTP      float64 `json:"ltp"`
}

type Balance struct {
	AvailableCash float64 `json:"available_cash"`
	MarginUsed    float64 `json:"margin_used"`
	Total         float64 `json:"total"`
}

type OrderRequest struct {
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side"` // "buy" | "sell"
	Qty          float64 `json:"qty"`
	OrderType    string  `json:"order_type"` // "market" | "limit" | "stop"
	Price        float64 `json:"price"`
	TriggerPrice float64 `json:"trigger_price"`
	Product      string  `json:"product"`
}

// OrderResult's Status is the broker's own vocabulary (not this platform's
// canonical order-status enum) -- callers map it, they don't assume it.
type OrderResult struct {
	BrokerOrderID string  `json:"broker_order_id"`
	Status        string  `json:"status"`
	FilledQty     float64 `json:"filled_qty"`
	AvgPrice      float64 `json:"avg_price"`
	Reason        string  `json:"reason"`
}

// Broker is the platform's single broker adapter contract.
type Broker interface {
	Code() string
	DisplayName() string

	// Connect establishes/validates a session. Called when a user connects
	// the broker, and safe to call again to re-validate credentials.
	Connect(ctx context.Context) error

	Quotes(ctx context.Context, symbols []string) (map[string]Quote, error)
	Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]Candle, error)

	Positions(ctx context.Context) ([]Position, error)
	Holdings(ctx context.Context) ([]Holding, error)
	Balance(ctx context.Context) (Balance, error)

	PlaceOrder(ctx context.Context, req OrderRequest) (OrderResult, error)
	CancelOrder(ctx context.Context, brokerOrderID string) error
	OrderBook(ctx context.Context) ([]OrderResult, error)
}
