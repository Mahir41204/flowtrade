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
// Deliberately not a wildcard: this API is going to be told about the
// Authorization header, and even though this app uses Bearer tokens (not
// cookies) so a wildcard wouldn't leak session cookies the way it would for
// a cookie-authenticated API, an explicit allow-list is still the safer
// default and costs nothing to configure.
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
