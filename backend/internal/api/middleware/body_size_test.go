package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// newBodySizeTestRouter wires MaxBodySize ahead of a handler that reads
// the whole body itself (mirroring what gin's ShouldBindJSON does
// internally) and reports success/failure -- this tests the middleware's
// actual effect on a read, not just that it doesn't panic.
func newBodySizeTestRouter(maxBytes int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(MaxBodySize(maxBytes))
	r.POST("/echo", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request -- please check the submitted data and try again."})
			return
		}
		c.JSON(http.StatusOK, gin.H{"bytes_read": len(body)})
	})
	return r
}

func TestMaxBodySize_AllowsBodyUnderTheLimit(t *testing.T) {
	r := newBodySizeTestRouter(1024)
	body := strings.Repeat("a", 100)

	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("a body under the limit should succeed, got status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestMaxBodySize_RejectsBodyOverTheLimit(t *testing.T) {
	const limit = 1024
	r := newBodySizeTestRouter(limit)
	oversized := strings.Repeat("a", limit*2)

	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewBufferString(oversized))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatalf("a body well over the limit must not be read to completion, got status 200 with body %q", rec.Body.String())
	}
	// The handler's own error message (mirroring bindJSON's generic
	// message) must reach the client, not a raw Go error string like
	// "http: request body too large" -- CLAUDE.md's error-envelope rule.
	if strings.Contains(rec.Body.String(), "http:") {
		t.Errorf("response leaked a raw Go/net-http error string: %q", rec.Body.String())
	}
}

func TestMaxBodySize_RejectsBodyExactlyAtLimitPlusOne(t *testing.T) {
	const limit = 1024
	r := newBodySizeTestRouter(limit)
	body := strings.Repeat("a", limit+1)

	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code == http.StatusOK {
		t.Fatal("a body one byte over the limit must be rejected")
	}
}

func TestMaxBodySize_AllowsBodyExactlyAtLimit(t *testing.T) {
	const limit = 1024
	r := newBodySizeTestRouter(limit)
	body := strings.Repeat("a", limit)

	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("a body exactly at the limit should be allowed, got status %d", rec.Code)
	}
}
