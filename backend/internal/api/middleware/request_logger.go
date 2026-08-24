package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// RequestIDHeader is the header a request ID is read from (if a caller or
// a fronting proxy already set one) and always echoed back on -- so a
// client-reported issue ("I got an error at 3:14pm") can be traced to the
// exact request, and the exact log line, that produced it.
const RequestIDHeader = "X-Request-Id"

// RequestLogger replaces gin.Logger()'s plain-text access log with one
// structured zap entry per request, carrying a request ID. Every other
// zap call a handler makes during that same request (an error, a warning)
// can attach the same ID via c.GetString("request_id") -- none of this
// app's existing per-handler zap calls carried anything that let a
// support conversation be matched back to the request that produced it in
// the logs.
//
// Mounted in place of gin.Default()'s Logger half only -- gin.Recovery()
// is still mounted separately (see cmd/api/main.go) for its panic
// recovery, unchanged.
func RequestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := c.GetHeader(RequestIDHeader)
		if requestID == "" {
			requestID = uuid.NewString()
		}
		c.Set("request_id", requestID)
		c.Header(RequestIDHeader, requestID)

		start := time.Now()
		c.Next()
		duration := time.Since(start)

		fields := []zap.Field{
			zap.String("request_id", requestID),
			zap.String("method", c.Request.Method),
			zap.String("path", c.Request.URL.Path),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("duration", duration),
			zap.String("client_ip", c.ClientIP()),
		}
		if len(c.Errors) > 0 {
			// c.Errors is whatever a handler attached via c.Error(err) --
			// distinct from the response body, which already goes through
			// this app's own client-safe error envelope (see
			// handlers.bindJSON's doc comment); this is for the log line
			// only.
			fields = append(fields, zap.String("gin_errors", c.Errors.String()))
		}

		switch {
		case c.Writer.Status() >= 500:
			zap.L().Error("request", fields...)
		case c.Writer.Status() >= 400:
			zap.L().Warn("request", fields...)
		default:
			zap.L().Info("request", fields...)
		}
	}
}
