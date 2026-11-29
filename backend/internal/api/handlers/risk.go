package handlers

import (
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/risk"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

type RiskHandler struct{}

func (h *RiskHandler) GetSettings(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var settings models.RiskSetting
	err := database.DB.Where("user_id = ?", userID).First(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// No settings row yet -- return the Balanced profile's defaults
		// (Section 13) rather than a partially zero-valued struct. Not
		// persisted here; UpdateSettings/first trade creates the real row.
		settings = risk.DefaultRiskSetting(userID.(uuid.UUID), risk.ProfileBalanced)
	} else if err != nil {
		zap.L().Error("risk settings: failed to load", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load risk settings"})
		return
	}

	c.JSON(http.StatusOK, settings)
}

// validRiskProfiles mirrors UpdateRiskSettingsRequest.RiskProfile's own
// `oneof` list exactly -- kept as a real Go set (not just a validator tag)
// so GetProfileDefaults can reject an unknown name outright rather than
// silently handing back Balanced's numbers for it (risk.DefaultRiskSetting's
// own switch does that silently, which is the right behavior for ITS
// callers -- always resolving to something -- but wrong for an endpoint a
// client uses to preview a specific named profile).
var validRiskProfiles = map[string]bool{
	risk.ProfileConservative: true, risk.ProfileBalanced: true, risk.ProfileAggressive: true,
	risk.ProfileInstitutional: true, risk.ProfileGrowth: true, risk.ProfileIncome: true,
	risk.ProfileCapitalPreservation: true, risk.ProfileSwing: true, risk.ProfileMomentum: true,
	risk.ProfileLongTermInvesting: true,
}

// GetProfileDefaults returns the preset risk-control values for a named
// profile (risk.DefaultRiskSetting) WITHOUT touching this user's actually
// saved settings. Two callers: the Risk Controls page previews what
// switching the profile dropdown would apply before Save is pressed, and
// the deploy wizard seeds its two per-automation overrides from the user's
// real current profile instead of a fixed guess.
func (h *RiskHandler) GetProfileDefaults(c *gin.Context) {
	userID, _ := c.Get("user_id")
	profile := c.Param("profile")
	if !validRiskProfiles[profile] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown risk profile"})
		return
	}
	c.JSON(http.StatusOK, risk.DefaultRiskSetting(userID.(uuid.UUID), profile))
}

// UpdateRiskSettingsRequest is deliberately separate from models.RiskSetting
// (same pattern as UpdateProfile's inline struct): binding it directly to
// the DB model previously let a client set any risk guard to any value at
// all -- e.g. `{"max_daily_loss_pct": 100000}` -- which defeats the purpose
// of a risk engine meant to protect the user from themselves. Every field
// here has a bound that reflects what the value actually means.
type UpdateRiskSettingsRequest struct {
	RiskProfile                   string  `json:"risk_profile" binding:"omitempty,oneof=conservative balanced aggressive institutional growth income capital_preservation swing momentum long_term_investing"`
	MaxDailyLossPct               float64 `json:"max_daily_loss_pct" binding:"required,gt=0,lte=20"`
	MaxWeeklyLossPct              float64 `json:"max_weekly_loss_pct" binding:"required,gt=0,lte=40"`
	MaxMonthlyLossPct             float64 `json:"max_monthly_loss_pct" binding:"required,gt=0,lte=60"`
	MaxPositionPct                float64 `json:"max_position_pct" binding:"required,gt=0,lte=100"`
	MaxSectorPct                  float64 `json:"max_sector_pct" binding:"required,gt=0,lte=100"`
	CashReservePct                float64 `json:"cash_reserve_pct" binding:"gte=0,lte=100"`
	MaxOpenPositions              int     `json:"max_open_positions" binding:"required,gte=1,lte=50"`
	LeverageAllowed               bool    `json:"leverage_allowed"`
	RiskPerTradePct               float64 `json:"risk_per_trade_pct" binding:"required,gt=0,lte=10"`
	CorrelationThreshold          float64 `json:"correlation_threshold" binding:"gte=0,lte=1"`
	MaxCorrelatedPositions        int     `json:"max_correlated_positions" binding:"required,gte=1,lte=20"`
	AccountAutoSuspendDrawdownPct float64 `json:"account_auto_suspend_drawdown_pct" binding:"required,gt=0,lte=80"`
	KillSwitch                    bool    `json:"kill_switch"`
}

func (h *RiskHandler) UpdateSettings(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var req UpdateRiskSettingsRequest
	if !bindJSON(c, &req) {
		return
	}

	updates := models.RiskSetting{
		UserID:                        userID.(uuid.UUID),
		RiskProfile:                   req.RiskProfile,
		MaxDailyLossPct:               req.MaxDailyLossPct,
		MaxWeeklyLossPct:              req.MaxWeeklyLossPct,
		MaxMonthlyLossPct:             req.MaxMonthlyLossPct,
		MaxPositionPct:                req.MaxPositionPct,
		MaxSectorPct:                  req.MaxSectorPct,
		CashReservePct:                req.CashReservePct,
		MaxOpenPositions:              req.MaxOpenPositions,
		LeverageAllowed:               req.LeverageAllowed,
		RiskPerTradePct:               req.RiskPerTradePct,
		CorrelationThreshold:          req.CorrelationThreshold,
		MaxCorrelatedPositions:        req.MaxCorrelatedPositions,
		AccountAutoSuspendDrawdownPct: req.AccountAutoSuspendDrawdownPct,
		KillSwitch:                    req.KillSwitch,
	}

	var previous models.RiskSetting
	hadPrevious := database.DB.Where("user_id = ?", userID).First(&previous).Error == nil

	if err := database.DB.Save(&updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update risk settings"})
		return
	}

	// Audited: "the daily loss cap was raised to 20% an hour before the loss"
	// is exactly the question an incident review has to be able to answer, and
	// changes to these limits previously left no trace at all. The kill switch
	// in particular is a safety control whose state history matters.
	entry := audit.Entry{
		Action: audit.ActionRiskSettingsUpdate, TargetType: "risk_settings", TargetID: updates.UserID.String(),
		Summary: "risk limits updated",
		After:   updates,
	}
	if hadPrevious {
		entry.Before = previous
		if previous.KillSwitch != updates.KillSwitch {
			state := "disengaged"
			if updates.KillSwitch {
				state = "ENGAGED"
			}
			entry.Summary = "kill switch " + state
		}
	}
	audit.Record(c, entry)

	c.JSON(http.StatusOK, updates)
}
