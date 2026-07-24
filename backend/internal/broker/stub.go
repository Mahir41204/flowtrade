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

func (s *stubBroker) Code() string        { return s.code }
func (s *stubBroker) DisplayName() string { return s.displayName }

func (s *stubBroker) Connect(ctx context.Context) error { return ErrNotImplemented }

func (s *stubBroker) Quotes(ctx context.Context, symbols []string) (map[string]Quote, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Candles(ctx context.Context, symbol string, interval string, outputSize int) ([]Candle, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Positions(ctx context.Context) ([]Position, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Holdings(ctx context.Context) ([]Holding, error) {
	return nil, ErrNotImplemented
}

func (s *stubBroker) Balance(ctx context.Context) (Balance, error) {
	return Balance{}, ErrNotImplemented
}

func (s *stubBroker) PlaceOrder(ctx context.Context, req OrderRequest) (OrderResult, error) {
	return OrderResult{}, ErrNotImplemented
}

func (s *stubBroker) CancelOrder(ctx context.Context, brokerOrderID string) error {
	return ErrNotImplemented
}

func (s *stubBroker) OrderBook(ctx context.Context) ([]OrderResult, error) {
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
