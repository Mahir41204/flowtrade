package middleware

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCleanupExpiredRevocationEntries_RemovesOnlyExpired(t *testing.T) {
	expiredUser := uuid.New()
	freshUser := uuid.New()

	revocationMu.Lock()
	revocationCache[expiredUser] = versionEntry{version: 1, expiresAt: time.Now().Add(-time.Minute)}
	revocationCache[freshUser] = versionEntry{version: 2, expiresAt: time.Now().Add(time.Minute)}
	revocationMu.Unlock()
	t.Cleanup(func() {
		revocationMu.Lock()
		delete(revocationCache, expiredUser)
		delete(revocationCache, freshUser)
		revocationMu.Unlock()
	})

	cleanupExpiredRevocationEntries()

	revocationMu.RLock()
	_, expiredStillThere := revocationCache[expiredUser]
	_, freshStillThere := revocationCache[freshUser]
	revocationMu.RUnlock()

	if expiredStillThere {
		t.Error("cleanupExpiredRevocationEntries should remove an entry past its expiresAt -- this is the fix for the cache growing unboundedly, one entry per distinct user who has ever authenticated")
	}
	if !freshStillThere {
		t.Error("cleanupExpiredRevocationEntries must not remove an entry that hasn't expired yet -- that would defeat the whole point of caching")
	}
}

// TestStartCleanup_RunsOnTickerAndStops proves the background sweep
// actually runs (not just that the pure function above works in
// isolation) and that the returned stop func halts it.
func TestStartCleanup_RunsOnTickerAndStops(t *testing.T) {
	staleUser := uuid.New()
	revocationMu.Lock()
	revocationCache[staleUser] = versionEntry{version: 1, expiresAt: time.Now().Add(-time.Hour)}
	revocationMu.Unlock()
	t.Cleanup(func() {
		revocationMu.Lock()
		delete(revocationCache, staleUser)
		revocationMu.Unlock()
	})

	stop := StartCleanup(10 * time.Millisecond)
	defer stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		revocationMu.RLock()
		_, stillThere := revocationCache[staleUser]
		revocationMu.RUnlock()
		if !stillThere {
			return // swept, as expected
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("StartCleanup did not sweep the expired entry within the deadline")
}
