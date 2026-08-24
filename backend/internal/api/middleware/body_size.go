package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// DefaultMaxBodyBytes is what cmd/api/main.go actually wires up via
// MaxBodySize -- 1 MiB. Every real request body in this API is a small
// JSON object (the largest, a custom-rule strategy definition or a blend's
// component list, is a few KB at most); there is no file/multipart upload
// endpoint anywhere in this app (see the auth/kyc webhook handlers, the
// only two call sites that read c.Request.Body directly -- both small
// signed JSON payloads from Razorpay/Persona). 1 MiB leaves generous
// headroom above any legitimate payload while still bounding how much any
// single request can force this process to buffer.
const DefaultMaxBodyBytes = 1 << 20 // 1 MiB

// MaxBodySize caps every request body this API reads at maxBytes,
// regardless of route. Nothing enforced this before: gin's ShouldBindJSON
// buffers the whole body into memory, Go's net/http sets no default limit
// of its own, and this app's own bindJSON helper (api/handlers/bind.go)
// only runs AFTER the body has already been read. Any authenticated
// caller could therefore POST an arbitrarily large payload to any
// endpoint and force this process to allocate memory for it -- on this
// app's current single-instance deployment (see cmd/api/main.go's own
// doc comment on the trading engine sharing this same process with the
// public API) that's not just a slow request, it's a way to pressure the
// engine tick loop's memory right along with it.
//
// http.MaxBytesReader wraps the body so a read past the limit fails
// immediately with an error instead of silently truncating -- bindJSON's
// existing "anything that isn't a validator.ValidationErrors becomes a
// generic 400" handling already covers this overflow error exactly the
// same as any other malformed body, so no handler anywhere needs to
// change to benefit from this.
func MaxBodySize(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		c.Next()
	}
}
