package reconcile

import (
	"errors"
	"strings"
	"testing"
	"time"

	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it.
// Deliberately not test/testutil (see ledger_test.go's identical helper
// elsewhere in this codebase for why): that package's router.go pulls in
// internal/api, which imports internal/reconcile -- an internal test file
// (package reconcile, not reconcile_test) importing anything that imports
// reconcile back is a real import cycle, not just a style question.
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "reconcile")
	database.DB = db
	return db
}

func TestLoadLocalOrdersIncludesUnresolvedSubmissionIntents(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: "test"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("seed broker connection: %v", err)
	}
	for _, tc := range []struct {
		status  string
		purpose string
	}{
		{status: "submitting", purpose: "entry"},
		{status: "submission_unknown", purpose: "entry"},
		{status: "protection_submission_unknown", purpose: "protective_stop"},
	} {
		order := models.Order{
			ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "RELIANCE", Side: "buy", Qty: 1,
			Status: tc.status, Purpose: tc.purpose, BrokerConnectionID: &conn.ID,
			IdempotencyKey: uuid.NewString(),
		}
		if err := db.Create(&order).Error; err != nil {
			t.Fatalf("seed %s intent: %v", tc.status, err)
		}
	}

	orders, err := loadLocalOrders(conn.ID)
	if err != nil {
		t.Fatalf("loadLocalOrders: %v", err)
	}
	if len(orders) != 3 {
		t.Fatalf("loaded %d orders, want all 3 unresolved intents", len(orders))
	}
}

func TestLoadLocalOrdersFailsClosedWithoutDatabase(t *testing.T) {
	previous := database.DB
	database.DB = nil
	t.Cleanup(func() { database.DB = previous })
	if _, err := loadLocalOrders(uuid.New()); err == nil {
		t.Fatal("loadLocalOrders should report a missing database")
	}
}

func TestUnavailableBrokerSnapshotsAreExplicitDiscrepancies(t *testing.T) {
	unsupported := unavailableSnapshotDiscrepancy("positions", broker.ErrNotImplemented)
	if unsupported.Type != "positions_unavailable" || unsupported.Detail == "" {
		t.Fatalf("unsupported positions snapshot discrepancy = %+v", unsupported)
	}

	failed := unavailableSnapshotDiscrepancy("holdings", errors.New("timeout"))
	if failed.Type != "holdings_unavailable" || !strings.Contains(failed.Detail, "timeout") {
		t.Fatalf("failed holdings snapshot discrepancy = %+v", failed)
	}
}

func TestReconcileTradePropagatesDatabaseReadErrors(t *testing.T) {
	db := requireTestDB(t)
	local := models.Order{ID: uuid.New(), UserID: uuid.New(), Mode: "live", Symbol: "RELIANCE", Side: "buy", Qty: 1}
	_, err := reconcileTrade(db.Table("missing_reconcile_trade_table"), local, broker.OrderResult{
		BrokerOrderID: "MO-1", Status: "Traded", FilledQty: 1, AvgPrice: 100,
	})
	if err == nil {
		t.Fatal("reconcileTrade treated a database query failure as a missing trade")
	}
}

// seedProvisionalOrderAndTrade creates the (Order, Trade) pair
// LiveRuntime.place books at submission -- see internal/engine/live.go's
// own doc comment on why this exists (MO's PlaceOrder confirms acceptance
// synchronously, not execution) -- for reconcilePartialFillThenCancelled's
// tests to correct.
func seedProvisionalOrderAndTrade(t *testing.T, db *gorm.DB, qty, price float64) (models.Order, models.Trade) {
	t.Helper()
	userID := uuid.New()
	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: "RELIANCE", Side: "buy",
		OrderType: "market", Qty: qty, Status: "submitted", BrokerOrderID: "MO-TEST-1",
		// Every real order-creation path sets a real key (see
		// models.Order.IdempotencyKey's own doc comment) -- a seeded fixture
		// left at the Go zero value ("") collided with every OTHER test in
		// this file seeding its own order the same way, all hitting the same
		// unique index with the same empty string.
		IdempotencyKey: uuid.New().String(),
	}
	if err := db.Create(&order).Error; err != nil {
		t.Fatalf("failed to seed order: %v", err)
	}
	trade := models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: "live",
		Symbol: "RELIANCE", Side: "buy", Qty: qty, Price: price, IntendedPrice: price,
		PriceSource: "broker_submitted", ExecutedAt: time.Now(),
	}
	if err := db.Create(&trade).Error; err != nil {
		t.Fatalf("failed to seed trade: %v", err)
	}
	return order, trade
}

func tradesForOrder(t *testing.T, db *gorm.DB, orderID uuid.UUID) []models.Trade {
	t.Helper()
	var trades []models.Trade
	// executed_at alone, not a secondary tie-breaker: models.Trade has no
	// created_at column (append-only financial rows only get ExecutedAt --
	// see CLAUDE.md's append-only rule and the struct's own fields), and
	// none of this file's assertions depend on result order anyway -- each
	// test finds its row of interest by ID or PriceSource, not position.
	if err := db.Where("order_id = ?", orderID).Order("executed_at asc").Find(&trades).Error; err != nil {
		t.Fatalf("failed to load trades for order: %v", err)
	}
	return trades
}

