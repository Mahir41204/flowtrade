package engine

import (
	"testing"
	"time"
)

func TestTickMetrics_SnapshotBeforeAnyRecordIsZero(t *testing.T) {
	m := &tickMetrics{}
	snap := m.Snapshot()
	if snap.LastCompletedUnix != 0 {
		t.Errorf("LastCompletedUnix = %d before any tick has completed, want 0", snap.LastCompletedUnix)
	}
	if snap.LastDurationSeconds != 0 {
		t.Errorf("LastDurationSeconds = %v before any tick has completed, want 0", snap.LastDurationSeconds)
	}
	if snap.LastAutomations != 0 {
		t.Errorf("LastAutomations = %d before any tick has completed, want 0", snap.LastAutomations)
	}
	if snap.LockMisses != 0 {
		t.Errorf("LockMisses = %d before any lock miss, want 0", snap.LockMisses)
	}
}

func TestTickMetrics_RecordUpdatesSnapshot(t *testing.T) {
	m := &tickMetrics{}
	before := time.Now().Unix()

	m.record(250*time.Millisecond, 7)

	snap := m.Snapshot()
	if got, want := snap.LastDurationSeconds, 0.25; got != want {
		t.Errorf("LastDurationSeconds = %v, want %v", got, want)
	}
	if snap.LastAutomations != 7 {
		t.Errorf("LastAutomations = %d, want 7", snap.LastAutomations)
	}
	if snap.LastCompletedUnix < before {
		t.Errorf("LastCompletedUnix = %d should be at or after the moment record() was called (%d)", snap.LastCompletedUnix, before)
	}
}

func TestTickMetrics_RecordOverwritesPreviousValue(t *testing.T) {
	m := &tickMetrics{}
	m.record(time.Second, 20)
	m.record(100*time.Millisecond, 3)

	snap := m.Snapshot()
	if snap.LastAutomations != 3 {
		t.Errorf("LastAutomations = %d after a second record(), want 3 (the newer value, not accumulated)", snap.LastAutomations)
	}
	if got, want := snap.LastDurationSeconds, 0.1; got != want {
		t.Errorf("LastDurationSeconds = %v after a second record(), want %v", got, want)
	}
}

func TestTickMetrics_RecordLockMissIsMonotonicallyIncrementing(t *testing.T) {
	m := &tickMetrics{}
	m.recordLockMiss()
	m.recordLockMiss()
	m.recordLockMiss()

	snap := m.Snapshot()
	if snap.LockMisses != 3 {
		t.Errorf("LockMisses = %d after 3 calls, want 3 -- this counter must accumulate, not reflect only the most recent miss", snap.LockMisses)
	}

	// A subsequent successful tick must not reset the lock-miss counter --
	// it's a lifetime total, not a per-tick gauge like the other fields.
	m.record(time.Second, 5)
	if snap := m.Snapshot(); snap.LockMisses != 3 {
		t.Errorf("LockMisses = %d after a successful record(), want 3 (unchanged) -- record() must not reset the lock-miss counter", snap.LockMisses)
	}
}

func TestSimulationAndLiveTickMetrics_AreDistinctInstances(t *testing.T) {
	if SimulationTickMetrics == LiveTickMetrics {
		t.Fatal("SimulationTickMetrics and LiveTickMetrics must be distinct instances -- sharing one would blend the two runtimes' independent numbers together")
	}
}
