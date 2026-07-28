package integration

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"ruleforge/internal/broker"
	"ruleforge/internal/models"
	"ruleforge/internal/reconcile"
	"ruleforge/test/testutil"

	"github.com/google/uuid"
)

// fakeReconcileBroker is a minimal broker.Broker whose OrderBook/Positions/
// Holdings/Balance responses (values AND errors) are set per test case --
// reused by both reconcile.Run and BrokerHandler.GetAccount's tests, not
// any real broker adapter.
type fakeReconcileBroker struct {
	code         string
	orderBook    []broker.OrderResult
	positions    []broker.Position
	positionsErr error
	holdings     []broker.Holding
	holdingsErr  error
	balance      broker.Balance
	balanceErr   error
}

func (f *fakeReconcileBroker) Code() string        { return f.code }
func (f *fakeReconcileBroker) DisplayName() string { return "Fake Broker" }
func (f *fakeReconcileBroker) Login(ctx context.Context, creds broker.Credentials) (broker.Session, error) {
	return broker.Session{}, nil
}
func (f *fakeReconcileBroker) Quotes(ctx context.Context, session broker.Session, symbols []string) (map[string]broker.Quote, error) {
	return nil, nil
}
func (f *fakeReconcileBroker) Candles(ctx context.Context, session broker.Session, symbol, interval string, outputSize int) ([]broker.Candle, error) {
	return nil, nil
}
func (f *fakeReconcileBroker) Positions(ctx context.Context, session broker.Session) ([]broker.Position, error) {
	return f.positions, f.positionsErr
}
func (f *fakeReconcileBroker) Holdings(ctx context.Context, session broker.Session) ([]broker.Holding, error) {
	return f.holdings, f.holdingsErr
}
func (f *fakeReconcileBroker) Balance(ctx context.Context, session broker.Session) (broker.Balance, error) {
	return f.balance, f.balanceErr
}
func (f *fakeReconcileBroker) PlaceOrder(ctx context.Context, session broker.Session, req broker.OrderRequest) (broker.OrderResult, error) {
	return broker.OrderResult{}, nil
}
func (f *fakeReconcileBroker) ModifyOrder(ctx context.Context, session broker.Session, brokerOrderID string, req broker.OrderRequest) (broker.OrderResult, error) {
	return broker.OrderResult{}, nil
}
func (f *fakeReconcileBroker) CancelOrder(ctx context.Context, session broker.Session, brokerOrderID string) error {
	return nil
}
func (f *fakeReconcileBroker) OrderBook(ctx context.Context, session broker.Session) ([]broker.OrderResult, error) {
	return f.orderBook, nil
}

func TestReconcileRefreshesOrderStatusAndReversesAnUnfilledTrade(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]

	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	if err := db.Create(&models.User{ID: userID, Email: "reconcile-" + code + "@example.com", PasswordHash: "x"}).Error; err != nil {
		t.Fatalf("failed to seed user: %v", err)
	}

	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("failed to seed broker connection: %v", err)
	}
	expiry := time.Now().Add(time.Hour)
	cred := models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	}
	if err := db.Create(&cred).Error; err != nil {
		t.Fatalf("failed to seed broker credential: %v", err)
	}

	portfolio := models.Portfolio{ID: uuid.New(), UserID: userID, Mode: "live", Cash: 500000}
	if err := db.Create(&portfolio).Error; err != nil {
		t.Fatalf("failed to seed portfolio: %v", err)
	}

	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "RELIANCE", Side: "buy",
		OrderType: "market", Qty: 10, Status: "submitted",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-1001", IdempotencyKey: uuid.NewString(),
	}
	if err := db.Create(&order).Error; err != nil {
		t.Fatalf("failed to seed order: %v", err)
	}
	trade := models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "live", Symbol: "RELIANCE",
		Side: "buy", Qty: 10, Price: 2500, IntendedPrice: 2500, PriceSource: "stored_bar",
		ExecutedAt: time.Now(), Explanation: "{}",
	}
	if err := db.Create(&trade).Error; err != nil {
		t.Fatalf("failed to seed trade: %v", err)
	}

	// The broker now reports this order as rejected -- the provisional fill
	// booked at submission was wrong and must be reversed.
	fake.orderBook = []broker.OrderResult{
		{BrokerOrderID: "BO-1001", Status: "rejected", Reason: "insufficient margin"},
	}

	run := reconcile.Run(context.Background(), conn)

	if run.Status != "discrepancies_found" {
		t.Errorf("run.Status = %q, want discrepancies_found", run.Status)
	}
	if run.OrdersChecked != 1 || run.OrdersUpdated != 1 {
		t.Errorf("run.OrdersChecked=%d run.OrdersUpdated=%d, want 1/1", run.OrdersChecked, run.OrdersUpdated)
	}

	var refreshed models.Order
	if err := db.First(&refreshed, "id = ?", order.ID).Error; err != nil {
		t.Fatalf("failed to reload order: %v", err)
	}
	if refreshed.Status != "rejected" {
		t.Errorf("order status = %q, want rejected -- reconcile must correct the local status from the broker's report", refreshed.Status)
	}

	var trades []models.Trade
	if err := db.Where("order_id = ?", order.ID).Order("executed_at asc").Find(&trades).Error; err != nil {
		t.Fatalf("failed to reload trades: %v", err)
	}
	if len(trades) != 2 {
		t.Fatalf("expected the original trade plus one reversal, got %d trade(s)", len(trades))
	}
	reversal := trades[1]
	if reversal.Side != "sell" || reversal.Qty != 10 {
		t.Errorf("reversal trade = side %q qty %v, want an offsetting sell of qty 10", reversal.Side, reversal.Qty)
	}
	if reversal.PriceSource != "reconciliation_reversal" {
		t.Errorf("reversal trade PriceSource = %q, want reconciliation_reversal", reversal.PriceSource)
	}
	// The original trade row itself must be untouched -- corrections are
	// new rows, never edits (CLAUDE.md's append-only rule).
	var original models.Trade
	if err := db.First(&original, "id = ?", trade.ID).Error; err != nil {
		t.Fatalf("failed to reload the original trade: %v", err)
	}
	if original.Side != "buy" || original.Qty != 10 {
		t.Error("the original trade row was mutated -- corrections must be new rows, never edits")
	}
}

