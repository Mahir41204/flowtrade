package engine

import (
	"testing"
	"time"

	"ruleforge/internal/models"

	"github.com/google/uuid"
)

func TestDueForEvaluation(t *testing.T) {
	now := time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time {
		t := now.Add(-d)
		return &t
	}

	tests := []struct {
		name    string
		last    *time.Time
		cfg     StrategyConfig
		wantDue bool
	}{
		{
			name:    "never evaluated is always due",
			last:    nil,
			cfg:     StrategyConfig{},
			wantDue: true,
		},
		{
			// The regression this whole gate exists for: an 8-second tick
			// against a daily-bar strategy used to evaluate ~450 times an hour.
			name:    "just evaluated is not due",
			last:    ago(8 * time.Second),
			cfg:     StrategyConfig{},
			wantDue: false,
		},
		{
			name:    "past the default floor is due",
			last:    ago(defaultMinDecisionMinutes*time.Minute + time.Second),
			cfg:     StrategyConfig{},
			wantDue: true,
		},
		{
			name:    "exactly at the floor is due",
			last:    ago(defaultMinDecisionMinutes * time.Minute),
			cfg:     StrategyConfig{},
			wantDue: true,
		},
		{
			name:    "strategy can widen the floor",
			last:    ago(30 * time.Minute),
			cfg:     StrategyConfig{"minDecisionMinutes": float64(60)},
			wantDue: false,
		},
		{
			// A genuinely tick-driven strategy must still be able to opt out
			// rather than be capped by a default meant for daily bars.
			name:    "zero disables the floor",
			last:    ago(time.Second),
			cfg:     StrategyConfig{"minDecisionMinutes": float64(0)},
			wantDue: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auto := models.Automation{LastTickAt: tt.last}
			if got := dueForEvaluation(auto, tt.cfg, now); got != tt.wantDue {
				t.Fatalf("dueForEvaluation() = %v, want %v", got, tt.wantDue)
			}
		})
	}
}

func TestRejectionKeyBucketsByDay(t *testing.T) {
	id := uuid.New()
	morning := time.Date(2026, 7, 27, 9, 30, 0, 0, time.UTC)
	afternoon := time.Date(2026, 7, 27, 15, 15, 0, 0, time.UTC)
	nextDay := time.Date(2026, 7, 28, 9, 30, 0, 0, time.UTC)

	// The point of the key: the same rejection recurring all day collapses to
	// one order row, so a standing condition doesn't fill the order book.
	if a, b := rejectionKey(id, "INFY", "buy", "exposure_limit", morning),
		rejectionKey(id, "INFY", "buy", "exposure_limit", afternoon); a != b {
		t.Errorf("same rejection later the same day produced different keys:\n %s\n %s", a, b)
	}

	// But it must not suppress the same rejection forever -- a new day is a
	// new fact worth recording.
	if a, b := rejectionKey(id, "INFY", "buy", "exposure_limit", morning),
		rejectionKey(id, "INFY", "buy", "exposure_limit", nextDay); a == b {
		t.Error("rejection on a later day collided with the earlier day's key")
	}

	// Different causes stay distinguishable: collapsing them would hide a
	// genuinely new reason behind an older one.
	if a, b := rejectionKey(id, "INFY", "buy", "exposure_limit", morning),
		rejectionKey(id, "INFY", "buy", "correlation_limit", morning); a == b {
		t.Error("two different rules produced the same rejection key")
	}
	if a, b := rejectionKey(id, "INFY", "buy", "exposure_limit", morning),
		rejectionKey(id, "TCS", "buy", "exposure_limit", morning); a == b {
		t.Error("two different symbols produced the same rejection key")
	}
}

func TestMaxNewEntries(t *testing.T) {
	if got := maxNewEntries(StrategyConfig{}); got != defaultMaxNewEntriesPerTick {
		t.Errorf("default maxNewEntries = %d, want %d", got, defaultMaxNewEntriesPerTick)
	}
	if got := maxNewEntries(StrategyConfig{"maxNewEntriesPerTick": float64(2)}); got != 2 {
		t.Errorf("configured maxNewEntries = %d, want 2", got)
	}
	// 0 means uncapped, which the entry loop reads as "no break".
	if got := maxNewEntries(StrategyConfig{"maxNewEntriesPerTick": float64(0)}); got != 0 {
		t.Errorf("zero maxNewEntries = %d, want 0 (uncapped)", got)
	}
}
