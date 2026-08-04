package middleware

import (
	"flowtrade/internal/database"
	"flowtrade/internal/ratelimit"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

// RateLimit is a fixed-window, per-IP request limiter backed by Postgres
// (ratelimit.FixedWindowAllow) -- shared across every replica of this
// process, unlike the in-memory map+mutex this used to be (see
// ratelimit's package doc for why that stopped being enough). name
// namespaces the bucket per call site (e.g. "auth", "backtest") so two
// routes configured with the same limit/window don't share a counter --
// previously that isolation was implicit, since each call to the old
// implementation created its own private map.
func RateLimit(name string, limit int, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := name + "|" + c.ClientIP()

		allowed, retryAfter := ratelimit.FixedWindowAllow(database.DB, key, limit, window)
		if !allowed {
			// The real time left in THIS caller's window, not a hardcoded
			// guess -- a caller throttled on a 10/minute route was previously
			// told to retry in 60s regardless of the route's actual window,
			// which is wrong in both directions for any other configured
			// limit.
			c.Header("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "too many requests, please try again shortly",
			})
			return
		}

		c.Next()
	}
}
