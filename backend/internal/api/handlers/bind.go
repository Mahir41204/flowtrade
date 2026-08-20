package handlers

import (
	"errors"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/ledger"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"go.uber.org/zap"
)

// fieldNameBoundary finds the lower-to-upper letter boundary in a Go
// exported field name (PascalCase), so fieldNameToLabel can turn
// "MaxDailyLossPct" into "max daily loss pct" without needing a hand-typed
// label for every request struct field across the app.
var fieldNameBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func fieldNameToLabel(field string) string {
	spaced := fieldNameBoundary.ReplaceAllString(field, "$1 $2")
	return strings.ToLower(spaced)
}

// validationMessage turns one go-playground/validator field failure into a
// short, safe sentence fragment -- naming the field (via fieldNameToLabel,
// never the Go struct it lives on) and a plain-English reason, without the
// validator's own "Key: 'X.Y' Error:Field validation for 'Z' failed on the
// '...' tag" phrasing anywhere in it.
func validationMessage(fe validator.FieldError) string {
	label := fieldNameToLabel(fe.Field())
	switch fe.Tag() {
	case "required":
		return label + " is required"
	case "gt", "gte", "lt", "lte", "min", "max":
		return label + " is out of the allowed range"
	case "oneof":
		return label + " is not a valid option"
	case "email":
		return label + " is not a valid email address"
	case "uuid", "uuid4":
		return label + " is not valid"
	default:
		return label + " is invalid"
	}
}

// bindJSON parses the request body into req and, on failure, writes a safe
// error response itself -- this is the ONE path every handler should use
// instead of calling c.ShouldBindJSON directly. ShouldBindJSON's own error
// is either a validator.ValidationErrors (whose .Error() text is something
// like `Key: 'UpdateRiskSettingsRequest.MaxDailyLossPct' Error:Field
// validation for 'MaxDailyLossPct' failed on the 'required' tag` -- the
// request's own Go struct and field names, verbatim) or a JSON decode error
// (which can just as easily read `json: cannot unmarshal string into Go
// struct field X.Y of type float64`). Neither belongs in a client response
// -- see CLAUDE.md: "Never leak a raw Go error string to a client
// response" -- and until this helper existed, 37 of this app's 39 bind
// call sites did exactly that (`c.JSON(400, gin.H{"error": err.Error()})`
// straight off a bind failure).
//
// Returns false (having already written the response) on failure, true on
// success. Callers:
//
//	var req SomeRequest
//	if !bindJSON(c, &req) {
//		return
//	}
func bindJSON(c *gin.Context, req any) bool {
	err := c.ShouldBindJSON(req)
	if err == nil {
		return true
	}

	var verrs validator.ValidationErrors
	if errors.As(err, &verrs) {
		seen := map[string]bool{}
		messages := make([]string, 0, len(verrs))
		for _, fe := range verrs {
			msg := validationMessage(fe)
			if !seen[msg] {
				seen[msg] = true
				messages = append(messages, msg)
			}
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": strings.Join(messages, "; ") + "."})
		return false
	}

	// Malformed JSON, wrong type for a field, an empty body, etc. -- these
	// can be just as revealing (Go type names, struct paths) and none of
	// them need more detail than this to be actionable.
	c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request -- please check the submitted data and try again."})
	return false
}

// requirePhase2Gate blocks any non-admin caller from a Phase 2 feature
// unless flagKey is turned on -- every new Phase 2 handler should call this
// first with a stable, feature-specific key (see internal/featureflags and
// cmd/api/main.go's EnsureDefined calls, which register each key's
// description so it shows up in the admin panel before anyone's touched
// it). An admin always passes regardless of the flag, so testing an
// in-progress feature never depends on remembering to flip its own switch
// first.
//
// Supersedes the older requirePhase2AdminGate, which hardcoded admin-only
// with no way to open a feature up short of a code change + redeploy --
// this is that same rollout-gate shape (mirrors manual_trade.go/
// automation.go's identical inline "if role != admin { 403 }" pattern for
// live trading), but backed by a flag an admin can flip live instead.
// role comes from the JWT claim (middleware.JWTAuth), the same source
// middleware.RequireRole uses, so it can't be spoofed by a stale
// client-side check.
//
// Returns true (having already written the 403) when the caller should
// stop; callers:
//
//	if requirePhase2Gate(c, "phase2.some_feature") {
//		return
//	}
func requirePhase2Gate(c *gin.Context, flagKey string) bool {
	if role, _ := c.Get("role"); role == "admin" {
		return false
	}
	if featureflags.Enabled(flagKey) {
		return false
	}
	c.JSON(http.StatusForbidden, gin.H{
		"code":  "phase2_gated",
		"error": "this feature is still being tested internally and isn't open to all users yet",
	})
	return true
}

// ledgerErrorMessage returns a client-safe message for an error returned by
// ledger.ApplyFill/ledger.Deposit. The package's four sentinel errors
// (ErrInsufficientCash, ErrInsufficientPosition, ErrPortfolioMissing,
// ErrLiveDepositNotAllowed) all carry hand-written text meant for a user to
// read -- see ledger.go's own doc comments -- and pass through as-is.
// Anything else reaching this point is an unexpected failure one level
// further down (e.g. a DB write inside ApplyFill's transaction), which
// manual_trade.go and automation.go's Sell handler previously forwarded
// via err.Error() unconditionally; logged here instead, and replaced with
// a generic message, so a rare DB-layer failure can't surface raw SQL/GORM
// detail to a client the way a routine insufficient-cash rejection safely
// can.
func ledgerErrorMessage(err error) string {
	for _, sentinel := range []error{ledger.ErrInsufficientCash, ledger.ErrInsufficientPosition, ledger.ErrPortfolioMissing, ledger.ErrLiveDepositNotAllowed} {
		if errors.Is(err, sentinel) {
			return err.Error()
		}
	}
	zap.L().Error("ledger: unexpected error reaching the API boundary", zap.Error(err))
	return "Unable to process this order right now. Please try again, or contact support if this continues."
}
