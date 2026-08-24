// data_rights.go covers the two self-serve endpoints India's DPDP Act
// motivates: a copy of a user's own data, and a way to close their
// account. Both are conservative, defensible implementations rather than
// a final legal determination of what DPDP specifically requires --
// see CloseAccount's own doc comment for why "close" (scrub PII, keep the
// append-only financial/audit trail) rather than "delete" is what this
// codebase can safely offer today without a specific legal answer on
// retention obligations, and RUNBOOK.md's "Suspected data breach"
// section, which touches the same territory from the incident-response
// side.
package handlers

import (
	"fmt"
	"net/http"
	"time"

	"flowtrade/internal/api/middleware"
	"flowtrade/internal/audit"
	"flowtrade/internal/auth"
	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// DataExportResponse is every category of a user's own data this app
// currently tracks, minus anything this app would never hand back through
// any API regardless (password hash, MFA secret, encrypted broker
// credentials, PAN/DOB in the clear -- see models.Profile's own doc
// comment on why those never serialize at all).
type DataExportResponse struct {
	ExportedAt time.Time `json:"exported_at"`

	Account struct {
		UserID          uuid.UUID  `json:"user_id"`
		Email           string     `json:"email"`
		CreatedAt       time.Time  `json:"created_at"`
		EmailVerifiedAt *time.Time `json:"email_verified_at"`
		MFAEnabled      bool       `json:"mfa_enabled"`
	} `json:"account"`

	Profile models.Profile `json:"profile"`

	Portfolios    []models.Portfolio      `json:"portfolios"`
	Positions     []models.Position       `json:"positions"`
	Automations   []models.Automation     `json:"automations"`
	Trades        []models.Trade          `json:"trades"`
	Orders        []models.Order          `json:"orders"`
	Notifications []models.Notification   `json:"notifications"`
	Watchlist     []models.WatchlistItem  `json:"watchlist"`
	RiskSettings  *models.RiskSetting     `json:"risk_settings,omitempty"`
	Favorites     []models.UserStrategy   `json:"favorites"`
	Ratings       []models.StrategyRating `json:"ratings"`

	// BrokerConnections carries only what a customer already sees on the
	// Brokers page -- broker code, label, status -- never the credential
	// row (see models.BrokerCredential's own json:"-" tags, which already
	// keep it out of every response including this one).
	BrokerConnections []models.BrokerConnection `json:"broker_connections"`
}

// GetDataExport returns everything this app tracks about the calling user
// in one JSON document -- the DPDP "right to access/portability"
// endpoint. Read-only: unlike CloseAccount below, this changes nothing.
func GetDataExport(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var user models.User
	if err := database.DB.Where("id = ?", userID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
		return
	}
	var profile models.Profile
	database.DB.Where("id = ?", userID).First(&profile)

	resp := DataExportResponse{ExportedAt: time.Now(), Profile: decorateProfile(profile)}
	resp.Account.UserID = user.ID
	resp.Account.Email = user.Email
	resp.Account.CreatedAt = user.CreatedAt
	resp.Account.EmailVerifiedAt = user.EmailVerifiedAt
	resp.Account.MFAEnabled = user.MFAEnabled

	database.DB.Where("user_id = ?", userID).Find(&resp.Portfolios)
	database.DB.Where("user_id = ?", userID).Find(&resp.Positions)
	database.DB.Where("user_id = ?", userID).Find(&resp.Automations)
	// Trades/Orders can be large for a long-lived account -- capped at the
	// most recent 5,000 of each, same order of magnitude
	// PortfolioHandler.GetHistory's own defaultHistoryLimit/maxHistoryLimit
	// use for the identical "this table only grows" reasoning. A customer
	// wanting the complete, unbounded history already has it in the
	// Trades/Orders tabs' own paginated views; this export is a snapshot,
	// not a replacement for those.
	database.DB.Where("user_id = ?", userID).Order("executed_at desc").Limit(5000).Find(&resp.Trades)
	database.DB.Where("user_id = ?", userID).Order("created_at desc").Limit(5000).Find(&resp.Orders)
	database.DB.Where("user_id = ?", userID).Order("created_at desc").Limit(1000).Find(&resp.Notifications)
	database.DB.Where("user_id = ?", userID).Find(&resp.Watchlist)
	database.DB.Where("user_id = ? AND is_favorite = ?", userID, true).Find(&resp.Favorites)
	database.DB.Where("user_id = ?", userID).Find(&resp.Ratings)
	database.DB.Where("user_id = ?", userID).Find(&resp.BrokerConnections)

	var rs models.RiskSetting
	if err := database.DB.Where("user_id = ?", userID).First(&rs).Error; err == nil {
		resp.RiskSettings = &rs
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionUserDataExport, TargetType: "user", TargetID: userID.String(),
		Summary: "user downloaded their own data export",
	})

	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="flowtrade-data-export-%s.json"`, time.Now().Format("2006-01-02")))
	c.JSON(http.StatusOK, resp)
}

type CloseAccountRequest struct {
	// Password re-confirms the request came from the account owner, not
	// just whoever holds a currently-valid access token -- the same
	// re-authentication posture destructive account actions elsewhere in
	// this codebase use (see handlers.DisableMFA's identical requirement).
	Password string `json:"password" binding:"required"`
}

// CloseAccount is the DPDP "right to erasure" endpoint, implemented as a
// close-and-scrub rather than a hard row delete. This is a deliberately
// conservative middle ground, not a final legal determination:
//
//   - Scrubbed (this account can no longer be identified by these):
//     email (replaced with an unreachable deleted-<uuid>@flowtrade.invalid
//     placeholder -- keeps the unique index intact without leaking a real
//     address), full name, phone, PAN/DOB (cleared), MFA secret, password
//     hash (replaced with an unusable value), every broker credential
//     (deleted outright -- there is no reason to keep a live, decryptable
//     secret for an account that can no longer log in to use it).
//   - Stopped: every automation (status -> "stopped", so nothing keeps
//     placing orders for a closed account), broker connections marked
//     "disconnected".
//   - Revoked: every outstanding session (TokenVersion bumped, same
//     mechanism "sign out everywhere" already uses).
//   - Deliberately NOT touched: Trade, Order, RiskEvent, AuditLog,
//     StrategyDecision, Portfolio, Position rows. CLAUDE.md's append-only
//     rule for financial and audit records holds regardless of an account
//     closure request -- these stay associated with the same (now
//     anonymized) UserID. Whether India's DPDP Act's own retention
//     exceptions require this, permit it, or require something more
//     specific is exactly the open legal question RUNBOOK.md's breach
//     section and this repo's own broader retention-policy note (W8-05)
//     already flag as unresolved -- this implementation is the safe
//     default until that answer lands, not a substitute for it.
func CloseAccount(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req CloseAccountRequest
	if !bindJSON(c, &req) {
		return
	}

	var user models.User
	if err := database.DB.Where("id = ?", userID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
		return
	}
	if user.ClosedAt != nil {
		c.JSON(http.StatusOK, gin.H{"message": "this account is already closed"})
		return
	}
	if !auth.CheckPassword(req.Password, user.PasswordHash) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "incorrect password"})
		return
	}

	now := time.Now()
	placeholderEmail := fmt.Sprintf("deleted-%s@flowtrade.invalid", uuid.NewString())
	// An unusable bcrypt-shaped hash, not just "" -- an empty PasswordHash
	// would make auth.CheckPassword's bcrypt.CompareHashAndPassword error
	// out (safe, but for the wrong reason: a malformed-hash error, not a
	// deliberate "no password can ever match this" value). ClosedAt already
	// blocks login before password comparison is reached, so this is
	// belt-and-suspenders, not the primary guard.
	const unusablePasswordHash = "$2a$12$closedaccountclosedaccountuclosedaccountclosedaccou"

	err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.User{}).Where("id = ?", userID).Updates(map[string]any{
			"email":                 placeholderEmail,
			"password_hash":         unusablePasswordHash,
			"mfa_enabled":           false,
			"mfa_secret_encrypted":  "",
			"mfa_backup_codes_hash": "",
			"current_refresh_jti":   "",
			"token_version":         gorm.Expr("token_version + 1"),
			"closed_at":             now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.Profile{}).Where("id = ?", userID).Updates(map[string]any{
			"full_name": "", "phone": "", "phone_verified": false,
			"pan_encrypted": "", "dob_encrypted": "",
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.Automation{}).
			Where("user_id = ? AND status IN ?", userID, []string{models.AutomationRunning, models.AutomationSuspended, models.AutomationPaused}).
			Update("status", models.AutomationStopped).Error; err != nil {
			return err
		}
		var connIDs []uuid.UUID
		tx.Model(&models.BrokerConnection{}).Where("user_id = ?", userID).Pluck("id", &connIDs)
		if len(connIDs) > 0 {
			if err := tx.Unscoped().Where("broker_connection_id IN ?", connIDs).Delete(&models.BrokerCredential{}).Error; err != nil {
				return err
			}
			if err := tx.Model(&models.BrokerConnection{}).Where("id IN ?", connIDs).Update("status", "disconnected").Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		zap.L().Error("handlers: failed to close account", zap.String("user_id", userID.String()), zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to close account"})
		return
	}

	middleware.InvalidateTokenVersionCache(userID)

	audit.Record(c, audit.Entry{
		Action: audit.ActionUserAccountClosed, TargetType: "user", TargetID: userID.String(),
		Summary: "user closed their own account",
	})

	c.JSON(http.StatusOK, gin.H{"message": "your account has been closed"})
}
