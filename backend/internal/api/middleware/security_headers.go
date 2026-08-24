package middleware

import (
	"flowtrade/internal/config"
	"strings"

	"github.com/gin-gonic/gin"
)

// SecurityHeaders sets a small set of defensive response headers that cost
// nothing and have no legitimate reason to be absent from an API that
// handles authentication and financial data.
func SecurityHeaders() gin.HandlerFunc {
	// Computed once at setup, not per-request -- config.AppConfig is
	// already loaded by the time SetupRoutes wires this middleware in
	// (see cmd/api/main.go), and Environment never changes at runtime.
	isProd := strings.EqualFold(config.AppConfig.Environment, "production")

	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		// This is a JSON API with no browsable UI of its own, so a strict
		// default-src 'none' is safe and blocks this response from ever
		// being used as an XSS payload host if it's ever reflected somewhere.
		c.Header("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		// HSTS: tells the browser to never downgrade this origin back to
		// plain HTTP, for a year, including subdomains -- closes the
		// window a man-in-the-middle would otherwise get on a user's very
		// first request (or any request after an HSTS cache expiry) by
		// intercepting a plain-HTTP request before a redirect to HTTPS
		// ever happens. Production-only: Render terminates TLS in front of
		// this process, so every real request is already HTTPS there;
		// local dev talks plain HTTP directly to this process, and sending
		// HSTS there would tell a developer's own browser to refuse
		// http://localhost for the next year.
		if isProd {
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	}
}
