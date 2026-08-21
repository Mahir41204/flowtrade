package handlers

import (
	"flowtrade/internal/featureflags"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ListEnabledFeatureFlags returns every known flag's current on/off state
// to ANY authenticated caller -- unlike AdminHandler.ListFeatureFlags, this
// needs no admin scope. Flag state isn't sensitive, and the frontend needs
// it to decide whether to render a still-gated Phase 2 feature's entry
// point at all (see requirePhase2Gate's own doc comment: the backend gate
// is the actual enforcement, this just avoids offering a control that can
// only 403 -- the same reasoning marketplace/index.tsx's isAdmin-only
// button check already used, now able to react to a flag flip too instead
// of only an admin role). Returns {key: enabled}, not the full
// models.FeatureFlag rows -- description/updated_by are admin-panel detail
// a customer has no use for.
func ListEnabledFeatureFlags(c *gin.Context) {
	flags, err := featureflags.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch feature flags"})
		return
	}
	out := make(map[string]bool, len(flags))
	for _, f := range flags {
		out[f.Key] = f.Enabled
	}
	c.JSON(http.StatusOK, out)
}
