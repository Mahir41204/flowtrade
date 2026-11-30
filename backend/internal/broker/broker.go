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
	"net/url"
	"time"
)

// ErrNotConfigured is returned when a broker has no app-level credentials
// configured at all (e.g. Motilal Oswal with no MOTILAL_APP_KEY set).
var ErrNotConfigured = errors.New("broker: not configured")

// ErrTradingNotConfigured is returned when a user hasn't connected this
// broker (no valid Session/Credentials yet) -- e.g. calling Positions
// before Login has ever succeeded for this connection.
var ErrTradingNotConfigured = errors.New("broker: this connection hasn't completed login yet")

// ErrNotImplemented is returned by every method on a broker that has no
// real adapter yet -- a placeholder registered so the broker is selectable
// ahead of a real integration being built (see stub.go).
var ErrNotImplemented = errors.New("broker: not implemented for this broker yet")

// Credentials is what a user supplies once, through the Connect flow (never
// from env vars -- see models.BrokerCredential, which stores these
// encrypted). Not every field applies to every broker; Motilal Oswal uses
// all four (see internal/broker/motilaloswal).
type Credentials struct {
	ExternalUserID string // the broker's own account/client identifier
	Password       string
	// DOB is Motilal Oswal's "2FA" value (date of birth, dd/mm/yyyy).
	// Renamed generically since other brokers may use a different
	// second-factor value in this slot.
	DOB string
	// TOTPSecret is a base32 authenticator-app secret. When present, the
	// adapter generates login codes itself (RFC 6238) for unattended daily
	// re-auth; when empty, Login may fall back to an OTP-based flow if the
	// broker supports one (not implemented for Motilal Oswal yet).
	TOTPSecret string
}

// Session is what Login returns and every other method requires. Callers
// (see api/handlers/broker.go's resolveSession) are responsible for
// persisting it and re-calling Login via the stored Credentials once
// ExpiresAt has passed -- adapters are stateless with respect to any single
// user's session, since one adapter instance is shared process-wide across
// every connected user.
type Session struct {
	Token     string
	ExpiresAt time.Time
	// ExternalUserID echoes Credentials.ExternalUserID -- several endpoints'
	// request bodies redundantly require the client/user identifier
	// alongside the auth headers.
	ExternalUserID string
	// Extra carries broker-specific secondary session state that doesn't
	// fit "one token" -- e.g. Motilal Oswal needs both an authtoken (Token)
	// and a separately-issued accesstoken (Extra["accesstoken"]) sent as
	// distinct headers on every call.
	Extra map[string]string
}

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
	// AlgoID is FlowTrade's local audit identifier (see risk.GenerateAlgoID),
	// not an exchange-issued algorithm identifier. Adapters must not pass it
	// to a broker's exchange algo-id field. It is retained here for adapter-
	// independent order auditing only.
	AlgoID string `json:"algo_id"`
}

// OrderResult's Status is the broker's own vocabulary (not this platform's
// canonical order-status enum) -- callers map it, they don't assume it.
type OrderResult struct {
	BrokerOrderID string `json:"broker_order_id"`
	Status        string `json:"status"`
	// OrderQty is the broker's total requested quantity from its order book.
	// It is distinct from FilledQty and is needed to verify asynchronous stop
	// resize requests before FlowTrade releases its live-order gate.
	OrderQty         float64 `json:"order_qty,omitempty"`
	FilledQty        float64 `json:"filled_qty"`
	AvgPrice         float64 `json:"avg_price"`
	Reason           string  `json:"reason"`
	LastModifiedTime string  `json:"last_modified_time,omitempty"`
	TradedToday      float64 `json:"traded_today,omitempty"`
	HasTradedToday   bool    `json:"-"`
}

// Broker is the platform's single broker adapter contract. Every method
// past Login takes the Session it returned -- for brokers like Motilal
// Oswal, even market data requires a completed per-user login, so there is
// no "server-wide" credential path the way a pure market-data vendor
// (see internal/livemarket) can have.
type Broker interface {
	Code() string
	DisplayName() string

	// Login authenticates with the given per-user Credentials and returns a
	// Session. Called on Connect, and again internally by callers whenever
	// a cached Session has expired.
	Login(ctx context.Context, creds Credentials) (Session, error)

	Quotes(ctx context.Context, session Session, symbols []string) (map[string]Quote, error)
	Candles(ctx context.Context, session Session, symbol string, interval string, outputSize int) ([]Candle, error)

	Positions(ctx context.Context, session Session) ([]Position, error)
	Holdings(ctx context.Context, session Session) ([]Holding, error)
	Balance(ctx context.Context, session Session) (Balance, error)

	PlaceOrder(ctx context.Context, session Session, req OrderRequest) (OrderResult, error)
	// ModifyOrder changes a still-resting (not yet filled/cancelled) order's
	// quantity and/or price -- e.g. widening a stop-loss's quantity after a
	// separate buy increased the position it protects. req carries the NEW
	// values; brokerOrderID identifies which existing order to change.
	ModifyOrder(ctx context.Context, session Session, brokerOrderID string, req OrderRequest) (OrderResult, error)
	CancelOrder(ctx context.Context, session Session, brokerOrderID string) error
	OrderBook(ctx context.Context, session Session) ([]OrderResult, error)
}

// HostedLoginBroker is implemented by brokers that support a portal-hosted
// login flow ("Model A": the user authenticates on the broker's own login
// page, so this app never sees their password) as a lower-liability
// alternative to Login's direct-credentials flow ("Model B"). The Connect
// UX defaults to this path for any broker that implements it (see
// api/handlers/broker.go) and only falls back to Login when the user
// explicitly opts into supplying their password for silent daily re-auth.
type HostedLoginBroker interface {
	Broker

	// HostedLoginURL returns the URL to send the user's browser to. The
	// broker redirects back to a callback URL registered out-of-band, in
	// the broker's own vendor/developer portal -- it isn't passed
	// per-request (see docs/motilal-oswal-openapi-reference.md).
	HostedLoginURL() (string, error)

	// CompleteHostedLogin exchanges the query parameters the broker's
	// redirect appended to that callback URL for a full Session.
	CompleteHostedLogin(ctx context.Context, callbackQuery url.Values) (Session, error)
}

// SandboxSessionBroker is an optional interface for brokers whose sandbox
// issues a static, app-scoped token instead of using the normal user OAuth
// flow. Sandbox sessions are only enabled by an explicit non-production
// configuration and are persisted with AuthMode "sandbox".
type SandboxSessionBroker interface {
	Broker
	SandboxSession() (Session, error)
}

// LogoutBroker is implemented by brokers whose API can actually end a
// session server-side. Disconnecting a BrokerConnection (handlers.Delete)
// only ever deleted this app's own copy of the credentials/session; for a
// broker with no explicit logout call, that's the whole story -- the next
// login is just a fresh one. For a broker that DOES track "is this
// apikey+userid pair already logged in" (confirmed live for Motilal Oswal:
// see motilaloswal.Client.Logout's doc comment), leaving that session live
// on the broker's own server after "disconnecting" here can make the very
// next reconnect attempt fail even though nothing in this app is broken.
// Best-effort and optional on purpose -- a failed or unsupported logout
// must never block a user from disconnecting their own account.
type LogoutBroker interface {
	Broker

	Logout(ctx context.Context, session Session) error
}
