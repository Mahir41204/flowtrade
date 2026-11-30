package protection

import (
	"context"
	"errors"
	"testing"

	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
)

type stopPlacer struct {
	placeCalls  int
	modifyCalls int
	result      broker.OrderResult
	err         error
	modifyErr   error
	bookErr     error
	book        []broker.OrderResult
}

func (p *stopPlacer) PlaceOrder(_ context.Context, _ broker.Session, req broker.OrderRequest) (broker.OrderResult, error) {
	p.placeCalls++
	if p.err == nil && p.result.BrokerOrderID != "" {
		p.book = append(p.book, broker.OrderResult{BrokerOrderID: p.result.BrokerOrderID, Status: p.result.Status, OrderQty: req.Qty})
	}
	return p.result, p.err
}

func (p *stopPlacer) ModifyOrder(_ context.Context, _ broker.Session, id string, req broker.OrderRequest) (broker.OrderResult, error) {
	p.modifyCalls++
	if p.modifyErr != nil {
		return broker.OrderResult{}, p.modifyErr
	}
	for i := range p.book {
		if p.book[i].BrokerOrderID == id {
			p.book[i].OrderQty = req.Qty
			p.book[i].Status = "Confirm"
		}
	}
	return broker.OrderResult{BrokerOrderID: id, Status: "submitted"}, nil
}

func (p *stopPlacer) OrderBook(context.Context, broker.Session) ([]broker.OrderResult, error) {
	return append([]broker.OrderResult(nil), p.book...), p.bookErr
}

func TestEnsurePlacesOneStopForConfirmedFill(t *testing.T) {
	database.DB = testdb.RequireDB(t, "protection")
	entry, conn := seedProtectionEntry(t)
	placer := &stopPlacer{result: broker.OrderResult{BrokerOrderID: "STOP-1", Status: "Sent"}}

	stop, submitted, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 4)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !submitted || stop.Qty != 4 || stop.BrokerOrderID != "STOP-1" || stop.ProtectsOrderID == nil || *stop.ProtectsOrderID != entry.ID {
		t.Fatalf("unexpected protective stop: submitted=%v stop=%+v", submitted, stop)
	}
	if placer.placeCalls != 1 {
		t.Fatalf("PlaceOrder called %d times, want 1", placer.placeCalls)
	}

	_, submitted, err = Ensure(context.Background(), placer, broker.Session{}, conn, entry, 4)
	if err != nil || submitted {
		t.Fatalf("repeat Ensure = submitted %v, err %v; want existing stop without submission", submitted, err)
	}
	if placer.placeCalls != 1 {
		t.Fatalf("repeat Ensure called PlaceOrder again (%d calls)", placer.placeCalls)
	}
}

func TestEnsureDoesNotRetryAmbiguousSubmission(t *testing.T) {
	database.DB = testdb.RequireDB(t, "protection")
	entry, conn := seedProtectionEntry(t)
	placer := &stopPlacer{err: errors.New("timeout after send")}

	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 2); err == nil {
		t.Fatal("expected uncertain submission error")
	}
	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 2); err == nil {
		t.Fatal("expected unresolved intent to block retry")
	}
	if placer.placeCalls != 1 {
		t.Fatalf("PlaceOrder called %d times after ambiguous result, want exactly 1", placer.placeCalls)
	}
}

func TestEnsureResizesStopAfterAdditionalConfirmedEntryFill(t *testing.T) {
	database.DB = testdb.RequireDB(t, "protection")
	entry, conn := seedProtectionEntry(t)
	placer := &stopPlacer{result: broker.OrderResult{BrokerOrderID: "STOP-RESIZE", Status: "Sent"}}

	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 4); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	stop, submitted, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 6)
	if err != nil {
		t.Fatalf("resize Ensure: %v", err)
	}
	if !submitted || stop.Qty != 6 || stop.Status != "Confirm" {
		t.Fatalf("resized stop = submitted %v, stop %+v; want confirmed quantity 6", submitted, stop)
	}
	if placer.placeCalls != 1 || placer.modifyCalls != 1 {
		t.Fatalf("broker calls = place %d modify %d, want one place and one in-place modify", placer.placeCalls, placer.modifyCalls)
	}
}

