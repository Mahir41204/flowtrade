package handlers

import (
	"context"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/config"
	"flowtrade/internal/crypto"
	"flowtrade/internal/database"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/kyc/cashfree"
	"flowtrade/internal/kyc/persona"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

type KYCHandler struct{}

// panPattern matches India's PAN format: 5 letters, 4 digits, 1 letter
// (e.g. ABCDE1234F). Loose validation only -- this app has no KRA
// integration to actually verify a PAN against; see the doc comment on
// SubmitKYC.
var panPattern = regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`)

// minKYCAgeYears is SEBI/PMLA's baseline: trading accounts require the
// holder to be a legal adult. Nothing upstream of this enforced it -- a
// well-formed but impossible DOB like 00/00/0000 (day and month both zero)
// used to pass a format-only regex check and get stored as-is.
const minKYCAgeYears = 18

// parseAndValidateDOB turns a dd/mm/yyyy string into a real calendar date,
// rejecting both nonsense (00/00/0000, 31/02/2020 -- Go's time.Parse would
// otherwise silently roll a day-of-month overflow into the next month
// rather than error) and anyone under minKYCAgeYears. Age is computed
// calendar-correctly (birthday not yet reached this year still counts as
// one year younger), not just "current year minus birth year".
func parseAndValidateDOB(s string) (time.Time, error) {
	dob, err := time.Parse("02/01/2006", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("date of birth must be a real date in dd/mm/yyyy format")
	}
	// time.Parse normalizes an out-of-range day/month (e.g. 31/02/2020)
	// into the next valid date instead of erroring -- reformatting the
	// parsed result and comparing catches that silent rollover.
	if dob.Format("02/01/2006") != s {
		return time.Time{}, fmt.Errorf("date of birth must be a real date in dd/mm/yyyy format")
	}
	now := time.Now()
	if dob.After(now) {
		return time.Time{}, fmt.Errorf("date of birth can't be in the future")
	}
	age := now.Year() - dob.Year()
	if now.Month() < dob.Month() || (now.Month() == dob.Month() && now.Day() < dob.Day()) {
		age-- // this year's birthday hasn't happened yet
	}
	if age < minKYCAgeYears {
		return time.Time{}, fmt.Errorf("you must be at least %d years old to complete KYC", minKYCAgeYears)
	}
	return dob, nil
}

type SubmitKYCRequest struct {
	FullName string `json:"full_name" binding:"required"`
	PAN      string `json:"pan" binding:"required"`
	DOB      string `json:"dob" binding:"required"`
}

// SubmitKYC is still fundamentally a manual-review flow, not a real KRA
// (KYC Registration Agency) integration -- there's no Aadhaar/video-
// verification vendor wired in (SPEC.md explicitly stubs that for Phase 2).
// What this does is record the user's self-attested identity details and
// move them into an admin review queue -- see ReviewKYC, which still makes
// the actual approve/reject call.
//
// When CASHFREE_CLIENT_ID/SECRET are configured (see internal/kyc/cashfree,
// "ready but not activated" the same way the Upstox broker adapter is),
// this additionally runs a real PAN-verification check and records the
// result on the profile for the reviewer to see -- whether the PAN is
// real/active and whether the name matches. That's evidence, not a
// decision: a failed or skipped check never blocks the submission, and a
// successful one never auto-approves or auto-rejects it. Good enough to
// gate real broker order placement on a human having looked at real
// evidence, not good enough to be an actual regulatory KYC process on its
// own.
func (h *KYCHandler) SubmitKYC(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req SubmitKYCRequest
	if !bindJSON(c, &req) {
		return
	}
	if !panPattern.MatchString(req.PAN) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "PAN must look like ABCDE1234F (5 letters, 4 digits, 1 letter)"})
		return
	}
	if _, err := parseAndValidateDOB(req.DOB); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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

	// Encrypted at rest with the same AES-256-GCM key that protects broker
	// credentials. A PAN is regulated personal data under India's DPDP Act;
	// it previously sat in a plaintext column and serialized straight into
	// API responses, including the admin queue's bulk listing of every
	// submission. See models.Profile.PANEncrypted.
	key := config.AppConfig.CredentialEncryptionKey
	panEnc, err := crypto.Encrypt(key, req.PAN)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "This server isn't configured to store identity documents securely yet (CREDENTIAL_ENCRYPTION_KEY is missing). Your details were not saved.",
		})
		return
	}
	dobEnc, err := crypto.Encrypt(key, req.DOB)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "This server isn't configured to store identity documents securely yet (CREDENTIAL_ENCRYPTION_KEY is missing). Your details were not saved.",
		})
		return
	}

	now := time.Now()
	profile.FullName = req.FullName
	profile.PANEncrypted = panEnc
	profile.DOBEncrypted = dobEnc
	profile.PAN = "" // never repopulate the legacy plaintext columns
	profile.DOB = ""
	profile.KYCStatus = "submitted"
	profile.KYCSubmittedAt = &now
	// A resubmission after rejection clears the old review -- it belongs to
	// the submission that's no longer live, and leaving it in place would
	// read as the reviewer's verdict on the NEW details.
	profile.KYCReviewedAt = nil
	profile.KYCReviewerNotes = ""
	// A resubmission's old vendor check belongs to the PAN/name that's no
	// longer live either -- see verifyPANIfConfigured below, which
	// repopulates these from scratch when a vendor is wired in, and leaves
	// them at this cleared state (== "not checked") when it isn't.
	profile.PANVerificationChecked = false
	profile.PANVerificationValid = false
	profile.PANVerificationStatus = ""
	profile.PANVerificationNameMatch = ""
	profile.PANVerificationCheckedAt = nil
	verifyPANIfConfigured(&profile, req.PAN, req.FullName)

	if err := database.DB.Save(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to submit KYC"})
		return
	}

	// Deliberately excludes PAN/DOB -- those are the exact regulated fields
	// this profile's encryption exists to keep off of channels like an
	// email inbox. Name/email/phone are enough for the admin to find and
	// review the submission in the panel.
	notifyAdmin("KYC submission", "New KYC submission awaiting review", []string{
		"Name: " + orNotProvided(profile.FullName),
		"Email: " + orNotProvided(profile.Email),
		"Phone: " + orNotProvided(profile.Phone),
		"Submitted: " + now.Format("02 Jan 2006, 15:04 MST"),
	})

	c.JSON(http.StatusOK, decorateProfile(profile))
}

// verifyPANIfConfigured runs a real PAN check via internal/kyc/cashfree and
// records the result on profile -- a no-op that leaves profile untouched
// when cashfree.Svc isn't configured (the default) or the vendor call
// itself fails. Either way, SubmitKYC's caller always gets a 200: a vendor
// outage or a missing API key must never block someone from completing
// their own KYC submission, only from getting the extra evidence a
// configured vendor would have added for the reviewer.
func verifyPANIfConfigured(profile *models.Profile, pan, name string) {
	if cashfree.Svc == nil || !cashfree.Svc.Configured() {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, err := cashfree.Svc.VerifyPAN(ctx, pan, name)
	if err != nil {
		if !errors.Is(err, cashfree.ErrNotConfigured) {
			zap.L().Warn("kyc: PAN verification call failed -- submission proceeds without it", zap.Error(err))
		}
		return
	}

	now := time.Now()
	profile.PANVerificationChecked = true
	profile.PANVerificationValid = result.Valid
	profile.PANVerificationStatus = result.PANStatus
	profile.PANVerificationNameMatch = result.NameMatch
	profile.PANVerificationCheckedAt = &now
}

// decorateProfile prepares a Profile for an API response: fills the
// display-only masked PAN and the "do we have details on file" flag, without
// ever putting the real PAN or DOB on the wire. Both encrypted fields carry
// `json:"-"`, so this is the only channel through which anything about them
// is exposed.
func decorateProfile(p models.Profile) models.Profile {
	p.KYCSubmitted = p.PANEncrypted != ""
	if p.PANEncrypted != "" {
		if pan, err := crypto.Decrypt(config.AppConfig.CredentialEncryptionKey, p.PANEncrypted); err == nil {
			p.PANMask = models.MaskPAN(pan)
		} else {
			p.PANMask = "XXXXXXXXXX"
		}
	}
	return p
}

// ListKYCSubmissions is admin-only. Defaults to the actionable queue
// (status=submitted); pass ?status=all to see every profile regardless of
// KYC state, or any other status value to filter on it directly.
//
// Reviewers see the MASKED PAN, not the real one. A reviewer's job here is to
// confirm a plausible, well-formed submission and that the name matches; that
// does not require every administrator to be handed a bulk export of every
// user's government ID. If full-value verification against a KRA is added
// later it should be a per-record, individually-audited action, not a
// property of the list view.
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

	out := make([]models.Profile, len(profiles))
	for i, p := range profiles {
		out[i] = decorateProfile(p)
	}
	c.JSON(http.StatusOK, out)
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
	if !bindJSON(c, &req) {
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

	// KYC approval is one of the three gates on real-money trading, so who
	// approved it and when has to be answerable after the fact.
	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminKYCReview, TargetType: "profile", TargetID: profile.ID.String(),
		Summary: "KYC " + req.Decision,
		Before:  map[string]any{"kyc_status": "submitted"},
		After:   map[string]any{"kyc_status": profile.KYCStatus, "notes": req.Notes},
	})

	notify.Create(profile.ID, "kyc_decision", title, body, "")
	c.JSON(http.StatusOK, decorateProfile(profile))
}

type CreatePersonaInquiryResponse struct {
	InquiryID string `json:"inquiry_id"`
	VerifyURL string `json:"verify_url"`
}

// CreatePersonaInquiry starts a full identity-verification inquiry (real
// government-ID + selfie/liveness match, see internal/kyc/persona) for the
// calling user and returns the URL to send them to complete it. A Phase 2
// feature, gated the standard way (admin always sees it; everyone else
// needs featureflags.FlagIdentityVerification on). Like SubmitKYC's
// Cashfree check, this only ever adds evidence for the human reviewer in
// ReviewKYC -- it doesn't replace the existing self-attested form, and
// completing it doesn't auto-verify the account.
func (h *KYCHandler) CreatePersonaInquiry(c *gin.Context) {
	if requirePhase2Gate(c, featureflags.FlagIdentityVerification) {
		return
	}
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	if persona.Svc == nil || !persona.Svc.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Full identity verification isn't available yet -- use the standard KYC form instead.",
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	inquiry, err := persona.Svc.CreateInquiry(ctx, userID.String())
	if err != nil {
		zap.L().Error("kyc: failed to create Persona inquiry", zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed to start identity verification -- please try again"})
		return
	}

	if err := database.DB.Model(&models.Profile{}).Where("id = ?", userID).
		Updates(map[string]any{"persona_inquiry_id": inquiry.ID, "persona_status": inquiry.Status}).Error; err != nil {
		zap.L().Warn("kyc: failed to record new Persona inquiry on profile", zap.Error(err))
	}

	c.JSON(http.StatusOK, CreatePersonaInquiryResponse{InquiryID: inquiry.ID, VerifyURL: inquiry.VerifyURL})
}

// PersonaWebhook receives inquiry status updates from Persona -- a public
// route (see routes.go, registered outside the JWT-authenticated group,
// same top-level shape as Metrics) authenticated by HMAC signature instead
// of a session token, since the caller is Persona's own server, not a
// logged-in user. Records evidence on the matching profile only -- see
// models.Profile's Persona* doc comment: this never changes KYCStatus on
// its own, ReviewKYC's human decision still does.
func PersonaWebhook(c *gin.Context) {
	if persona.Svc == nil || !persona.Svc.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "not configured"})
		return
	}

	rawBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read request body"})
		return
	}

	sig := c.GetHeader("Persona-Signature")
	if sig == "" || !persona.Svc.VerifyWebhookSignature(sig, rawBody) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid signature"})
		return
	}

	event, err := persona.ParseWebhookEvent(rawBody)
	if err != nil {
		zap.L().Warn("kyc: failed to parse Persona webhook payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to parse webhook payload"})
		return
	}
	if event.InquiryID == "" {
		// Nothing to record (e.g. an account-level event this app doesn't
		// act on) -- ack with 200 anyway so Persona doesn't keep retrying a
		// delivery that will never look different.
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}

	now := time.Now()
	q := database.DB.Model(&models.Profile{})
	if event.ReferenceID != "" {
		q = q.Where("id = ?", event.ReferenceID)
	} else {
		// Fall back to matching on the inquiry ID CreatePersonaInquiry
		// already stored -- covers the case where a webhook payload's
		// inquiry attributes don't carry reference-id (unconfirmed against
		// a live account either way, see this package's own doc comment).
		q = q.Where("persona_inquiry_id = ?", event.InquiryID)
	}
	if err := q.Updates(map[string]any{
		"persona_inquiry_id": event.InquiryID,
		"persona_status":     event.Status,
		"persona_checked_at": now,
	}).Error; err != nil {
		zap.L().Error("kyc: failed to record Persona webhook result",
			zap.String("inquiry_id", event.InquiryID), zap.Error(err))
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}
