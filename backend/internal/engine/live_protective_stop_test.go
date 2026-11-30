package engine

import (
	"context"
	"errors"
	"testing"

	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// requireEngineTestDB is a minimal, local stand-in for test/testutil.RequireDB
// -- not imported directly because test/testutil pulls in internal/api,
// which imports this package, and this file needs package engine (not
// engine_test) to reach LiveRuntime's unexported cancelProtectiveStop.
func requireEngineTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "engine")
	database.DB = db
	return db
}

// fakeStopBroker is a minimal broker.Broker for this file's tests only --
// CancelOrder's behavior is set per test case, everything else is unused.
type fakeStopBroker struct {
	code        string
	cancelErr   error
	cancelCalls []string
	// restingOrderIDs is what OrderBook() reports as currently resting --
	// nil means "empty book" (nothing resting), used to simulate an order
	// that has aged out of the broker's own order book entirely. Tests that
	// want a GENUINELY stuck cancel (the order still resting, but the
	// cancel call itself keeps failing) must list that order's ID here, or
	// cancelProtectiveStop's aged-out check will treat it as resolved.
	restingOrderIDs []string
}

func (f *fakeStopBroker) Code() string        { return f.code }
func (f *fakeStopBroker) DisplayName() string { return "Fake Stop Broker" }
func (f *fakeStopBroker) Login(ctx context.Context, creds broker.Credentials) (broker.Session, error) {
	return broker.Session{}, nil
}
func (f *fakeStopBroker) Quotes(ctx context.Context, session broker.Session, symbols []string) (map[string]broker.Quote, error) {
	return nil, nil
}
func (f *fakeStopBroker) Candles(ctx context.Context, session broker.Session, symbol, interval string, outputSize int) ([]broker.Candle, error) {
	return nil, nil
}
func (f *fakeStopBroker) Positions(ctx context.Context, session broker.Session) ([]broker.Position, error) {
	return nil, nil
}
func (f *fakeStopBroker) Holdings(ctx context.Context, session broker.Session) ([]broker.Holding, error) {
	return nil, nil
}
func (f *fakeStopBroker) Balance(ctx context.Context, session broker.Session) (broker.Balance, error) {
	return broker.Balance{}, nil
}
func (f *fakeStopBroker) PlaceOrder(ctx context.Context, session broker.Session, req broker.OrderRequest) (broker.OrderResult, error) {
	return broker.OrderResult{BrokerOrderID: "BO-FAKE", Status: "submitted"}, nil
}
func (f *fakeStopBroker) ModifyOrder(ctx context.Context, session broker.Session, brokerOrderID string, req broker.OrderRequest) (broker.OrderResult, error) {
	return broker.OrderResult{}, nil
}
func (f *fakeStopBroker) CancelOrder(ctx context.Context, session broker.Session, brokerOrderID string) error {
	f.cancelCalls = append(f.cancelCalls, brokerOrderID)
	return f.cancelErr
}
func (f *fakeStopBroker) OrderBook(ctx context.Context, session broker.Session) ([]broker.OrderResult, error) {
	out := make([]broker.OrderResult, 0, len(f.restingOrderIDs))
	for _, id := range f.restingOrderIDs {
		out = append(out, broker.OrderResult{BrokerOrderID: id, Status: "submitted"})
	}
	return out, nil
}

func TestConfirmedOrderFillQtyUsesOnlyBrokerConfirmedQuantity(t *testing.T) {
	orders := []broker.OrderResult{
		{BrokerOrderID: "other", Status: "Traded", FilledQty: 10},
		{BrokerOrderID: "entry", Status: "Partial", FilledQty: 3},
	}
	got, err := confirmedOrderFillQty(orders, "entry", 10)
	if err != nil {
		t.Fatalf("confirmedOrderFillQty returned error: %v", err)
	}
	if got != 3 {
		t.Fatalf("confirmedOrderFillQty = %v, want filled quantity 3", got)
	}
}

