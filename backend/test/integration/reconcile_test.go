package integration

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"flowtrade/internal/broker"
	"flowtrade/internal/models"
	"flowtrade/internal/reconcile"
	"flowtrade/test/testutil"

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

	// The broker reports a position FlowTrade never placed an order for --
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

func TestReconcileReversesMOsRealCancelStatus(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	db.Create(&models.User{ID: userID, Email: "reconcile-cancel-" + code + "@example.com", PasswordHash: "x"})
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	db.Create(&conn)
	expiry := time.Now().Add(time.Hour)
	db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	})
	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "HDFCBANK", Side: "buy",
		OrderType: "market", Qty: 8, Status: "submitted",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-3003", IdempotencyKey: uuid.NewString(),
	}
	db.Create(&order)
	db.Create(&models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "live", Symbol: "HDFCBANK",
		Side: "buy", Qty: 8, Price: 1600, IntendedPrice: 1600, PriceSource: "stored_bar",
		ExecutedAt: time.Now(), Explanation: "{}",
	})

	// MO's real cancel status is "Cancel", not "Cancelled" -- this is the
	// exact string a real MO order book returns per
	// docs/motilal-oswal-openapi-reference.md. Before this fix, lowercasing
	// it to "cancel" never matched the didNotFill set, so a genuinely
	// cancelled MO order's provisional trade was silently never reversed.
	fake.orderBook = []broker.OrderResult{{BrokerOrderID: "BO-3003", Status: "Cancel"}}

	run := reconcile.Run(context.Background(), conn)
	if run.OrdersUpdated != 1 {
		t.Fatalf("OrdersUpdated = %d, want 1", run.OrdersUpdated)
	}

	var trades []models.Trade
	db.Where("order_id = ?", order.ID).Order("executed_at asc").Find(&trades)
	if len(trades) != 2 {
		t.Fatalf("expected the original trade plus one reversal for MO's real \"Cancel\" status, got %d trade(s)", len(trades))
	}
	if trades[1].Side != "sell" || trades[1].PriceSource != "reconciliation_reversal" {
		t.Errorf("reversal trade = side %q source %q, want an offsetting sell with source reconciliation_reversal",
			trades[1].Side, trades[1].PriceSource)
	}
}

func TestReconcileDoesNotAdjustOnPartialFill(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	db.Create(&models.User{ID: userID, Email: "reconcile-partial-" + code + "@example.com", PasswordHash: "x"})
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	db.Create(&conn)
	expiry := time.Now().Add(time.Hour)
	db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	})
	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "ICICIBANK", Side: "buy",
		OrderType: "market", Qty: 20, Status: "submitted",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-4004", IdempotencyKey: uuid.NewString(),
	}
	db.Create(&order)
	db.Create(&models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "live", Symbol: "ICICIBANK",
		Side: "buy", Qty: 20, Price: 1000, IntendedPrice: 1000, PriceSource: "stored_bar",
		ExecutedAt: time.Now(), Explanation: "{}",
	})

	// Only half filled so far, at a price that would trigger an adjustment
	// if this were mistaken for final. More fills may still arrive -- an
	// adjustment booked now would need to be redone (and would double-count
	// if it were) once the order actually settles.
	fake.orderBook = []broker.OrderResult{
		{BrokerOrderID: "BO-4004", Status: "Partial", FilledQty: 10, AvgPrice: 1050},
	}

	run := reconcile.Run(context.Background(), conn)
	if run.OrdersUpdated != 1 {
		t.Fatalf("OrdersUpdated = %d, want 1 (status itself still gets refreshed)", run.OrdersUpdated)
	}

	var trades []models.Trade
	db.Where("order_id = ?", order.ID).Find(&trades)
	if len(trades) != 1 {
		t.Errorf("expected no adjustment trade for a \"Partial\" fill, got %d trade(s) total", len(trades))
	}

	var refreshed models.Order
	db.First(&refreshed, "id = ?", order.ID)
	if refreshed.Status != "Partial" {
		t.Errorf("order status = %q, want Partial", refreshed.Status)
	}
}

