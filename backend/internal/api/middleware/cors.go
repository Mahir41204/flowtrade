package middleware

import (
	"net/http"
	"ruleforge/internal/config"
	"strings"

	"github.com/gin-gonic/gin"
)

// CORS allows only the origins listed in CORS_ALLOWED_ORIGINS (comma
// separated) to make cross-origin requests -- e.g. the Cloudflare-hosted
// frontend calling this API from a different domain than the API itself.
//
// Deliberately not a wildcard: the access token rides in the Authorization
// header (never a cookie, so it's immune to CSRF on its own), but the
// refresh token now does live in an httpOnly cookie (see
// handlers.setRefreshCookie) scoped to /api/auth. Allow-Credentials is
// required for the browser to send/receive that cookie cross-origin at all,
// and per the Fetch spec a credentialed request can never pair with a
// wildcard origin anyway -- an explicit allow-list is the only option once
// credentials are in play, not just the safer one.
func CORS() gin.HandlerFunc {
	allowed := map[string]bool{}
	for _, origin := range strings.Split(config.AppConfig.CORSAllowedOrigins, ",") {
		origin = strings.TrimSpace(origin)
		if origin != "" {
			allowed[origin] = true
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && allowed[origin] {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Credentials", "true")
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
			c.Header("Access-Control-Max-Age", "600")
		}

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}
