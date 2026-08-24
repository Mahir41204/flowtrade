package engine

import (
	"sync/atomic"
	"time"
)

// tickMetrics holds one runtime's (SimulationRuntime or LiveRuntime) most
// recent tick's observable shape, written by that runtime's own tick() and
// read by handlers.Metrics for the /metrics scrape endpoint -- see
// SimulationTickMetrics/LiveTickMetrics below for the two instances.
//
// Every field is a plain int64 written via sync/atomic rather than behind
// a mutex: a concurrent scrape reading these must never contend with (or
// block) a tick actually in progress, and a torn read across fields here
// (duration from one tick, count from the next) is a harmless, momentary
// staleness a scrape interval away from correcting itself -- not a
// correctness problem worth a lock for. Durations/timestamps are stored as
// their integer nanosecond/unix-second representation since atomic has no
// float64 primitive.
//
// This app has no Prometheus client library dependency (see
// handlers.Metrics' own hand-rolled text-exposition format) and this
// deliberately doesn't add one -- a true histogram needs bucketing
// machinery this doesn't have, so "duration of the MOST RECENT tick" is
// reported instead of a distribution. That's still enough for the alert
// rule that actually matters here: "the last tick took far longer than
// liveTickInterval/the 8s simulated cadence" or "no tick has completed in
// the last N minutes" (derivable from LastCompletedUnix), which is what
// would have caught a wedged tick loop from outside the process.
type tickMetrics struct {
	lastDurationNanos int64
	lastCompletedUnix int64
	lastAutomations   int64
	// lockMisses is monotonic, not a snapshot of "right now": how many
	// times this replica's TryAcquire found another replica already
	// holding this runtime's advisory lock (see internal/singleton) and
	// skipped its own tick entirely. On a single-replica deployment this
	// stays at 0 forever; a nonzero and climbing value is exactly the
	// signal that more than one replica is running this loop, which is
	// otherwise invisible from outside the process.
	lockMisses int64
}

func (m *tickMetrics) record(duration time.Duration, automationCount int) {
	atomic.StoreInt64(&m.lastDurationNanos, int64(duration))
	atomic.StoreInt64(&m.lastCompletedUnix, time.Now().Unix())
	atomic.StoreInt64(&m.lastAutomations, int64(automationCount))
}

func (m *tickMetrics) recordLockMiss() {
	atomic.AddInt64(&m.lockMisses, 1)
}

// TickSnapshot is the read side handlers.Metrics consumes -- see Snapshot.
type TickSnapshot struct {
	// LastDurationSeconds is 0 both immediately after boot (no tick has
	// completed yet) and for a tick that was genuinely instantaneous
	// (nothing to evaluate) -- LastCompletedUnix is what distinguishes
	// "never ticked" (0) from "ticked, and it was fast".
	LastDurationSeconds float64
	LastCompletedUnix   int64
	LastAutomations     int64
	LockMisses          int64
}

func (m *tickMetrics) Snapshot() TickSnapshot {
	return TickSnapshot{
		LastDurationSeconds: time.Duration(atomic.LoadInt64(&m.lastDurationNanos)).Seconds(),
		LastCompletedUnix:   atomic.LoadInt64(&m.lastCompletedUnix),
		LastAutomations:     atomic.LoadInt64(&m.lastAutomations),
		LockMisses:          atomic.LoadInt64(&m.lockMisses),
	}
}

// SimulationTickMetrics / LiveTickMetrics are the two runtimes' own
// instances -- package-level singletons, mirroring StrategyRegistry's own
// "one shared instance for the process" shape, since there is exactly one
// of each runtime per process by construction (see cmd/api/main.go).
var (
	SimulationTickMetrics = &tickMetrics{}
	LiveTickMetrics       = &tickMetrics{}
)