func TestConfirmedOrderFillQtyRejectsUnfilledOrUnsafeState(t *testing.T) {
	tests := []struct {
		name   string
		orders []broker.OrderResult
	}{
		{name: "accepted but not filled", orders: []broker.OrderResult{{BrokerOrderID: "entry", Status: "Sent"}}},
		{name: "no quantity", orders: []broker.OrderResult{{BrokerOrderID: "entry", Status: "Traded"}}},
		{name: "fill exceeds submission", orders: []broker.OrderResult{{BrokerOrderID: "entry", Status: "Traded", FilledQty: 11}}},
		{name: "missing order", orders: []broker.OrderResult{{BrokerOrderID: "other", Status: "Traded", FilledQty: 2}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := confirmedOrderFillQty(tt.orders, "entry", 10); err == nil {
				t.Fatalf("confirmedOrderFillQty = %v, want an error", got)
			}
		})
	}
}

func TestUnresolvedLiveOrderBlocksUntilTerminalReconciliationStatus(t *testing.T) {
	db := requireEngineTestDB(t)
	automationID := uuid.New()
	order := models.Order{
		ID: uuid.New(), UserID: uuid.New(), AutomationID: &automationID, Mode: "live",
		Symbol: "RELIANCE", Side: "buy", OrderType: "market", Qty: 10,
		Status: "submitted", BrokerOrderID: "BO-PENDING-1", IdempotencyKey: uuid.NewString(),
	}
	if err := db.Create(&order).Error; err != nil {
		t.Fatalf("seed pending order: %v", err)
	}
	blocked, err := unresolvedLiveOrder(automationID, "RELIANCE")
	if err != nil || !blocked {
		t.Fatalf("unresolvedLiveOrder = (%v, %v), want block while submitted", blocked, err)
	}
	if err := db.Model(&order).Update("status", "Traded").Error; err != nil {
		t.Fatalf("mark order terminal: %v", err)
	}
	blocked, err = unresolvedLiveOrder(automationID, "RELIANCE")
	if err != nil || blocked {
		t.Fatalf("unresolvedLiveOrder = (%v, %v), want allow after terminal reconciliation", blocked, err)
	}
}

func TestUnresolvedProtectiveStopResizeBlocksNewActions(t *testing.T) {
	db := requireEngineTestDB(t)
	for _, status := range []string{"protection_resize_preflight", "protection_resize_submitting", "protection_resize_pending", "protection_resize_unknown"} {
		t.Run(status, func(t *testing.T) {
			automationID := uuid.New()
			order := models.Order{
				ID: uuid.New(), UserID: uuid.New(), AutomationID: &automationID, Mode: "live",
				Symbol: "RELIANCE", Side: "sell", OrderType: "stop", Qty: 10,
				Status: status, BrokerOrderID: "BO-STOP-RESIZE-" + uuid.NewString(),
				IdempotencyKey: uuid.NewString(), Purpose: "protective_stop",
			}
			if err := db.Create(&order).Error; err != nil {
				t.Fatalf("seed resize-pending stop: %v", err)
			}
			blocked, err := unresolvedLiveOrder(automationID, "RELIANCE")
			if err != nil || !blocked {
				t.Fatalf("unresolvedLiveOrder = (%v, %v), want block during %s", blocked, err, status)
			}
		})
	}
}

func TestCancelProtectiveStopIsANoOpWhenNoneExists(t *testing.T) {
	requireEngineTestDB(t)
	fake := &fakeStopBroker{code: "test_stop_broker_" + uuid.NewString()[:8]}
	auto := models.Automation{ID: uuid.New(), UserID: uuid.New(), StrategyID: uuid.New()}

	s := &LiveRuntime{logger: zap.NewNop()}
	ok := s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "RELIANCE")

	if !ok {
		t.Error("cancelProtectiveStop returned false with no protective stop on file -- should be a no-op success")
	}
	if len(fake.cancelCalls) != 0 {
		t.Errorf("expected no CancelOrder call, got %d", len(fake.cancelCalls))
	}
}

func TestCancelProtectiveStopCancelsAndMarksTheOrder(t *testing.T) {
	db := requireEngineTestDB(t)
	fake := &fakeStopBroker{code: "test_stop_broker_" + uuid.NewString()[:8]}
	auto := models.Automation{ID: uuid.New(), UserID: uuid.New(), StrategyID: uuid.New()}

	stop := models.Order{
		ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: "live",
		Symbol: "RELIANCE", Side: "sell", OrderType: "stop", Qty: 10, Status: "submitted",
		BrokerOrderID: "BO-STOP-1", IdempotencyKey: uuid.NewString(),
		Purpose: "protective_stop",
	}
	if err := db.Create(&stop).Error; err != nil {
		t.Fatalf("failed to seed protective stop order: %v", err)
	}

	s := &LiveRuntime{logger: zap.NewNop()}
	ok := s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "RELIANCE")

	if !ok {
		t.Fatal("cancelProtectiveStop returned false when the broker cancel succeeded")
	}
	if len(fake.cancelCalls) != 1 || fake.cancelCalls[0] != "BO-STOP-1" {
		t.Errorf("CancelOrder calls = %v, want exactly one call for BO-STOP-1", fake.cancelCalls)
	}

	var refreshed models.Order
	db.First(&refreshed, "id = ?", stop.ID)
	if refreshed.Status != "cancelled" {
		t.Errorf("stop order status = %q, want cancelled", refreshed.Status)
	}
}

