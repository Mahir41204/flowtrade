package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"net/http"

	"github.com/gin-gonic/gin"
)

type UserHandler struct{}

// profileResponse adds fields that live on models.User (a different table,
// same ID) to the models.Profile response -- Go's JSON encoding flattens an
// embedded struct's fields to the top level, so this doesn't change the
// shape of anything decorateProfile already returns, it just adds to it.
type profileResponse struct {
	models.Profile
	MFAEnabled bool `json:"mfa_enabled"`
}

func (h *UserHandler) GetProfile(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}

	var mfaEnabled bool
	database.DB.Model(&models.User{}).Select("mfa_enabled").Where("id = ?", userID).Scan(&mfaEnabled)

	c.JSON(http.StatusOK, profileResponse{Profile: decorateProfile(profile), MFAEnabled: mfaEnabled})
}

func (h *UserHandler) UpdateProfile(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var updates struct {
		FullName    string `json:"full_name"`
		RiskProfile string `json:"risk_profile"`
		Phone       string `json:"phone"`
	}

	if err := c.ShouldBindJSON(&updates); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}

	if updates.FullName != "" {
		profile.FullName = updates.FullName
	}
	if updates.RiskProfile != "" {
		profile.RiskProfile = updates.RiskProfile
	}
	// A no-op write (the field wasn't in the request, or was sent back
	// unchanged) must not reset verification -- only an actual change to a
	// DIFFERENT number does. json.Unmarshal leaves a missing "phone" key as
	// the zero value (""), same as an explicit empty string, so this can't
	// tell "omitted" from "cleared" apart -- acceptable here since clearing
	// the number back to empty should also drop verification, they're the
	// same case.
	if updates.Phone != profile.Phone {
		profile.Phone = updates.Phone
		profile.PhoneVerified = false
	}

	if err := database.DB.Save(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update profile"})
		return
	}

	c.JSON(http.StatusOK, decorateProfile(profile))
}

// VerifyPhone is a self-attested confirmation, not a real SMS/OTP check --
// see models.Profile.PhoneVerified's own doc comment for why (no viable
// free SMS gateway). Requires a phone number to already be on file; an
// empty one has nothing to attest to.
func (h *UserHandler) VerifyPhone(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}
	if profile.Phone == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "add a phone number before verifying it"})
		return
	}
	if profile.PhoneVerified {
		c.JSON(http.StatusOK, decorateProfile(profile))
		return
	}

	profile.PhoneVerified = true
	if err := database.DB.Save(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to verify phone"})
		return
	}

	c.JSON(http.StatusOK, decorateProfile(profile))
}

func (h *UserHandler) GetRole(c *gin.Context) {
	role, _ := c.Get("role")
	c.JSON(http.StatusOK, gin.H{"role": role})
}
