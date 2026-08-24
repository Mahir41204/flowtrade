package broker

import (
	"testing"

	"github.com/google/uuid"
)

// testBrokerCode derives a private, collision-free broker code per test --
// the underlying map is a shared package-level var, so concurrently running
// tests must never share a key.
func testBrokerCode(t *testing.T) string {
	t.Helper()
	return "test-broker-" + uuid.NewString()
}

func TestRecordOrderPlaced_CountsSuccessAndFailureSeparately(t *testing.T) {
	code := testBrokerCode(t)

	RecordOrderPlaced(code, true)
	RecordOrderPlaced(code, true)
	RecordOrderPlaced(code, false)

	snap := Snapshot()[code]
	if snap.OrdersPlaced != 2 {
		t.Errorf("OrdersPlaced = %d, want 2", snap.OrdersPlaced)
	}
	if snap.OrdersFailed != 1 {
		t.Errorf("OrdersFailed = %d, want 1", snap.OrdersFailed)
	}
}

func TestRecordSessionResolve_CountsSuccessAndFailureSeparately(t *testing.T) {
	code := testBrokerCode(t)

	RecordSessionResolve(code, true)
	RecordSessionResolve(code, false)
	RecordSessionResolve(code, false)

	snap := Snapshot()[code]
	if snap.SessionOK != 1 {
		t.Errorf("SessionOK = %d, want 1", snap.SessionOK)
	}
	if snap.SessionFailed != 2 {
		t.Errorf("SessionFailed = %d, want 2", snap.SessionFailed)
	}
}

func TestSnapshot_IsIndependentAcrossBrokerCodes(t *testing.T) {
	codeA := testBrokerCode(t)
	codeB := testBrokerCode(t)

	RecordOrderPlaced(codeA, true)
	RecordOrderPlaced(codeB, false)

	snap := Snapshot()
	if snap[codeA].OrdersPlaced != 1 || snap[codeA].OrdersFailed != 0 {
		t.Errorf("broker %s = %+v, want one order placed, none failed", codeA, snap[codeA])
	}
	if snap[codeB].OrdersPlaced != 0 || snap[codeB].OrdersFailed != 1 {
		t.Errorf("broker %s = %+v, want one order failed, none placed -- must not blend with %s's counters", codeB, snap[codeB], codeA)
	}
}

func TestSnapshot_ReturnsACopyNotLiveState(t *testing.T) {
	code := testBrokerCode(t)
	RecordOrderPlaced(code, true)

	snap := Snapshot()
	before := snap[code].OrdersPlaced

	// Mutating package state after taking the snapshot must not retroactively
	// change the already-returned value -- Snapshot must have copied, not
	// handed back a live pointer.
	RecordOrderPlaced(code, true)

	if snap[code].OrdersPlaced != before {
		t.Error("Snapshot() returned a live view, not a defensive copy -- a later Record call changed an already-taken snapshot")
	}
}

func TestSnapshot_UnknownBrokerCodeReturnsZeroValue(t *testing.T) {
	snap := Snapshot()
	zero := snap["a-broker-code-nothing-has-ever-recorded"]
	if zero.OrdersPlaced != 0 || zero.OrdersFailed != 0 || zero.SessionOK != 0 || zero.SessionFailed != 0 {
		t.Errorf("looking up an unrecorded broker code should return the zero value, got %+v", zero)
	}
}