func TestReconcileAdjustsFillPriceOnceOnFullyTradedFill(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	db.Create(&models.User{ID: userID, Email: "reconcile-adjust-" + code + "@example.com", PasswordHash: "x"})
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	db.Create(&conn)
	expiry := time.Now().Add(time.Hour)
	db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	})
	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "SBIN", Side: "buy",
		OrderType: "market", Qty: 15, Status: "submitted",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-5005", IdempotencyKey: uuid.NewString(),
	}
	db.Create(&order)
	db.Create(&models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "live", Symbol: "SBIN",
		Side: "buy", Qty: 15, Price: 600, IntendedPrice: 600, PriceSource: "stored_bar",
		ExecutedAt: time.Now(), Explanation: "{}",
	})

	fake.orderBook = []broker.OrderResult{
		{BrokerOrderID: "BO-5005", Status: "Traded", FilledQty: 15, AvgPrice: 604.5},
	}

	first := reconcile.Run(context.Background(), conn)
	if first.OrdersUpdated != 1 {
		t.Fatalf("first run: OrdersUpdated = %d, want 1", first.OrdersUpdated)
	}

	var trades []models.Trade
	db.Where("order_id = ?", order.ID).Find(&trades)
	if len(trades) != 2 {
		t.Fatalf("expected the original trade plus one adjustment, got %d trade(s)", len(trades))
	}

	// Re-running against the SAME already-applied "Traded" status must not
	// touch anything (bo.Status == lo.Status now, no mismatch), and even a
	// forced re-application (simulated below by resetting the local status)
	// must not double-adjust -- the idempotency guard is on the adjustment
	// itself, not just on the status comparison.
	db.Model(&models.Order{}).Where("id = ?", order.ID).Update("status", "submitted")
	second := reconcile.Run(context.Background(), conn)
	if second.OrdersUpdated != 1 {
		t.Fatalf("second run: OrdersUpdated = %d, want 1 (status was reset so it re-applies)", second.OrdersUpdated)
	}

	db.Where("order_id = ?", order.ID).Find(&trades)
	if len(trades) != 2 {
		t.Errorf("expected still exactly 2 trades after a second reconcile against the same terminal fill, got %d -- the adjustment must not be double-applied", len(trades))
	}
}

func TestReconcileBooksAProtectiveStopsFillItNeverHadATradeFor(t *testing.T) {
	db := testutil.RequireDB(t)
	code := "test_broker_" + uuid.NewString()[:8]
	fake := &fakeReconcileBroker{code: code}
	broker.Register(fake)

	userID := uuid.New()
	db.Create(&models.User{ID: userID, Email: "reconcile-stop-" + code + "@example.com", PasswordHash: "x"})
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: code, Status: "connected"}
	db.Create(&conn)
	expiry := time.Now().Add(time.Hour)
	db.Create(&models.BrokerCredential{
		ID: uuid.New(), BrokerConnectionID: conn.ID, AuthMode: "direct",
		SessionToken: "fake-session-token", SessionExpiresAt: &expiry, SessionExtra: "{}",
	})

	// The entry: already filled, has its own provisional trade booked at
	// submission (exactly what engine/live.go's place() does).
	entryOrder := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "TATASTEEL", Side: "buy",
		OrderType: "market", Qty: 100, Status: "Traded",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-6006-ENTRY", IdempotencyKey: uuid.NewString(),
	}
	db.Create(&entryOrder)
	db.Create(&models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &entryOrder.ID, Mode: "live", Symbol: "TATASTEEL",
		Side: "buy", Qty: 100, Price: 150, IntendedPrice: 150, PriceSource: "broker_submitted",
		ExecutedAt: time.Now(), Explanation: "{}",
	})

	// The protective stop: resting, no Trade at all -- nothing fills when a
	// stop is placed, only when it triggers (see
	// engine/live.go's placeProtectiveStop).
	stopOrder := models.Order{
		ID: uuid.New(), UserID: userID, AutomationID: nil, Mode: "live", Symbol: "TATASTEEL", Side: "sell",
		OrderType: "stop", Qty: 100, Status: "submitted",
		BrokerConnectionID: &conn.ID, BrokerOrderID: "BO-6006-STOP", IdempotencyKey: uuid.NewString(),
		Purpose: "protective_stop", ProtectsOrderID: &entryOrder.ID,
	}
	db.Create(&stopOrder)

	// The stop triggered and filled while nothing was watching.
	fake.orderBook = []broker.OrderResult{
		{BrokerOrderID: "BO-6006-STOP", Status: "Traded", FilledQty: 100, AvgPrice: 142},
	}

	run := reconcile.Run(context.Background(), conn)
	if run.OrdersUpdated != 1 {
		t.Fatalf("OrdersUpdated = %d, want 1", run.OrdersUpdated)
	}

	var stopTrades []models.Trade
	db.Where("order_id = ?", stopOrder.ID).Find(&stopTrades)
	if len(stopTrades) != 1 {
		t.Fatalf("expected exactly one newly-booked trade for the protective stop's fill, got %d", len(stopTrades))
	}
	got := stopTrades[0]
	if got.Side != "sell" || got.Qty != 100 || got.Price != 142 {
		t.Errorf("booked trade = side %q qty %v price %v, want sell/100/142", got.Side, got.Qty, got.Price)
	}
	wantPnL := (142.0 - 150.0) * 100.0
	if got.PnL != wantPnL {
		t.Errorf("PnL = %v, want %v (computed against the linked entry trade's price)", got.PnL, wantPnL)
	}
	if got.PriceSource != "reconciliation_backfill" {
		t.Errorf("PriceSource = %q, want reconciliation_backfill", got.PriceSource)
	}

	// Running again against the same already-applied status must not book
	// a second trade for the same fill.
	db.Model(&models.Order{}).Where("id = ?", stopOrder.ID).Update("status", "submitted")
	reconcile.Run(context.Background(), conn)
	db.Where("order_id = ?", stopOrder.ID).Find(&stopTrades)
	if len(stopTrades) != 1 {
		t.Errorf("expected still exactly 1 trade for the stop after a second reconcile run, got %d", len(stopTrades))
	}
}
