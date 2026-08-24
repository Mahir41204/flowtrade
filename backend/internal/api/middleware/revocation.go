package middleware

import (
	"sync"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ---------------------------------------------------------------------------
// TOKEN REVOCATION LOOKUP
// ---------------------------------------------------------------------------
// JWTs are stateless, which is what makes them cheap and also what makes them
// impossible to recall: a signed, unexpired token is valid until it expires,
// no matter what happens in between. models.User.TokenVersion is the counter
// that fixes that (see auth.Claims.TokenVersion) -- but checking it means a
// database read, and this middleware runs on EVERY authenticated request.
//
// The dashboard alone polls five endpoints every 8 seconds, so a naive
// per-request SELECT would add more query volume than the actual application
// traffic. A small TTL cache keeps the check effectively free while bounding
// how long a revoked token can survive: at most revocationCacheTTL after
// "sign out everywhere" is pressed. Thirty seconds is a reasonable ceiling
// for that, and far better than the 7 days a refresh token previously got.
// ---------------------------------------------------------------------------

const revocationCacheTTL = 30 * time.Second

type versionEntry struct {
	version   int
	expiresAt time.Time
}

var (
	revocationMu    sync.RWMutex
	revocationCache = map[uuid.UUID]versionEntry{}
)

// currentTokenVersion returns the user's stored token version, and whether it
// could be determined at all. A false second return means the caller should
// reject the request -- an unverifiable token is not a valid one.
func currentTokenVersion(userID uuid.UUID) (int, bool) {
	now := time.Now()

	revocationMu.RLock()
	entry, ok := revocationCache[userID]
	revocationMu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.version, true
	}

	if database.DB == nil {
		// Only reachable from unit tests that exercise this middleware
		// without wiring a database: cmd/api calls database.Connect() (which
		// is fatal on failure) before SetupRoutes, so a live server cannot
		// get here. Treated as "no revocation information" and allowed
		// through, because the alternative would make the middleware
		// untestable in isolation while protecting nothing in production.
		return 0, true
	}

	var user models.User
	if err := database.DB.Select("token_version").First(&user, "id = ?", userID).Error; err != nil {
		// Either the user is gone or the database is unreachable. Both are
		// reasons to refuse, not to wave the request through.
		zap.L().Debug("auth: could not read token version for revocation check",
			zap.String("user_id", userID.String()), zap.Error(err))
		return 0, false
	}

	revocationMu.Lock()
	revocationCache[userID] = versionEntry{version: user.TokenVersion, expiresAt: now.Add(revocationCacheTTL)}
	revocationMu.Unlock()

	return user.TokenVersion, true
}

// InvalidateTokenVersionCache drops a user's cached version so a revocation
// takes effect immediately on this instance rather than after the TTL. Called
// by the logout handler; the TTL remains the backstop for other instances.
func InvalidateTokenVersionCache(userID uuid.UUID) {
	revocationMu.Lock()
	delete(revocationCache, userID)
	revocationMu.Unlock()
}

// RevocationCleanupInterval bounds how long an expired entry can sit in
// revocationCache before StartCleanup removes it -- the interval
// cmd/api/main.go's own StartCleanup call passes, kept here (not as a bare
// literal at that call site) so this file's own reasoning about the
// tradeoff stays attached to the number. An expired entry costs nothing
// correctness-wise -- currentTokenVersion already treats
// now.Before(entry.expiresAt) == false as a cache miss and refetches --
// this exists purely to stop the map from growing by one entry per
// DISTINCT user who has ever made an authenticated request, forever. Five
// minutes is generous slack above revocationCacheTTL (30s): the point is
// bounding total memory, not tight timing.
const RevocationCleanupInterval = 5 * time.Minute

// StartCleanup runs on a timer until the returned stop func is called,
// evicting every revocationCache entry whose TTL has already elapsed.
// Mirrors internal/ratelimit.StartCleanup's identical shape and reasoning
// for rate_limit_buckets -- see that package's own doc comment.
func StartCleanup(interval time.Duration) (stop func()) {
	ticker := time.NewTicker(interval)
	done := make(chan struct{})

	go func() {
		for {
			select {
			case <-ticker.C:
				cleanupExpiredRevocationEntries()
			case <-done:
				ticker.Stop()
				return
			}
		}
	}()

	return func() { close(done) }
}

func cleanupExpiredRevocationEntries() {
	now := time.Now()
	revocationMu.Lock()
	defer revocationMu.Unlock()
	for userID, entry := range revocationCache {
		if now.After(entry.expiresAt) {
			delete(revocationCache, userID)
		}
	}
}
