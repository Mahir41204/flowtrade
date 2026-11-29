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
	calls  int
	result broker.OrderResult
	err    error
}

func (p *stopPlacer) PlaceOrder(context.Context, broker.Session, broker.OrderRequest) (broker.OrderResult, error) {
	p.calls++
	return p.result, p.err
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
	if placer.calls != 1 {
		t.Fatalf("PlaceOrder called %d times, want 1", placer.calls)
	}

	_, submitted, err = Ensure(context.Background(), placer, broker.Session{}, conn, entry, 4)
	if err != nil || submitted {
		t.Fatalf("repeat Ensure = submitted %v, err %v; want existing stop without submission", submitted, err)
	}
	if placer.calls != 1 {
		t.Fatalf("repeat Ensure called PlaceOrder again (%d calls)", placer.calls)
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
	if placer.calls != 1 {
		t.Fatalf("PlaceOrder called %d times after ambiguous result, want exactly 1", placer.calls)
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
