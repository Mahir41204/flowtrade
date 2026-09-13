package risk

import (
	"testing"

	"flowtrade/internal/models"
)

// TestValidateTradeRejectsPastPerAutomationCap mirrors
// TestCheckExposureCapsHeadroomAtPerAutomationPositionLimit but at Step 12
// (the final, post-sizing backstop) -- a sized notional that fits the
// whole-account cap but exceeds this automation's own MaxPositionPctOfCapital
// must still be rejected here, in case Steps 6-7's headroom estimate was
// ever bypassed or stale by the time sizing actually ran.
func TestValidateTradeRejectsPastPerAutomationCap(t *testing.T) {
	rs := baseSettings()
	rs.MaxPositionPctOfCapital = 15

	req := EvalRequest{
		RiskSettings: rs,
		Automation:   models.Automation{Capital: 100000}, // 15% of this = Rs.15,000
		Portfolio:    models.Portfolio{Cash: 1000000, EquityValue: 900000},
		Signal:       Signal{Symbol: "RELIANCE"},
	}

	// Rs.20,000 is well within the whole-account 15%-of-19L cap (Rs.2.85L)
	// but past the per-automation Rs.15,000 cap.
	approved, reason := ValidateTrade(req, 20000, SizingFixedFractional)
	if approved {
		t.Fatalf("expected rejection: Rs.20,000 exceeds the per-automation cap of Rs.15,000 (15%% of Rs.1L), got approved with reason %q", reason)
	}
}

// TestValidateTradeAllowsWithinPerAutomationCap confirms the new check
// isn't just rejecting everything -- a notional under the per-automation
// cap must still pass.
func TestValidateTradeAllowsWithinPerAutomationCap(t *testing.T) {
	rs := baseSettings()
	rs.MaxPositionPctOfCapital = 15

	req := EvalRequest{
		RiskSettings: rs,
		Automation:   models.Automation{Capital: 100000},
		Portfolio:    models.Portfolio{Cash: 1000000, EquityValue: 900000},
		Signal:       Signal{Symbol: "RELIANCE"},
	}

	approved, reason := ValidateTrade(req, 10000, SizingFixedFractional)
	if !approved {
		t.Fatalf("expected approval: Rs.10,000 is within the Rs.15,000 per-automation cap, got rejected with reason %q", reason)
	}
}

// TestValidateTradeIgnoresPerAutomationCapWhenDisabled confirms backward
// compatibility: MaxPositionPctOfCapital at its zero-value default must not
// change behavior for any automation that hasn't opted in.
func TestValidateTradeIgnoresPerAutomationCapWhenDisabled(t *testing.T) {
	rs := baseSettings() // MaxPositionPctOfCapital left disabled (0)

	req := EvalRequest{
		RiskSettings: rs,
		Automation:   models.Automation{Capital: 100000},
		Portfolio:    models.Portfolio{Cash: 1000000, EquityValue: 900000},
		Signal:       Signal{Symbol: "RELIANCE"},
	}

	// Rs.20,000 would have failed a 15%-of-automation-capital cap, but that
	// cap is disabled -- only the whole-account 15%-of-19L cap applies, and
	// Rs.20,000 is comfortably inside it.
	approved, reason := ValidateTrade(req, 20000, SizingFixedFractional)
	if !approved {
		t.Fatalf("expected approval with the per-automation cap disabled, got rejected with reason %q", reason)
	}
}
