package handlers

import (
	"context"
	"flowtrade/internal/audit"
	"flowtrade/internal/billing"
	"flowtrade/internal/billing/razorpay"
	"flowtrade/internal/database"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/models"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

type BillingHandler struct{}

type CreateSubscriptionResponse struct {
	SubscriptionID string `json:"subscription_id"`
	CheckoutURL    string `json:"checkout_url"`
}

// CreateSubscription starts a Razorpay subscription for the calling user
// and returns the hosted checkout URL to send them to. A Phase 2 feature,
// gated the standard way (admin always sees it; everyone else needs
// featureflags.FlagPaidTrial on) -- separate from the trial-cap checks in
// internal/billing, which deliberately have no admin bypass. This endpoint
// is the CAPABILITY (subscribe), those are the RESTRICTION (trial caps);
// see FlagPaidTrial's own doc comment for why they're gated differently
// even though they share one flag.
func (h *BillingHandler) CreateSubscription(c *gin.Context) {
	if requirePhase2Gate(c, featureflags.FlagPaidTrial) {
		return
	}
	userID, _ := c.Get("user_id")
	uid := userID.(uuid.UUID)

	if razorpay.Svc == nil || !razorpay.Svc.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Billing isn't available yet -- your free trial continues to apply.",
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	sub, err := razorpay.Svc.CreateSubscription(ctx, uid.String())
	if err != nil {
		zap.L().Error("billing: failed to create Razorpay subscription", zap.Error(err))
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed to start checkout -- please try again"})
		return
	}

	row := models.Subscription{
		ID: uuid.New(), UserID: uid, RazorpaySubscriptionID: sub.ID, Status: sub.Status,
	}
	if err := database.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"razorpay_subscription_id", "status", "updated_at"}),
	}).Create(&row).Error; err != nil {
		zap.L().Warn("billing: failed to record new subscription on profile", zap.Error(err))
	}

	c.JSON(http.StatusOK, CreateSubscriptionResponse{SubscriptionID: sub.ID, CheckoutURL: sub.ShortURL})
}

type BillingStatusResponse struct {
	SubscriptionStatus string `json:"subscription_status"` // "" when no subscription exists yet
	TrialDaysUsed      int    `json:"trial_days_used"`
	TrialDaysTotal     int    `json:"trial_days_total"`
	TrialExpired       bool   `json:"trial_expired"`
}

// GetBillingStatus reports the calling user's own subscription state and
// trial-window progress -- what Settings' billing panel renders. A Phase 2
// feature, gated the standard way.
func (h *BillingHandler) GetBillingStatus(c *gin.Context) {
	if requirePhase2Gate(c, featureflags.FlagPaidTrial) {
		return
	}
	userID, _ := c.Get("user_id")
	uid := userID.(uuid.UUID)

	var profile models.Profile
	if err := database.DB.Select("created_at").Where("id = ?", uid).First(&profile).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch billing status"})
		return
	}
	daysUsed := int(time.Since(profile.CreatedAt).Hours() / 24)
	if daysUsed > billing.TrialWindowDays {
		daysUsed = billing.TrialWindowDays
	}

	var sub models.Subscription
	status := ""
	if err := database.DB.Where("user_id = ?", uid).First(&sub).Error; err == nil {
		status = sub.Status
	}

	c.JSON(http.StatusOK, BillingStatusResponse{
		SubscriptionStatus: status,
		TrialDaysUsed:      daysUsed,
		TrialDaysTotal:     billing.TrialWindowDays,
		TrialExpired:       !billing.HasActiveSubscription(uid) && daysUsed >= billing.TrialWindowDays,
	})
}

// RazorpaySubscriptionWebhook receives subscription lifecycle events from
// Razorpay -- a public route (see routes.go, registered outside the JWT-
// authenticated group, same top-level shape as PersonaWebhook)
// authenticated by HMAC signature instead of a session token, since the
// caller is Razorpay's own server. Upserts the matching models.Subscription
// row by RazorpaySubscriptionID (falls back from the notes.user_id
// CreateSubscription set, matching PersonaWebhook's own ReferenceID
// fallback shape).
func RazorpaySubscriptionWebhook(c *gin.Context) {
	if razorpay.Svc == nil || !razorpay.Svc.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "not configured"})
		return
	}

	rawBody, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read request body"})
		return
	}

	sig := c.GetHeader("X-Razorpay-Signature")
	if sig == "" || !razorpay.Svc.VerifyWebhookSignature(rawBody, sig) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid signature"})
		return
	}

	event, err := razorpay.ParseWebhookEvent(rawBody)
	if err != nil {
		zap.L().Warn("billing: failed to parse Razorpay webhook payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to parse webhook payload"})
		return
	}
	if event.SubscriptionID == "" {
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}

	var userID uuid.UUID
	if event.UserID != "" {
		if parsed, err := uuid.Parse(event.UserID); err == nil {
			userID = parsed
		}
	}
	if userID == uuid.Nil {
		// No usable notes.user_id -- fall back to whichever profile this
		// subscription ID was already recorded against (set at
		// CreateSubscription time).
		var existing models.Subscription
		if err := database.DB.Where("razorpay_subscription_id = ?", event.SubscriptionID).First(&existing).Error; err == nil {
			userID = existing.UserID
		}
	}
	if userID == uuid.Nil {
		zap.L().Warn("billing: Razorpay webhook has no resolvable user", zap.String("subscription_id", event.SubscriptionID))
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}

	row := models.Subscription{
		ID: uuid.New(), UserID: userID, RazorpaySubscriptionID: event.SubscriptionID, Status: event.Status,
	}
	if err := database.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"razorpay_subscription_id", "status", "updated_at"}),
	}).Create(&row).Error; err != nil {
		zap.L().Error("billing: failed to record Razorpay webhook result",
			zap.String("subscription_id", event.SubscriptionID), zap.Error(err))
	}

	audit.RecordSystem(audit.Entry{
		Action: audit.ActionBillingSubscriptionEvent, TargetType: "user", TargetID: userID.String(),
		Summary: "razorpay webhook: " + event.Name + " -> " + event.Status,
	})

	c.JSON(http.StatusOK, gin.H{"ok": true})
}
