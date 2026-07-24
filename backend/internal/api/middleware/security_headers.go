package middleware

import "github.com/gin-gonic/gin"

// SecurityHeaders sets a small set of defensive response headers that cost
// nothing and have no legitimate reason to be absent from an API that
// handles authentication and financial data.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		// This is a JSON API with no browsable UI of its own, so a strict
		// default-src 'none' is safe and blocks this response from ever
		// being used as an XSS payload host if it's ever reflected somewhere.
		c.Header("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		c.Next()
	}
}
