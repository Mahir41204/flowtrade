package unit

import (
	"testing"

	"ruleforge/internal/models"
	"ruleforge/internal/risk"
)

func TestCheckKillSwitchBlocksWhenActive(t *testing.T) {
	blocked, reason := risk.CheckKillSwitch(models.RiskSetting{KillSwitch: true})
	if !blocked {
		t.Error("CheckKillSwitch should block when KillSwitch is true")
	}
	if reason == "" {
		t.Error("CheckKillSwitch should return a non-empty reason when blocking")
	}
}

func TestCheckKillSwitchAllowsWhenInactive(t *testing.T) {
	blocked, reason := risk.CheckKillSwitch(models.RiskSetting{KillSwitch: false})
	if blocked {
		t.Error("CheckKillSwitch should not block when KillSwitch is false")
	}
	if reason != "" {
		t.Errorf("CheckKillSwitch should return an empty reason when not blocking, got %q", reason)
	}
}