func TestCancelProtectiveStopDefersTheExitWhenCancelFails(t *testing.T) {
	requireEngineTestDB(t)
	db := database.DB
	// restingOrderIDs includes the stop's own broker order ID: this test is
	// specifically about a GENUINELY stuck cancel (still resting at the
	// broker, but the cancel call itself fails), not the aged-out-of-the-
	// order-book case covered separately below.
	fake := &fakeStopBroker{code: "test_stop_broker_" + uuid.NewString()[:8], cancelErr: errors.New("broker: cancel failed"), restingOrderIDs: []string{"BO-STOP-2"}}
	auto := models.Automation{ID: uuid.New(), UserID: uuid.New(), StrategyID: uuid.New()}

	stop := models.Order{
		ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: "live",
		Symbol: "TCS", Side: "sell", OrderType: "stop", Qty: 5, Status: "submitted",
		BrokerOrderID: "BO-STOP-2", IdempotencyKey: uuid.NewString(),
		Purpose: "protective_stop",
	}
	if err := db.Create(&stop).Error; err != nil {
		t.Fatalf("failed to seed protective stop order: %v", err)
	}

	s := &LiveRuntime{logger: zap.NewNop()}
	ok := s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "TCS")

	// Deferring (not proceeding with the exit) is the whole point here: a
	// strategy exit going out while the stop might still be live at the
	// broker risks selling the position twice.
	if ok {
		t.Fatal("cancelProtectiveStop returned true when the broker cancel failed -- the exit must be deferred, not proceed")
	}

	var refreshed models.Order
	db.First(&refreshed, "id = ?", stop.ID)
	if refreshed.Status != "submitted" {
		t.Errorf("stop order status = %q, want unchanged (submitted) since cancel failed", refreshed.Status)
	}
}

// TestCancelProtectiveStopRateLimitsRepeatedFailureNotifications guards
// against the alert-storm bug found 2026-09-16: this path retries every
// liveTickInterval (60s) for as long as the broker cancel keeps failing, and
// until this fix notified on every single retry -- one held position stuck
// on a broker-side error spent a whole trading day emitting a "trade_rejected"
// notification once a minute. Two consecutive failures for the same
// (automation, symbol) must only ever produce one notification row.
func TestCancelProtectiveStopRateLimitsRepeatedFailureNotifications(t *testing.T) {
	db := requireEngineTestDB(t)
	// restingOrderIDs: this test is about the genuinely-stuck path (repeated
	// cancel failures on a stop still resting at the broker), not the
	// aged-out-of-the-order-book path covered separately below.
	fake := &fakeStopBroker{code: "test_stop_broker_" + uuid.NewString()[:8], cancelErr: errors.New("broker: cancel failed"), restingOrderIDs: []string{"BO-STOP-4"}}
	auto := models.Automation{ID: uuid.New(), UserID: uuid.New(), StrategyID: uuid.New()}

	stop := models.Order{
		ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: "live",
		Symbol: "WIPRO", Side: "sell", OrderType: "stop", Qty: 7, Status: "submitted",
		BrokerOrderID: "BO-STOP-4", IdempotencyKey: uuid.NewString(),
		Purpose: "protective_stop",
	}
	if err := db.Create(&stop).Error; err != nil {
		t.Fatalf("failed to seed protective stop order: %v", err)
	}

	s := &LiveRuntime{logger: zap.NewNop()}
	s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "WIPRO")
	s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "WIPRO")

	if len(fake.cancelCalls) != 2 {
		t.Fatalf("expected the broker cancel to still be retried every call, got %d attempts", len(fake.cancelCalls))
	}

	var count int64
	db.Model(&models.Notification{}).
		Where("user_id = ? AND kind = ?", auto.UserID, "trade_rejected").
		Count(&count)
	if count != 1 {
		t.Errorf("notification count after 2 consecutive cancel failures = %d, want 1 (rate-limited)", count)
	}
}

