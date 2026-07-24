package risk

import (
	"fmt"

	"github.com/google/uuid"
)

// GenerateAlgoID implements Section 15.1's MVP requirement that every order
// carry a unique strategy/algo identifier for audit traceability -- the same
// spirit as SEBI's exchange-issued algo IDs for registered algorithmic
// strategies (see RuleForge_Post_Validation_Roadmap.md's regulatory
// section). RuleForge has no real exchange/broker connection yet, so this
// is a locally-generated, stable ID scheme, NOT an exchange-assigned algo
// ID -- it must be replaced by the real thing (assigned through the broker
// once RuleForge is exchange-empanelled) before this touches live capital.
func GenerateAlgoID(engineKey string, automationID uuid.UUID) string {
	short := automationID.String()
	if len(short) > 8 {
		short = short[:8]
	}
	return fmt.Sprintf("RF-%s-%s", engineKey, short)
}
