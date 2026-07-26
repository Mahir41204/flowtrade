package handlers

import (
	"net/http"
	"regexp"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"ruleforge/internal/notify"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type KYCHandler struct{}

// panPattern matches India's PAN format: 5 letters, 4 digits, 1 letter
// (e.g. ABCDE1234F). Loose validation only -- this app has no KRA
// integration to actually verify a PAN against; see the doc comment on
// SubmitKYC.
var panPattern = regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`)

// dobPattern matches dd/mm/yyyy, the same convention broker.Credentials.DOB
// already uses elsewhere in this codebase (Motilal Oswal's own 2FA field).
var dobPattern = regexp.MustCompile(`^\d{2}/\d{2}/\d{4}$`)

type SubmitKYCRequest struct {
	FullName string `json:"full_name" binding:"required"`
	PAN      string `json:"pan" binding:"required"`
	DOB      string `json:"dob" binding:"required"`
}

// SubmitKYC is a manual-review flow, not a real KRA (KYC Registration
// Agency) integration: there's no Persona/Aadhaar/video-verification vendor
// wired in (SPEC.md explicitly stubs that for Phase 2). What this actually
// does is record the user's self-attested identity details and move them
// into an admin review queue -- see ReviewKYC. Good enough to gate real
// broker order placement on a human having looked at the submission, not
// good enough to be an actual regulatory KYC process.
func (h *KYCHandler) SubmitKYC(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req SubmitKYCRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !panPattern.MatchString(req.PAN) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "PAN must look like ABCDE1234F (5 letters, 4 digits, 1 letter)"})
		return
	}
	if !dobPattern.MatchString(req.DOB) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "date of birth must be in dd/mm/yyyy format"})
		return
	}

	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}
	if profile.KYCStatus == "verified" {
		c.JSON(http.StatusConflict, gin.H{"error": "KYC is already verified for this account"})
		return
	}

	now := time.Now()
	profile.FullName = req.FullName
	profile.PAN = req.PAN
	profile.DOB = req.DOB
	profile.KYCStatus = "submitted"
	profile.KYCSubmittedAt = &now
	// A resubmission after rejection clears the old review -- it belongs to
	// the submission that's no longer live, and leaving it in place would
	// read as the reviewer's verdict on the NEW details.
	profile.KYCReviewedAt = nil
	profile.KYCReviewerNotes = ""

	if err := database.DB.Save(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to submit KYC"})
		return
	}

	c.JSON(http.StatusOK, profile)
}

// ListKYCSubmissions is admin-only. Defaults to the actionable queue
// (status=submitted); pass ?status=all to see every profile regardless of
// KYC state, or any other status value to filter on it directly.
func (h *KYCHandler) ListKYCSubmissions(c *gin.Context) {
	status := c.DefaultQuery("status", "submitted")

	q := database.DB.Model(&models.Profile{}).Order("kyc_submitted_at desc")
	if status != "all" {
		q = q.Where("kyc_status = ?", status)
	}

	var profiles []models.Profile
	if err := q.Find(&profiles).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch KYC submissions"})
		return
	}
	c.JSON(http.StatusOK, profiles)
}

type ReviewKYCRequest struct {
	Decision string `json:"decision" binding:"required,oneof=approve reject"`
	Notes    string `json:"notes"`
}

// ReviewKYC is admin-only: the human-in-the-loop step SubmitKYC's doc
// comment describes. approve requires a submission to actually exist
// (KYCStatus == submitted) -- there's nothing to approve on a profile that
// never submitted anything.
func (h *KYCHandler) ReviewKYC(c *gin.Context) {
	targetUserID := c.Param("userId")

	var req ReviewKYCRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var profile models.Profile
	if err := database.DB.Where("id = ?", targetUserID).First(&profile).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}
	if profile.KYCStatus != "submitted" {
		c.JSON(http.StatusConflict, gin.H{"error": "this profile has no pending KYC submission to review"})
		return
	}

	now := time.Now()
	profile.KYCReviewedAt = &now
	profile.KYCReviewerNotes = req.Notes

	var title, body string
	if req.Decision == "approve" {
		profile.KYCStatus = "verified"
		title = "KYC verified"
		body = "Your identity verification is complete. You can now place real orders through a connected broker."
	} else {
		profile.KYCStatus = "rejected"
		title = "KYC submission rejected"
		body = "Your KYC submission needs another look: " + req.Notes
		if req.Notes == "" {
			body = "Your KYC submission was rejected. Please resubmit with corrected details."
		}
	}

	if err := database.DB.Save(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save KYC decision"})
		return
	}

	notify.Create(profile.ID, "kyc_decision", title, body, "")
	c.JSON(http.StatusOK, profile)
}
