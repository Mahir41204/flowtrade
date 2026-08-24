package singleton

import (
	"context"
	"testing"

	"flowtrade/internal/testdb"

	"github.com/google/uuid"
)

// testLockID derives a private, collision-free lock key per test run --
// distinct from LockSimulationTick/LockLiveTick and from every other test's
// own key, so concurrently running tests (go test's own -parallel) never
// contend with each other over the SAME advisory lock and misreport a
// false failure.
func testLockID(t *testing.T) int64 {
	t.Helper()
	// uuid.New()'s first 8 bytes, reduced to a signed int64 -- collisions
	// are astronomically unlikely and the test would just flake, not
	// silently pass, if one ever happened.
	id := uuid.New()
	var n int64
	for i := 0; i < 8; i++ {
		n = n<<8 | int64(id[i])
	}
	if n < 0 {
		n = -n
	}
	return n
}

func TestTryAcquire_SucceedsWhenUnlocked(t *testing.T) {
	db := testdb.RequireDB(t, "singleton")
	lockID := testLockID(t)
	ctx := context.Background()

	guard, ok := TryAcquire(ctx, db, lockID)
	if !ok {
		t.Fatal("TryAcquire should succeed on an uncontended lock key")
	}
	if guard == nil {
		t.Fatal("TryAcquire returned ok=true but a nil guard")
	}
	guard.Release(ctx)
}

// TestTryAcquire_SecondCallerIsBlockedUntilRelease is the actual point of
// this whole package: with the first guard still held, a second attempt on
// the SAME lock key -- standing in for a second replica evaluating the
// same tick -- must fail immediately rather than wait or silently succeed.
// After Release, the same key becomes acquirable again.
func TestTryAcquire_SecondCallerIsBlockedUntilRelease(t *testing.T) {
	db := testdb.RequireDB(t, "singleton")
	lockID := testLockID(t)
	ctx := context.Background()

	first, ok := TryAcquire(ctx, db, lockID)
	if !ok {
		t.Fatal("first TryAcquire should succeed on an uncontended lock key")
	}

	second, ok := TryAcquire(ctx, db, lockID)
	if ok {
		t.Fatal("second TryAcquire on the same key must fail while the first guard is still held -- this is the entire mechanism that stops two replicas ticking at once")
	}
	if second != nil {
		t.Error("a failed TryAcquire must return a nil guard")
	}

	first.Release(ctx)

	third, ok := TryAcquire(ctx, db, lockID)
	if !ok {
		t.Fatal("TryAcquire should succeed again once the holder has released the lock")
	}
	third.Release(ctx)
}

func TestTryAcquire_DistinctKeysDoNotContend(t *testing.T) {
	db := testdb.RequireDB(t, "singleton")
	keyA := testLockID(t)
	keyB := testLockID(t)
	ctx := context.Background()

	guardA, ok := TryAcquire(ctx, db, keyA)
	if !ok {
		t.Fatal("TryAcquire on key A should succeed")
	}
	defer guardA.Release(ctx)

	guardB, ok := TryAcquire(ctx, db, keyB)
	if !ok {
		t.Fatal("TryAcquire on key B should succeed while key A is held -- distinct lock keys must never contend with each other")
	}
	guardB.Release(ctx)
}

func TestGuard_ReleaseIsSafeOnNil(t *testing.T) {
	var g *Guard
	// Must not panic -- see Release's own doc comment on why every caller
	// is allowed to defer it unconditionally.
	g.Release(context.Background())
}

// TestTryAcquire_ProductionLockKeysAreDistinct guards against a copy-paste
// mistake that would silently make LiveRuntime and SimulationRuntime
// contend with each other over the SAME advisory lock -- which would mean
// only one of the two could ever tick, the exact opposite of what these
// keys are for (see the LockSimulationTick/LockLiveTick doc comment).
func TestTryAcquire_ProductionLockKeysAreDistinct(t *testing.T) {
	if LockSimulationTick == LockLiveTick {
		t.Fatal("LockSimulationTick and LockLiveTick must be distinct constants")
	}
}