// TestReconcilePartialFillThenCancelled_ReversesOnlyTheUnfilledRemainder is
// the core correctness check for W1-07: an order for 100 shares that only
// filled 60 before the rest was cancelled must have its provisional
// booking corrected to reflect exactly 60 filled, not 0 (the old
// behavior, which reversed the WHOLE provisional trade the moment the
// order's overall status read as a non-fill status like "cancelled") and
// not 100 (leaving the cancelled portion incorrectly booked as filled).
func TestReconcilePartialFillThenCancelled_ReversesOnlyTheUnfilledRemainder(t *testing.T) {
	db := requireTestDB(t)
	order, trade := seedProvisionalOrderAndTrade(t, db, 100, 2500)

	brokerOrder := broker.OrderResult{
		BrokerOrderID: order.BrokerOrderID, Status: "Cancelled",
		FilledQty: 60, AvgPrice: 2500, // same price as assumed -- no price adjustment expected
	}

	var disc *discrepancy
	if err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		disc, err = reconcilePartialFillThenCancelled(tx, order, trade, brokerOrder)
		return err
	}); err != nil {
		t.Fatalf("reconcilePartialFillThenCancelled failed: %v", err)
	}
	if disc == nil {
		t.Fatal("expected a discrepancy to be reported for a partial fill")
	}
	if disc.Type != "partial_fill_then_cancelled" {
		t.Errorf("discrepancy.Type = %q, want partial_fill_then_cancelled", disc.Type)
	}

	trades := tradesForOrder(t, db, order.ID)
	// Original provisional trade (100 buy) + one reversal trade.
	if len(trades) != 2 {
		t.Fatalf("expected 2 trade rows (original + reversal), got %d", len(trades))
	}

	var reversal *models.Trade
	for i := range trades {
		if trades[i].ID != trade.ID {
			reversal = &trades[i]
		}
	}
	if reversal == nil {
		t.Fatal("no reversal trade found")
	}
	if reversal.Side != "sell" {
		t.Errorf("reversal.Side = %q, want sell (opposite of the original buy)", reversal.Side)
	}
	if reversal.Qty != 40 {
		t.Errorf("reversal.Qty = %v, want 40 (the UNFILLED remainder: 100 - 60), not the full 100", reversal.Qty)
	}
}

// TestReconcilePartialFillThenCancelled_AlsoAdjustsFilledPortionPrice
// covers the second half of the correction: when the broker's reported
// average price on the FILLED portion differs from what was assumed at
// submission, a separate price/PnL adjustment is written scaled to the
// filled quantity, not the full original order quantity.
func TestReconcilePartialFillThenCancelled_AlsoAdjustsFilledPortionPrice(t *testing.T) {
	db := requireTestDB(t)
	order, trade := seedProvisionalOrderAndTrade(t, db, 100, 2500)

	brokerOrder := broker.OrderResult{
		BrokerOrderID: order.BrokerOrderID, Status: "Cancelled",
		FilledQty: 60, AvgPrice: 2510, // 10 rupee/share drift on the filled portion
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := reconcilePartialFillThenCancelled(tx, order, trade, brokerOrder)
		return err
	}); err != nil {
		t.Fatalf("reconcilePartialFillThenCancelled failed: %v", err)
	}

	trades := tradesForOrder(t, db, order.ID)
	// Original + unfilled-remainder reversal + filled-portion price adjustment.
	if len(trades) != 3 {
		t.Fatalf("expected 3 trade rows (original + reversal + price adjustment), got %d", len(trades))
	}

	var adjustment *models.Trade
	for i := range trades {
		if trades[i].PriceSource == "reconciliation_adjustment" {
			adjustment = &trades[i]
		}
	}
	if adjustment == nil {
		t.Fatal("no price-adjustment trade found for the filled portion")
	}
	if adjustment.Qty != 0 {
		t.Errorf("adjustment.Qty = %v, want 0 (a price/PnL correction, not a position-moving trade)", adjustment.Qty)
	}
	wantPnL := -10.0 * 60 // -(2510-2500) * filled qty
	if adjustment.PnL != wantPnL {
		t.Errorf("adjustment.PnL = %v, want %v (drift * filled qty, not the full original qty)", adjustment.PnL, wantPnL)
	}
}

// TestReconcilePartialFillThenCancelled_IsIdempotent proves a second
// reconciliation run against the same already-corrected order does not
// double-reverse it -- the same guarantee reconcileTrade's full-reversal
// and full-fill-adjustment paths already had, extended to this new path.
func TestReconcilePartialFillThenCancelled_IsIdempotent(t *testing.T) {
	db := requireTestDB(t)
	order, trade := seedProvisionalOrderAndTrade(t, db, 100, 2500)
	brokerOrder := broker.OrderResult{BrokerOrderID: order.BrokerOrderID, Status: "Cancelled", FilledQty: 60, AvgPrice: 2500}

	run := func() {
		if err := db.Transaction(func(tx *gorm.DB) error {
			_, err := reconcilePartialFillThenCancelled(tx, order, trade, brokerOrder)
			return err
		}); err != nil {
			t.Fatalf("reconcilePartialFillThenCancelled failed: %v", err)
		}
	}
	run()
	firstCount := len(tradesForOrder(t, db, order.ID))
	run() // second run against the same order/trade
	secondCount := len(tradesForOrder(t, db, order.ID))

	if secondCount != firstCount {
		t.Errorf("trade row count changed from %d to %d after a second reconciliation run -- the partial-reversal correction must be idempotent", firstCount, secondCount)
	}
}
