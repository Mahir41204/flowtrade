package handlers

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/auth"
	"flowtrade/internal/config"
	"flowtrade/internal/crypto"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// backupCodeCount/backupCodeBytes: 8 one-time recovery codes, each 5 random
// bytes (40 bits) base32-encoded into an 8-character code -- enough entropy
// that guessing is infeasible, short enough to type from a printout.
const (
	backupCodeCount = 8
	backupCodeBytes = 5
)

// EnrollMFA starts TOTP enrollment: generates a secret, encrypts it at rest
// (crypto.Encrypt, same AES-256-GCM key as broker credentials), and returns
// it for the user to add to an authenticator app. MFAEnabled stays false
// until ConfirmMFA proves the user actually captured a working code -- an
// enrollment that's never confirmed must never silently start being
// enforced, or a user who abandoned setup partway through would be locked
// out on their next login with no code to give.
func (h *AuthHandler) EnrollMFA(c *gin.Context) {
	userID := c.MustGet("user_id").(uuid.UUID)

	var user models.User
	if err := database.DB.First(&user, "id = ?", userID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if user.MFAEnabled {
		c.JSON(http.StatusConflict, gin.H{"error": "MFA is already enabled -- disable it first to re-enroll"})
		return
	}

	secret, err := crypto.GenerateTOTPSecret()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate MFA secret"})
		return
	}
	encrypted, err := crypto.Encrypt(config.AppConfig.CredentialEncryptionKey, secret)
	if err != nil {
		if errors.Is(err, crypto.ErrKeyNotConfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "MFA isn't available on this deployment yet -- CREDENTIAL_ENCRYPTION_KEY is not configured"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to store MFA secret"})
		return
	}

	if err := database.DB.Model(&user).Update("mfa_secret_encrypted", encrypted).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to start MFA enrollment"})
		return
	}

	otpauthURL := fmt.Sprintf("otpauth://totp/FlowTrade:%s?secret=%s&issuer=FlowTrade&digits=6&period=30",
		user.Email, secret)
	c.JSON(http.StatusOK, gin.H{"secret": secret, "otpauth_url": otpauthURL})
}

type ConfirmMFARequest struct {
	Code string `json:"code" binding:"required"`
}

// ConfirmMFA finishes enrollment: a valid code proves the authenticator app
// was actually set up correctly, only then does MFAEnabled flip on and
// backup codes get issued (returned exactly once -- only their bcrypt
// hashes are kept, the same one-way storage as a password, see
// auth.HashPassword).
func (h *AuthHandler) ConfirmMFA(c *gin.Context) {
	userID := c.MustGet("user_id").(uuid.UUID)

	var req ConfirmMFARequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var user models.User
	if err := database.DB.First(&user, "id = ?", userID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if user.MFASecretEncrypted == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no MFA enrollment in progress -- call enroll first"})
		return
	}

	secret, err := crypto.Decrypt(config.AppConfig.CredentialEncryptionKey, user.MFASecretEncrypted)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read MFA secret"})
		return
	}
	if !crypto.ValidateTOTPCode(secret, req.Code) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "incorrect code"})
		return
	}

	rawCodes, hashedJSON, err := generateBackupCodes()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate backup codes"})
		return
	}

	if err := database.DB.Model(&user).Updates(map[string]any{
		"mfa_enabled":           true,
		"mfa_backup_codes_hash": hashedJSON,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to enable MFA"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAuthMFAEnabled, TargetType: "user", TargetID: user.ID.String(),
		Summary: "MFA enabled",
	})

	c.JSON(http.StatusOK, gin.H{
		"enabled":      true,
		"backup_codes": rawCodes,
		"warning":      "Save these backup codes now -- they will not be shown again. Each one works exactly once if you lose access to your authenticator app.",
	})
}

type DisableMFARequest struct {
	Password string `json:"password" binding:"required"`
}

