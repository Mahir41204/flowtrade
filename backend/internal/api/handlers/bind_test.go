package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type testBindRequest struct {
	MaxDailyLossPct  float64 `json:"max_daily_loss_pct" binding:"required,gt=0,lte=20"`
	MaxWeeklyLossPct float64 `json:"max_weekly_loss_pct" binding:"required,gt=0,lte=40"`
	RiskProfile      string  `json:"risk_profile" binding:"omitempty,oneof=conservative aggressive"`
}

// TestBindJSONNeverLeaksGoInternals is the regression test for the exact
// bug report this helper exists to fix: submitting a body missing required
// fields must never surface the request's own Go struct name, the word
// "Key:", or validator-tag jargon like "failed on the ... tag" anywhere in
// the response.
func TestBindJSONNeverLeaksGoInternals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")

	var req testBindRequest
	ok := bindJSON(c, &req)
	if ok {
		t.Fatal("bindJSON returned true for a body missing required fields")
	}
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}

	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body was not valid JSON: %v (%s)", err, w.Body.String())
	}
	msg := body["error"]
	if msg == "" {
		t.Fatal("response had no \"error\" field")
	}

	leaky := []string{"testBindRequest", "Key:", "struct field", "failed on the", "'required' tag", "Error:Field validation"}
	for _, l := range leaky {
		if strings.Contains(msg, l) {
			t.Errorf("error message leaked internal detail %q -- full message: %q", l, msg)
		}
	}

	// Positive check: the message should still be genuinely useful, not
	// just safe -- a real user reading it should know what's missing.
	if !strings.Contains(msg, "max daily loss pct") || !strings.Contains(msg, "max weekly loss pct") {
		t.Errorf("error message should name the missing fields in plain language, got: %q", msg)
	}
}

// TestBindJSONMalformedBodyAlsoStaysGeneric covers the OTHER error shape
// ShouldBindJSON can return -- a JSON decode failure, not a validation one
// -- whose own default .Error() text can just as easily contain a Go type
// name (e.g. "json: cannot unmarshal string into Go struct field ...").
func TestBindJSONMalformedBodyAlsoStaysGeneric(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"max_daily_loss_pct": "not a number"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	var req testBindRequest
	if bindJSON(c, &req) {
		t.Fatal("bindJSON returned true for a malformed body")
	}

	var body map[string]string
	json.Unmarshal(w.Body.Bytes(), &body)
	msg := body["error"]
	if strings.Contains(msg, "json:") || strings.Contains(msg, "testBindRequest") || strings.Contains(msg, "Go struct") {
		t.Errorf("malformed-body error leaked internal detail, got: %q", msg)
	}
}

func TestBindJSONSucceedsOnValidBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"max_daily_loss_pct": 3, "max_weekly_loss_pct": 6}`))
	c.Request.Header.Set("Content-Type", "application/json")

	var req testBindRequest
	if !bindJSON(c, &req) {
		t.Fatalf("bindJSON returned false for a valid body, response: %s", w.Body.String())
	}
	if req.MaxDailyLossPct != 3 || req.MaxWeeklyLossPct != 6 {
		t.Errorf("request not populated correctly: %+v", req)
	}
}
