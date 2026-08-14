// Package ratelimit provides Postgres-backed, multi-replica-safe counters
// for the small set of "how many times has X happened recently" checks
// scattered around the API: per-IP request throttling
// (middleware.RateLimit), per-account MFA guess limiting (handlers'
// VerifyMFALogin), and the token bucket guarding the live-market-data
// provider's request budget (internal/livemarket).
//
// All three used to be independent in-memory map+mutex implementations,
// each correct only as long as this API runs as a single process -- see
// CLAUDE.md's note on rate limiting and market-data caches. Every replica
// of a horizontally-scaled deployment would otherwise enforce its own
// independent counter, silently multiplying every limit by the replica
// count. This package replaces all three with one shared implementation
// backed by Postgres (models.RateLimitBucket / RateLimitTokenBucket),
// reusing the existing database rather than adding Redis or another piece
// of infrastructure this app doesn't otherwise run.
package ratelimit

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Peek reports key's current count and window end without incrementing --
// 0, zero-time if no row exists or its window has already elapsed. Used
// where a caller needs to decide whether an event should count at all
// before doing so (see handlers.mfaAttemptsExceeded, which must check the
// limit before spending a bcrypt comparison, and only call Increment after
// an actual wrong guess).
func Peek(db *gorm.DB, key string) (count int, windowEnds time.Time, err error) {
	var gotCount int
	var gotWindowEnds time.Time
	err = db.Raw(`SELECT count, window_ends FROM rate_limit_buckets WHERE key = ?`, key).
		Row().Scan(&gotCount, &gotWindowEnds)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, time.Time{}, nil
		}
		return 0, time.Time{}, err
	}
	if time.Now().After(gotWindowEnds) {
		return 0, time.Time{}, nil
	}
	return gotCount, gotWindowEnds, nil
}

// Increment adds 1 to key's counter, starting a fresh window of the given
// length if none is currently active (no row, or the previous window has
// elapsed). Unconditional -- use FixedWindowAllow instead when every event
// should count and you just want an allow/deny answer in one call.
func Increment(db *gorm.DB, key string, window time.Duration) error {
	now := time.Now()
	windowEnds := now.Add(window)
	return db.Exec(`
		INSERT INTO rate_limit_buckets (key, count, window_ends)
		VALUES (?, 1, ?)
		ON CONFLICT (key) DO UPDATE SET
			count = CASE WHEN rate_limit_buckets.window_ends > ? THEN rate_limit_buckets.count + 1 ELSE 1 END,
			window_ends = CASE WHEN rate_limit_buckets.window_ends > ? THEN rate_limit_buckets.window_ends ELSE ? END`,
		key, windowEnds, now, now, windowEnds).Error
}

// Reset clears key's counter entirely -- used where a success should wipe
// out prior failures rather than let them keep counting toward the window
// (see handlers.clearMFAAttempts on a correct code).
func Reset(db *gorm.DB, key string) error {
	return db.Exec(`DELETE FROM rate_limit_buckets WHERE key = ?`, key).Error
}

// FixedWindowAllow is the "count every event, tell me if it's over the
// limit" convenience built on the same table as Peek/Increment/Reset --
// what middleware.RateLimit needs, where every request counts against the
// window unconditionally. A single UPSERT does the reset-or-increment
// atomically, so two replicas racing on the same key still see one
// consistent counter -- the same guarantee an in-memory mutex gave for
// free within one process, now provided by Postgres's row-level locking
// across all of them.
//
// Fails open (allowed=true) on a DB error: this guards abuse/fairness, not
// a safety-critical trading gate (see CLAUDE.md's Mandatory Risk Engine
// gate for the actual "must fail closed" rule) -- a transient DB hiccup
// should degrade to "unlimited," not take the whole API down.
func FixedWindowAllow(db *gorm.DB, key string, limit int, window time.Duration) (allowed bool, retryAfter time.Duration) {
	now := time.Now()
	windowEnds := now.Add(window)

	var count int
	var newWindowEnds time.Time
	err := db.Raw(`
		INSERT INTO rate_limit_buckets (key, count, window_ends)
		VALUES (?, 1, ?)
		ON CONFLICT (key) DO UPDATE SET
			count = CASE WHEN rate_limit_buckets.window_ends > ? THEN rate_limit_buckets.count + 1 ELSE 1 END,
			window_ends = CASE WHEN rate_limit_buckets.window_ends > ? THEN rate_limit_buckets.window_ends ELSE ? END
		RETURNING count, window_ends`,
		key, windowEnds, now, now, windowEnds).Row().Scan(&count, &newWindowEnds)
	if err != nil {
		return true, 0
	}

	if count > limit {
		retryAfter = newWindowEnds.Sub(now)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return false, retryAfter
	}
	return true, 0
}