func TestCancelProtectiveStopSkipsAnAlreadyResolvedStop(t *testing.T) {
	db := requireEngineTestDB(t)
	fake := &fakeStopBroker{code: "test_stop_broker_" + uuid.NewString()[:8]}
	auto := models.Automation{ID: uuid.New(), UserID: uuid.New(), StrategyID: uuid.New()}

	stop := models.Order{
		ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: "live",
		Symbol: "INFY", Side: "sell", OrderType: "stop", Qty: 3, Status: "Traded",
		BrokerOrderID: "BO-STOP-3", IdempotencyKey: uuid.NewString(),
		Purpose: "protective_stop",
	}
	if err := db.Create(&stop).Error; err != nil {
		t.Fatalf("failed to seed protective stop order: %v", err)
	}

	s := &LiveRuntime{logger: zap.NewNop()}
	ok := s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "INFY")

	if !ok {
		t.Error("cancelProtectiveStop returned false for an already-Traded stop -- nothing left to cancel")
	}
	if len(fake.cancelCalls) != 0 {
		t.Errorf("expected no CancelOrder call against an already-resolved stop, got %d", len(fake.cancelCalls))
	}
}

// TestCancelProtectiveStopProceedsWhenOrderHasAgedOutOfTheBroker guards
// against the ACTUAL root cause of the 2026-09-16 alert storm (the earlier
// rate-limit fix only muted the symptom): a protective stop whose local
// status is still non-terminal, but which the broker's OWN current order
// book no longer lists at all -- e.g. it resolved there days ago and aged
// out of the book's window. Before this fix, cancelProtectiveStop had no
// way to distinguish this from a genuinely stuck cancel, so it retried and
// failed FOREVER (nothing at the broker to ever successfully cancel),
// deferring the exit and re-alerting every tick with no way to self-heal.
// The correct behavior: recognize the order isn't resting anymore, let the
// exit proceed (nothing left to conflict with), and notify once
// (informationally, not as a rejection) rather than alert forever.
func TestCancelProtectiveStopProceedsWhenOrderHasAgedOutOfTheBroker(t *testing.T) {
	db := requireEngineTestDB(t)
	// restingOrderIDs deliberately does NOT include this stop's broker order
	// ID -- simulating an order the broker's current order book no longer
	// lists at all, distinct from every other test in this file.
	fake := &fakeStopBroker{code: "test_stop_broker_" + uuid.NewString()[:8], cancelErr: errors.New("broker: order not found"), restingOrderIDs: nil}
	auto := models.Automation{ID: uuid.New(), UserID: uuid.New(), StrategyID: uuid.New()}

	stop := models.Order{
		ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: "live",
		Symbol: "HDFCBANK", Side: "sell", OrderType: "stop", Qty: 4, Status: "submitted",
		BrokerOrderID: "BO-STOP-AGED", IdempotencyKey: uuid.NewString(),
		Purpose: "protective_stop",
	}
	if err := db.Create(&stop).Error; err != nil {
		t.Fatalf("failed to seed protective stop order: %v", err)
	}

	s := &LiveRuntime{logger: zap.NewNop()}
	ok := s.cancelProtectiveStop(context.Background(), fake, broker.Session{}, auto, "HDFCBANK")

	if !ok {
		t.Fatal("cancelProtectiveStop returned false for an order the broker no longer lists -- the exit should proceed, nothing is left to conflict with")
	}
	if len(fake.cancelCalls) != 1 {
		t.Errorf("expected exactly one CancelOrder attempt, got %d", len(fake.cancelCalls))
	}

	var rejectedCount int64
	db.Model(&models.Notification{}).
		Where("user_id = ? AND kind = ?", auto.UserID, "trade_rejected").
		Count(&rejectedCount)
	if rejectedCount != 0 {
		t.Errorf("expected NO trade_rejected notification for an aged-out order, got %d", rejectedCount)
	}

	var infoCount int64
	db.Model(&models.Notification{}).
		Where("user_id = ? AND kind = ?", auto.UserID, "trade_executed").
		Count(&infoCount)
	if infoCount != 1 {
		t.Errorf("expected exactly one informational trade_executed notification, got %d", infoCount)
	}
}
