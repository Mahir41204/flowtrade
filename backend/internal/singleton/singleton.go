// Package singleton provides a Postgres advisory-lock-backed guard so a
// background runtime -- SimulationRuntime, LiveRuntime, and (candidates for
// a later pass, not wired up yet) this app's own schedulers -- can be
// started on more than one replica without every replica doing its work at
// once.
//
// Today this app runs as a single process with no leader election
// anywhere: start a second replica and both instances would evaluate every
// automation and place every order on every tick, with no coordination
// between them at all -- a real blocker on ever scaling this app
// horizontally. Advisory locks close that gap with zero new schema (no
// migration, no row to clean up if a process dies mid-lock) and are
// exactly what they're for: "let one caller run this now, everyone else
// skip it," nothing more.
package singleton

import (
	"context"
	"database/sql"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Lock keys -- one per singleton loop, arbitrary but fixed, distinct int64
// values (Postgres advisory locks are keyed on a bare int64, not a name).
// NEVER reuse or renumber an existing key: an in-flight lock held by a
// not-yet-restarted old binary would then collide with an unrelated new
// caller during a rolling deploy. Add a new constant for a new caller
// instead.
const (
	LockSimulationTick int64 = 727_001
	LockLiveTick       int64 = 727_002
)

// Guard holds one acquired advisory lock's dedicated connection. Release
// must be called exactly once, however the guarded work ends -- callers
// should defer it immediately after a successful TryAcquire.
type Guard struct {
	conn   *sql.Conn
	lockID int64
}

// TryAcquire attempts lockID as a Postgres SESSION-scoped advisory lock,
// non-blocking: ok is false immediately if another connection (this
// process racing itself, or -- the actual point -- another replica)
// already holds it, rather than waiting for it to free up. Callers should
// skip their tick/sweep entirely on ok=false; that outcome IS the
// mechanism, not a failure to log loudly.
//
// Pins one connection out of the pool for the guard's lifetime rather than
// going through gorm's normal per-query connection borrowing. This is not
// a style choice: pg_try_advisory_lock is a SESSION-level lock, tied to
// the specific physical connection that acquired it. Releasing it
// correctly requires unlocking on that SAME connection -- calling
// pg_advisory_unlock on a different connection the pool happens to hand
// back later does nothing. sql.DB.Conn(ctx) is the standard database/sql
// mechanism for pinning one connection to a caller.
//
// Held only for the caller's own tick/sweep duration (see Guard.Release),
// not indefinitely, so this is a small, temporary draw against
// MaxOpenConns -- see database.Connect's own doc comment on that budget.
// At most one guard is ever held per lock key at a time, and this app has
// two keys today, so the worst case is 2 of the 12 connections pinned
// briefly, never more.
func TryAcquire(ctx context.Context, db *gorm.DB, lockID int64) (*Guard, bool) {
	sqlDB, err := db.DB()
	if err != nil {
		zap.L().Warn("singleton: could not get underlying sql.DB", zap.Error(err))
		return nil, false
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		zap.L().Warn("singleton: could not reserve a connection for an advisory lock attempt",
			zap.Int64("lock_id", lockID), zap.Error(err))
		return nil, false
	}

	var acquired bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", lockID).Scan(&acquired); err != nil {
		zap.L().Warn("singleton: pg_try_advisory_lock query failed -- treating as not acquired",
			zap.Int64("lock_id", lockID), zap.Error(err))
		_ = conn.Close()
		return nil, false
	}
	if !acquired {
		// Another connection -- almost certainly another replica's own
		// TryAcquire on the same lock key -- already holds it. Expected,
		// frequent (once per tick, on every non-elected replica), and not
		// an error: return the borrowed connection immediately rather than
		// holding it idle for nothing.
		_ = conn.Close()
		return nil, false
	}
	return &Guard{conn: conn, lockID: lockID}, true
}

// Release unlocks the advisory lock and returns the pinned connection to
// the pool. Safe to call on a nil Guard (a no-op), so callers can defer it
// unconditionally right after TryAcquire without an extra nil check at
// every call site:
//
//	guard, ok := singleton.TryAcquire(ctx, database.DB, singleton.LockSimulationTick)
//	if !ok {
//		return // another replica has this tick
//	}
//	defer guard.Release(ctx)
//
// Best-effort on the unlock query itself (logged, not propagated) -- this
// runs from a deferred call with nothing further to report failure to, and
// database.Connect's own doc comment already establishes the pattern for
// this codebase: a background coordination primitive degrades rather than
// panics. Closing the connection afterward always happens regardless of
// whether the unlock query itself succeeded, so the connection returns to
// the pool either way; the rare case where the unlock genuinely failed
// (the underlying connection is already dead, most likely) is bounded by
// that same connection erroring out on its next use rather than silently
// holding the lock, and this process's own crash/restart in that scenario
// terminates the physical session either way, which releases every
// session-scoped advisory lock it held.
func (g *Guard) Release(ctx context.Context) {
	if g == nil {
		return
	}
	if _, err := g.conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", g.lockID); err != nil {
		zap.L().Warn("singleton: pg_advisory_unlock query failed", zap.Int64("lock_id", g.lockID), zap.Error(err))
	}
	_ = g.conn.Close()
}