// TokenBucketAllow is a continuous-refill token bucket with the same
// shared-Postgres-state approach, for the one caller that needs it:
// livemarket.Service guarding its upstream market-data provider's request
// budget (Yahoo today, via cmd/api/main.go's WithSharedRateLimit call --
// an undocumented, self-imposed politeness cap rather than a billed quota,
// but a single account-wide allowance either way), which is a single
// external resource no matter how many replicas of this process are
// calling it. A conditional UPDATE (refill, then only commit if enough
// tokens remain) makes the refill-check-decrement sequence atomic across
// replicas the same way an in-memory mutex made it atomic across goroutines
// within one process.
//
// Fails CLOSED (returns false) on a DB error, unlike FixedWindowAllow: the
// resource being protected is a real external vendor quota, and every
// caller already has a graceful synthetic-data fallback for "not enough
// tokens" (see livemarket's synthesizeQuote/synthesizeCandles) -- denying
// is the safe, already-supported outcome; silently doubling real API calls
// during a DB blip is not.
func TokenBucketAllow(db *gorm.DB, key string, n, capacity, refillPerMinute float64) bool {
	now := time.Now()
	refillRate := refillPerMinute / 60.0

	res := db.Exec(`
		INSERT INTO rate_limit_token_buckets (key, tokens, last_refill)
		VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET
			tokens = LEAST(?, rate_limit_token_buckets.tokens
				+ EXTRACT(EPOCH FROM (? - rate_limit_token_buckets.last_refill)) * ?) - ?,
			last_refill = ?
		WHERE LEAST(?, rate_limit_token_buckets.tokens
			+ EXTRACT(EPOCH FROM (? - rate_limit_token_buckets.last_refill)) * ?) >= ?`,
		key, capacity-n, now,
		capacity, now, refillRate, n,
		now,
		capacity, now, refillRate, n)
	if res.Error != nil || res.RowsAffected == 0 {
		return false
	}
	return true
}

// CleanupExpired deletes fixed-window buckets whose window ended more than
// `olderThan` ago. Without this, rate_limit_buckets grows by one row per
// distinct (route, IP) pair forever -- the same slow leak the old in-memory
// map's own cleanup ticker existed to avoid, now needed against a table
// instead of a map. Cheap and safe to run from every replica on its own
// timer (see cmd/api/main.go): concurrent DELETEs on disjoint expired rows
// don't conflict, and a replica that misses a cycle just leaves the cleanup
// to the next one.
func CleanupExpired(db *gorm.DB, olderThan time.Duration) error {
	return db.Exec(`DELETE FROM rate_limit_buckets WHERE window_ends < ?`, time.Now().Add(-olderThan)).Error
}

// StartCleanup runs CleanupExpired on a timer until the returned stop func
// is called -- see cmd/api/main.go. Safe to start from every replica: a
// DELETE against already-expired, disjoint rows never conflicts with
// another replica's concurrent DELETE, and a replica that's briefly down
// just leaves the next cycle (on this or another replica) to catch up.
func StartCleanup(db *gorm.DB, interval, olderThan time.Duration, onError func(error)) (stop func()) {
	ticker := time.NewTicker(interval)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				// Recovered rather than left to crash the whole process -- an
				// unhandled panic in ANY goroutine terminates the entire Go
				// program, not just this cleanup loop.
				func() {
					defer func() {
						if r := recover(); r != nil && onError != nil {
							onError(fmt.Errorf("ratelimit cleanup panicked, recovered: %v", r))
						}
					}()
					if err := CleanupExpired(db, olderThan); err != nil && onError != nil {
						onError(err)
					}
				}()
			case <-done:
				return
			}
		}
	}()
	return func() {
		ticker.Stop()
		close(done)
	}
}
