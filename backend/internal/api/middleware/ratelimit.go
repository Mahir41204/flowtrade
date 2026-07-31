package middleware

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// RateLimit is a simple fixed-window, per-IP request limiter. It's in-memory
// and process-local, which is the right tradeoff for a single backend
// instance (see cmd/api/main.go / docker-compose): correct, zero extra
// infrastructure, effectively free.
//
// It stops being enough the moment this API runs as more than one replica,
// because each replica would enforce its own independent window -- an
// attacker distributing requests across replicas would get a multiple of
// the intended limit. If/when this backend is horizontally scaled (e.g.
// behind an ALB with 2+ ECS tasks), swap this for a shared store (Redis
// INCR + EXPIRE, or a proper library like ulule/limiter backed by Redis) so
// all replicas share one counter. This is called out again in
// docs/SECURITY.md.
func RateLimit(limit int, window time.Duration) gin.HandlerFunc {
	type bucket struct {
		count      int
		windowEnds time.Time
	}

	var mu sync.Mutex
	buckets := make(map[string]*bucket)

	// Without this, every distinct client IP ever seen keeps a bucket
	// forever -- a slow but real memory leak under sustained traffic.
	go func() {
		ticker := time.NewTicker(window)
		defer ticker.Stop()
		for now := range ticker.C {
			mu.Lock()
			for key, b := range buckets {
				if now.After(b.windowEnds) {
					delete(buckets, key)
				}
			}
			mu.Unlock()
		}
	}()

	return func(c *gin.Context) {
		key := c.ClientIP()
		now := time.Now()

		mu.Lock()
		b, ok := buckets[key]
		if !ok || now.After(b.windowEnds) {
			b = &bucket{count: 0, windowEnds: now.Add(window)}
			buckets[key] = b
		}
		b.count++
		count := b.count
		mu.Unlock()

		if count > limit {
			// The real time left in THIS caller's window, not a hardcoded
			// guess -- a caller throttled on a 10/minute route was previously
			// told to retry in 60s regardless of the route's actual window
			// (this one included, and any future caller configured with a
			// longer or shorter one), which is wrong in both directions: too
			// short undersells how long the block actually lasts, too long
			// overstates it.
			retryAfter := int(b.windowEnds.Sub(now).Seconds())
			if retryAfter < 1 {
				retryAfter = 1
			}
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "too many requests, please try again shortly",
			})
			return
		}

		c.Next()
	}
}
