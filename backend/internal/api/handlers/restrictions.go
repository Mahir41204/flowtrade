package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// activeRestriction reports whether userID currently has an active
// (unlifted) restriction of the given kind, and if so, the reason an admin
// gave when imposing it -- surfaced verbatim in the rejection response so
// the user sees why, not just a bare 403. See models.UserRestriction's own
// doc comment for why kinds are increase-only gates.
func activeRestriction(userID uuid.UUID, kind string) (blocked bool, reason string) {
	var r models.UserRestriction
	err := database.DB.Where("user_id = ? AND kind = ? AND lifted_at IS NULL", userID, kind).
		Order("imposed_at desc").First(&r).Error
	if err != nil {
		return false, ""
	}
	return true, r.Reason
}