func TestReconcileIsIdempotentAcrossRuns(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	db.Create(&models.User{ID: userID, Email: "reconcile2-" + code + "@example.com", PasswordHash: "x"})
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	db.Create(&conn)
	expiry := time.Now().Add(time.Hour)
	db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	})
	db.Create(&models.Portfolio{ID: uuid.New(), UserID: userID, Mode: "live", Cash: 500000})
	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "TCS", Side: "buy",
		OrderType: "market", Qty: 5, Status: "submitted",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-2002", IdempotencyKey: uuid.NewString(),
	}
	db.Create(&order)
	db.Create(&models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "live", Symbol: "TCS",
		Side: "buy", Qty: 5, Price: 3800, IntendedPrice: 3800, PriceSource: "stored_bar",
		ExecutedAt: time.Now(), Explanation: "{}",
	})

	fake.orderBook = []broker.OrderResult{{BrokerOrderID: "BO-2002", Status: "cancelled"}}

	first := reconcile.Run(context.Background(), conn)
	if first.OrdersUpdated != 1 {
		t.Fatalf("first run: OrdersUpdated = %d, want 1", first.OrdersUpdated)
	}

	// A second run against the SAME already-cancelled status must not
	// reverse the trade a second time -- the status now matches (no
	// mismatch to correct), so nothing should change.
	second := reconcile.Run(context.Background(), conn)
	if second.OrdersUpdated != 0 {
		t.Errorf("second run: OrdersUpdated = %d, want 0 (status already matches, nothing to correct)", second.OrdersUpdated)
	}

	var trades []models.Trade
	db.Where("order_id = ?", order.ID).Find(&trades)
	if len(trades) != 2 {
		t.Errorf("expected exactly 2 trades (original + one reversal) after two runs, got %d -- reconciliation must not double-reverse", len(trades))
	}
}

func TestReconcileFlagsUntrackedPositions(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	db.Create(&models.User{ID: userID, Email: "reconcile3-" + code + "@example.com", PasswordHash: "x"})
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	db.Create(&conn)
	expiry := time.Now().Add(time.Hour)
	db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	})

	// The broker reports a position RuleForge never placed an order for --
	// e.g. the user traded directly in the broker's own app.
	fake.positions = []broker.Position{{Symbol: "INFY", Qty: 15, AvgPrice: 1500}}

	run := reconcile.Run(context.Background(), conn)

	if run.Status != "discrepancies_found" {
		t.Fatalf("run.Status = %q, want discrepancies_found", run.Status)
	}
	var found []struct {
		Type   string `json:"type"`
		Symbol string `json:"symbol"`
	}
	if err := json.Unmarshal([]byte(run.Discrepancies), &found); err != nil {
		t.Fatalf("failed to parse discrepancies JSON: %v", err)
	}
	untracked := false
	for _, d := range found {
		if d.Type == "untracked_position" && d.Symbol == "INFY" {
			untracked = true
		}
	}
	if !untracked {
		t.Errorf("expected an untracked_position discrepancy for INFY, got: %+v", found)
	}
}

func TestReconcileFailsGracefullyWithNoAdapterRegistered(t *testing.T) {
	testutil.RequireDB(t)
	conn := models.BrokerConnection{ID: uuid.New(), UserID: uuid.New(), Broker: "no_such_broker_registered", Status: "connected"}

	run := reconcile.Run(context.Background(), conn)

	if run.Status != "error" {
		t.Errorf("run.Status = %q, want error", run.Status)
	}
	if run.ErrorMessage == "" {
		t.Error("run.ErrorMessage is empty -- a failed run must record why, it's the audit record")
	}
}
