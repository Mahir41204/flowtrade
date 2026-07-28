package broker

import "context"

// stubBroker is a placeholder Broker: it satisfies the interface so the
// broker is selectable/listable ahead of a real adapter being built, but
// every operation reports ErrNotImplemented. Used for every broker besides
// Motilal Oswal today, per plan: prove the pipeline end-to-end with one
// real broker before building the rest.
type stubBroker struct {
	code        string
	displayName string
}

func NewStub(code, displayName string) Broker {
	return &stubBroker{code: code, displayName: displayName}
}

// IsStub reports whether b is a placeholder adapter (see NewStub above) --
// every operation on one returns ErrNotImplemented. Used by deployment
// gates that need to tell "a broker connection exists" apart from "a broker
// connection that can actually place a real order" -- see the "live" mode
// gate in api/handlers/automation.go's Create. Without this, a user could
// deploy a real-money automation against one of the frontend's disclosed
// "simulated" broker connections (Zerodha, Groww, etc. -- see
// routes/_authenticated/app/brokers.tsx) and clear the entire live-deploy
// gate (paper probation, KYC, SEBI registration, the "I understand this is
// real money" checkbox) only to have every single order silently error with
// ErrNotImplemented once the engine actually tried to place one.
func IsStub(b Broker) bool {
	_, ok := b.(*stubBroker)
	return ok
}

func (s *stubBroker) Code() string        { return s.code }
func (s *stubBroker) DisplayName() string { return s.displayName }

func (s *stubBroker) Login(ctx context.Context, creds Credentials) (Session, error) {
	return Session{}, ErrNotImplemented
}

func (s *stubBroker) Quotes(ctx context.Context, session Session, symbols []string) (map[string]Quote, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Candles(ctx context.Context, session Session, symbol string, interval string, outputSize int) ([]Candle, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Positions(ctx context.Context, session Session) ([]Position, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Holdings(ctx context.Context, session Session) ([]Holding, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Balance(ctx context.Context, session Session) (Balance, error) {
	return Balance{}, ErrNotImplemented
}

func (s *stubBroker) PlaceOrder(ctx context.Context, session Session, req OrderRequest) (OrderResult, error) {
	return OrderResult{}, ErrNotImplemented
}

func (s *stubBroker) ModifyOrder(ctx context.Context, session Session, brokerOrderID string, req OrderRequest) (OrderResult, error) {
	return OrderResult{}, ErrNotImplemented
}

func (s *stubBroker) CancelOrder(ctx context.Context, session Session, brokerOrderID string) error {
	return ErrNotImplemented
}

func (s *stubBroker) OrderBook(ctx context.Context, session Session) ([]OrderResult, error) {
	return nil, ErrNotImplemented
}

// stubDisplayNames lists every broker code the platform recognizes in the
// Connect flow (see api/handlers/broker.go's ConnectBrokerRequest) but
// hasn't built a real integration for yet.
var stubDisplayNames = map[string]string{
	"zerodha":  "Zerodha",
	"groww":    "Groww",
	"upstox":   "Upstox",
	"angelone": "Angel One",
	"dhan":     "Dhan",
}

// RegisterStubs registers empty placeholder adapters for every broker code
// without a real integration. Call once at startup, before registering any
// real adapter for one of these same codes (Register overwrites by code).
func RegisterStubs() {
	for code, name := range stubDisplayNames {
		Register(NewStub(code, name))
	}
}
