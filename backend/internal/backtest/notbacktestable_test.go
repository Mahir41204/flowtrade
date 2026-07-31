package backtest

import (
	"errors"
	"strings"
	"testing"

	"flowtrade/internal/engine"
	"flowtrade/internal/models"
)

// TestSessionStrategiesAreRefused: this harness must decline the session
// strategies rather than replay them. It steps one day at a time and fills at
// the day's close, which cannot see an intraday round trip and measures
// exactly none of an overnight gap -- so a run would return a confidently
// wrong number rather than an imprecise one. See models.BacktestUnsupported.
func TestSessionStrategiesAreRefused(t *testing.T) {
	for _, key := range []string{"preopen_gap_fade", "overnight_drift", "global_cue_gap"} {
		_, err := Run(Config{EngineKey: key, Capital: 100000})
		if !errors.Is(err, ErrNotBacktestable) {
			t.Errorf("Run(%q) error = %v, want ErrNotBacktestable", key, err)
		}
		// The message reaches the user directly (handlers/backtest.go stores
		// it on the BacktestRun row and returns it in the response body), so
		// a bare sentinel with no explanation would be a worse answer than a
		// wrong number.
		if err != nil && !strings.Contains(err.Error(), "close") {
			t.Errorf("Run(%q) message should explain the daily-close limitation, got %q", key, err.Error())
		}
	}
}

// TestNotBacktestableKeysAreRegistered stops the refusal list from outliving
// the strategies it names -- a stale key there would silently stop refusing
// anything if a strategy were renamed, and would also leave the seed marking
// a marketplace row that no longer exists.
func TestNotBacktestableKeysAreRegistered(t *testing.T) {
	for key := range models.BacktestUnsupported {
		if _, ok := engine.StrategyRegistry[key]; !ok {
			t.Errorf("models.BacktestUnsupported names %q, which is not a registered strategy", key)
		}
	}
}

// TestOrdinaryStrategiesAreNotRefused: the refusal must stay narrow. Nothing
// in the other twenty-two should have been caught by it.
func TestOrdinaryStrategiesAreNotRefused(t *testing.T) {
	for _, key := range []string{"momentum_12_1", "trend_200sma", "donchian_breakout", "gold_vol_target"} {
		_, err := Run(Config{EngineKey: key, Capital: 100000})
		if errors.Is(err, ErrNotBacktestable) {
			t.Errorf("Run(%q) was refused as not backtestable; only the session strategies should be", key)
		}
	}
}