func TestEnsureDoesNotRetryUncertainStopResize(t *testing.T) {
	database.DB = testdb.RequireDB(t, "protection")
	entry, conn := seedProtectionEntry(t)
	placer := &stopPlacer{result: broker.OrderResult{BrokerOrderID: "STOP-UNKNOWN", Status: "Sent"}}
	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 4); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	placer.modifyErr = errors.New("timeout after modify request")
	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 6); err == nil {
		t.Fatal("expected uncertain resize result")
	}
	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 6); err == nil {
		t.Fatal("expected unresolved resize to remain blocked")
	}
	if placer.modifyCalls != 1 {
		t.Fatalf("ModifyOrder called %d times after ambiguous outcome, want exactly 1", placer.modifyCalls)
	}
	var stop models.Order
	if err := database.DB.Where("protects_order_id = ? AND purpose = ?", entry.ID, "protective_stop").First(&stop).Error; err != nil {
		t.Fatalf("load stop: %v", err)
	}
	if stop.Status != "protection_resize_unknown" || stop.Qty != 6 {
		t.Fatalf("stop state = status %q quantity %.4f, want unresolved quantity 6", stop.Status, stop.Qty)
	}
}

func TestEnsureBlocksAndRetriesResizePreflightWithoutModifying(t *testing.T) {
	database.DB = testdb.RequireDB(t, "protection")
	entry, conn := seedProtectionEntry(t)
	placer := &stopPlacer{result: broker.OrderResult{BrokerOrderID: "STOP-PREFLIGHT", Status: "Sent"}}
	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 4); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	placer.bookErr = errors.New("order book temporarily unavailable")
	if _, _, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 6); err == nil {
		t.Fatal("expected resize preflight error")
	}
	if placer.modifyCalls != 0 {
		t.Fatalf("ModifyOrder called %d times without a verified order book, want 0", placer.modifyCalls)
	}
	var stop models.Order
	if err := database.DB.Where("protects_order_id = ? AND purpose = ?", entry.ID, "protective_stop").First(&stop).Error; err != nil {
		t.Fatalf("load preflight stop: %v", err)
	}
	if stop.Status != "protection_resize_preflight" || stop.Qty != 4 {
		t.Fatalf("preflight stop = status %q quantity %.4f; want blocked preflight with original qty 4", stop.Status, stop.Qty)
	}

	placer.bookErr = nil
	resized, submitted, err := Ensure(context.Background(), placer, broker.Session{}, conn, entry, 6)
	if err != nil {
		t.Fatalf("retry preflight: %v", err)
	}
	if !submitted || resized.Qty != 6 || placer.modifyCalls != 1 {
		t.Fatalf("retry result = submitted %v stop %+v modify calls %d; want one verified in-place resize to 6", submitted, resized, placer.modifyCalls)
	}
}

func seedProtectionEntry(t *testing.T) (models.Order, models.BrokerConnection) {
	t.Helper()
	db := database.DB
	userID := uuid.New()
	autoID := uuid.New()
	conn := models.BrokerConnection{ID: uuid.New(), UserID: userID, Broker: "test"}
	if err := db.Create(&conn).Error; err != nil {
		t.Fatalf("seed broker connection: %v", err)
	}
	stopPrice := 95.0
	entry := models.Order{
		ID: uuid.New(), UserID: userID, AutomationID: &autoID, Mode: "live",
		Symbol: "RELIANCE", Side: "buy", Qty: 10, StopPrice: &stopPrice,
		Status: "submitted", BrokerOrderID: "ENTRY-" + uuid.NewString(),
		BrokerConnectionID: &conn.ID, IdempotencyKey: uuid.NewString(),
	}
	if err := db.Create(&entry).Error; err != nil {
		t.Fatalf("seed entry: %v", err)
	}
	return entry, conn
}
