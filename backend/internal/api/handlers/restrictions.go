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

// phoneNotVerified gates opening new risk (a manual buy, deploying an
// automation in any mode) on models.Profile.PhoneVerified -- see that
// field's own doc comment for why verification is self-attested rather
// than a real SMS/OTP check. Mirrors activeRestriction's "reducing risk is
// never blocked" posture: this is only ever checked before something NEW
// gets opened, never before an exit, so a phone edit that resets
// verification can't trap anyone in a position they can no longer close.
func phoneNotVerified(userID uuid.UUID) (blocked bool, reason string) {
	var profile models.Profile
	if err := database.DB.Select("phone_verified").Where("id = ?", userID).First(&profile).Error; err != nil {
		return true, "Verify your phone number on the Settings page before trading."
	}
	if profile.PhoneVerified {
		return false, ""
	}
	return true, "Verify your phone number on the Settings page before trading."
}
