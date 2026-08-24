package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newRequestLoggerTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestLogger())
	r.GET("/ok", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"request_id_seen_by_handler": c.GetString("request_id")})
	})
	return r
}

func TestRequestLogger_GeneratesAndEchoesRequestID(t *testing.T) {
	r := newRequestLoggerTestRouter()

	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	headerID := rec.Header().Get(RequestIDHeader)
	if headerID == "" {
		t.Fatal("response is missing the X-Request-Id header -- a caller has no way to reference this request in a support conversation")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); !strings.Contains(got, headerID) {
		t.Errorf("handler's c.GetString(\"request_id\") = %q (embedded in body %q) should match the response header value %q -- a handler must see the same ID that goes out on the wire",
			got, got, headerID)
	}
}

func TestRequestLogger_PreservesACallerSuppliedRequestID(t *testing.T) {
	r := newRequestLoggerTestRouter()

	const callerID = "caller-supplied-id-12345"
	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	req.Header.Set(RequestIDHeader, callerID)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if got := rec.Header().Get(RequestIDHeader); got != callerID {
		t.Errorf("X-Request-Id = %q, want the caller-supplied %q echoed back unchanged -- a fronting proxy's own request ID must survive, not be overwritten", got, callerID)
	}
}