// DisableMFA requires the account password again -- MFA is a
// security-lowering action to reverse, so it gets the same bar as changing
// it would (see ResetPassword's equivalent reasoning for why a recovery
// action re-checks identity rather than trusting an already-authenticated
// request alone, which could be a hijacked session rather than the owner).
func (h *AuthHandler) DisableMFA(c *gin.Context) {
	userID := c.MustGet("user_id").(uuid.UUID)

	var req DisableMFARequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var user models.User
	if err := database.DB.First(&user, "id = ?", userID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if !auth.CheckPassword(req.Password, user.PasswordHash) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "incorrect password"})
		return
	}

	if err := database.DB.Model(&user).Updates(map[string]any{
		"mfa_enabled":           false,
		"mfa_secret_encrypted":  "",
		"mfa_backup_codes_hash": "",
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to disable MFA"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAuthMFADisabled, TargetType: "user", TargetID: user.ID.String(),
		Summary: "MFA disabled",
	})

	c.JSON(http.StatusOK, gin.H{"enabled": false})
}

type VerifyMFARequest struct {
	MFAPendingToken string `json:"mfa_pending_token" binding:"required"`
	Code            string `json:"code" binding:"required"`
}

// VerifyMFALogin is the second step of a login for an MFA-enabled account
// (see AuthHandler.Login's mfa_required branch): the pending token proves
// the password was already correct, this endpoint checks the TOTP code (or
// consumes a backup code) and, only then, issues a real session.
func (h *AuthHandler) VerifyMFALogin(c *gin.Context) {
	var req VerifyMFARequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	claims, err := auth.ValidateMFAPendingToken(req.MFAPendingToken)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "MFA challenge expired -- please log in again"})
		return
	}

	var user models.User
	if err := database.DB.First(&user, "id = ?", claims.UserID).Error; err != nil || !user.MFAEnabled {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "MFA challenge is no longer valid -- please log in again"})
		return
	}

	secret, err := crypto.Decrypt(config.AppConfig.CredentialEncryptionKey, user.MFASecretEncrypted)
	if err == nil && crypto.ValidateTOTPCode(secret, req.Code) {
		issueSession(c, user, roleFor(user.ID))
		return
	}

	if consumed, ok := consumeBackupCode(&user, req.Code); ok {
		if err := database.DB.Model(&user).Update("mfa_backup_codes_hash", consumed).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record backup code use"})
			return
		}
		issueSession(c, user, roleFor(user.ID))
		return
	}

	c.JSON(http.StatusUnauthorized, gin.H{"error": "incorrect code"})
}

// generateBackupCodes returns the raw codes (shown to the user once) and the
// JSON array of their bcrypt hashes (what actually gets stored).
func generateBackupCodes() (raw []string, hashedJSON string, err error) {
	raw = make([]string, backupCodeCount)
	hashes := make([]string, backupCodeCount)
	for i := range raw {
		buf := make([]byte, backupCodeBytes)
		if _, err := rand.Read(buf); err != nil {
			return nil, "", err
		}
		code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
		raw[i] = code
		hash, err := auth.HashPassword(code)
		if err != nil {
			return nil, "", err
		}
		hashes[i] = hash
	}
	b, err := json.Marshal(hashes)
	if err != nil {
		return nil, "", err
	}
	return raw, string(b), nil
}

// consumeBackupCode checks code against user's remaining backup-code hashes
// and, if it matches one, returns the JSON array with that hash removed
// (never reusable) plus true. The caller is responsible for persisting the
// returned JSON.
func consumeBackupCode(user *models.User, code string) (remainingJSON string, ok bool) {
	if user.MFABackupCodesHash == "" {
		return "", false
	}
	var hashes []string
	if err := json.Unmarshal([]byte(user.MFABackupCodesHash), &hashes); err != nil {
		return "", false
	}
	for i, h := range hashes {
		if auth.CheckPassword(code, h) {
			remaining := append(hashes[:i:i], hashes[i+1:]...)
			b, err := json.Marshal(remaining)
			if err != nil {
				return "", false
			}
			return string(b), true
		}
	}
	return "", false
}
