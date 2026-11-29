// Package risk implements the FlowTrade Risk Engine, per
// FlowTrade_Risk_Engine_Research.md. It is a deliberately independent
// module: it does not import internal/engine (the Strategy Engine), and the
// Strategy Engine performs no risk calculations of its own -- every signal
// the Strategy Engine produces is handed to risk.Validate() here before it
// can become an order. This file defines the boundary between the two: a
// Signal is the minimal, strategy-agnostic shape a proposed trade takes.
package risk

import (
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"time"
)

// Signal is what the Strategy Engine hands to the Risk Engine. It carries no
// risk logic of its own -- PreliminaryWeight is the strategy's own
// cross-sectional allocation opinion (e.g. "split evenly across these 8
// momentum names"), which the Risk Engine's sizing stage (Section 2) may
// ratify, cap, or entirely override depending on the strategy's configured
// sizing model and whether a StopLossPrice is present.
type Signal struct {
	Symbol            string
	PreliminaryWeight float64
	StopLossPrice     *float64 // present only for strategies with a natural price-based stop (e.g. Donchian Breakout)
	Reason            string
	TriggeredRule     string
}

// EvalRequest bundles everything Validate needs for one signal. Portfolio,
// CurrentPositions and UniverseCandles are passed in rather than re-queried,
// since engine.go's tick loop already holds them in memory once per tick --
// this is the "avoid repeated database reads" performance requirement from
// the research doc (Section 14), not a shortcut around the Risk Engine
// owning the decision.
type EvalRequest struct {
	Automation       models.Automation
	RiskSettings     models.RiskSetting
	Portfolio        models.Portfolio
	CurrentPositions map[string]models.Position
	UniverseCandles  map[string][]marketdata.Candle
	Now              time.Time
	Signal           Signal
	// Suspended/SuspendReason are computed ONCE per automation per tick by
	// CheckAndUpdateSuspension (Section 12.2 Step 5), then passed into every
	// Validate() call for that automation's signals this tick -- suspension
	// state doesn't vary per-symbol, so it isn't recomputed per signal.
	Suspended     bool
	SuspendReason string
	// heldLots is loaded once by Validate so ownership and sizing decisions
	// use the same verified trade-history snapshot throughout one evaluation.
	heldLots       map[string]HeldLot
	heldLotsLoaded bool
	// LotSizeOverride is for TESTS ONLY -- it lets a unit test drive the
	// futures lot-rounding path without a catalogued symbol. Production code
	// leaves it 0 and lotSizeFor resolves the real lot from
	// marketdata.LotSizeFor(Signal.Symbol) (which returns 1 for equity, so
	// the whole-share path is unchanged).
	LotSizeOverride float64
}

// StageResult records one pipeline stage's outcome, in evaluation order --
// this is the audit trail the research doc requires ("every decision must
// be auditable... no silent failures") and the raw material for the
// explainability strings the UI shows the user.
type StageResult struct {
	Stage         string   `json:"stage"`
	Status        string   `json:"status"` // "pass" | "reject" | "warn"
	Reason        string   `json:"reason"`
	RuleTriggered string   `json:"ruleTriggered,omitempty"`
	Threshold     *float64 `json:"threshold,omitempty"`
}

// Decision is the Risk Engine's final, structured answer. Every field here
// is what Order Integration (engine.go) and the audit/notification layers
// need -- nothing about *why* a decision was made lives only in a log line.
type Decision struct {
	Approved     bool          `json:"approved"`
	FinalSide    string        `json:"finalSide"` // "buy" | "sell" | "" (no action needed)
	FinalQty     float64       `json:"finalQty"`
	Reason       string        `json:"reason"`
	SizingReason string        `json:"sizingReason"`
	SizingModel  string        `json:"sizingModel"`
	AlgoID       string        `json:"algoId"`
	Stages       []StageResult `json:"stages"`
}
