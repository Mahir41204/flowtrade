package handlers

import (
	"errors"
	"flowtrade/internal/alerts"
	"flowtrade/internal/api/middleware"
	"flowtrade/internal/audit"
	"flowtrade/internal/auth"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/ratelimit"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AuthHandler struct{}

// refreshCookieName/refreshCookiePath scope the refresh token cookie tightly:
// only the two endpoints that ever need to read it receive it on every
// request, rather than it riding along on every single API call the way a
// site-wide cookie would.
const (
	refreshCookieName = "rf_refresh"
	refreshCookiePath = "/api/auth"
)

// setRefreshCookie is the other half of moving the refresh token out of
// localStorage (see frontend/src/lib/api/http.ts). It never touches
// JavaScript: httpOnly means an XSS payload can read neither this cookie nor
// -- since the access token now lives only in an in-memory JS variable, never
// persisted -- anything long-lived at all. Secure is gated on Environment
// rather than always-on so local http development still works.
//
// SameSite=None (only reachable in production, where Secure is also true --
// browsers reject None without Secure) rather than Lax/Strict: the frontend
// and this API are not guaranteed to share a registrable domain, and a
// same-site-only cookie would silently stop being sent the moment they don't.
// This is safe without a separate CSRF token because the cookie only
// authenticates POST /api/auth/refresh and /api/auth/logout -- a
// cross-site request forged against either can mint or revoke tokens for the
// legitimate user, but CORS (a strict origin allow-list, see middleware.CORS)
// stops the forging site from ever reading the response, so nothing of value
// crosses the trust boundary.
func setRefreshCookie(c *gin.Context, token string) {
	isProd := strings.EqualFold(config.AppConfig.Environment, "production")
	sameSite := http.SameSiteLaxMode
	if isProd {
		sameSite = http.SameSiteNoneMode
	}
	c.SetSameSite(sameSite)
	c.SetCookie(refreshCookieName, token, int(auth.RefreshTokenTTL.Seconds()), refreshCookiePath, "", isProd, true)
}

func clearRefreshCookie(c *gin.Context) {
	isProd := strings.EqualFold(config.AppConfig.Environment, "production")
	sameSite := http.SameSiteLaxMode
	if isProd {
		sameSite = http.SameSiteNoneMode
	}
	c.SetSameSite(sameSite)
	c.SetCookie(refreshCookieName, "", -1, refreshCookiePath, "", isProd, true)
}

// emailVerificationTTL/passwordResetTTL bound how long an emailed link stays
// usable. Verification is long because it's a one-time, low-urgency step;
// reset is short because a stale reset link sitting in an inbox is a bigger
// liability than the inconvenience of asking a slow user to request a new one.
const (
	emailVerificationTTL = 24 * time.Hour
	passwordResetTTL     = time.Hour
)

// sendAuthLink emails a verification/reset link and, when neither email path
// is configured, logs it instead of silently doing nothing (which is
// alerts.SendEmail's normal no-op behavior -- fine for optional trade
// alerts, not fine here, since login is hard-gated on email verification --
// see AuthHandler.Login). Without this fallback, any deployment that hasn't
// set up SMTP/Brevo yet -- including local development -- could register an
// account and then never be able to verify it.
//
// Checks BOTH SMTPHost and BrevoAPIKey before falling back to the log: this
// used to check only SMTPHost, so a deployment with Brevo configured but no
// SMTP (alerts.SendEmail tries Brevo first, see internal/alerts) silently
// hit this branch on every send and never actually emailed anyone.
//
// The link itself is only logged outside production -- it carries a live,
// one-time-use token (see auth.GenerateOpaqueToken), and logging it in
// production would let anyone with log access complete email verification or
// reset a password for the account it was issued to.
func sendAuthLink(to, purpose, heading string, paragraphs []string, ctaText, link string) {
	if config.AppConfig.SMTPHost == "" && config.AppConfig.BrevoAPIKey == "" {
		if strings.EqualFold(config.AppConfig.Environment, "production") {
			zap.L().Error("auth: no email path is configured -- this account cannot complete verification/reset until SMTP_HOST or BREVO_API_KEY is set (link not logged)",
				zap.String("to", to), zap.String("purpose", purpose))
			alertOnEmailDeliveryFailure("No email path is configured in production (SMTP_HOST/BREVO_API_KEY both unset) -- " +
				"nobody can complete email verification or a password reset until one is set.")
			return
		}
		zap.L().Info("auth: no email path is configured -- logging the link that would have been emailed",
			zap.String("to", to), zap.String("purpose", purpose), zap.String("link", link))
		return
	}
	htmlBody, textBody := alerts.RenderEmail(heading, paragraphs, ctaText, link)
	if err := alerts.SendEmail(to, "FlowTrade: "+purpose, htmlBody, textBody); err != nil {
		zap.L().Warn("auth: failed to send email", zap.String("to", to), zap.String("purpose", purpose), zap.Error(err))
		alertOnEmailDeliveryFailure(fmt.Sprintf("SendEmail failed for purpose %q: %s", purpose, err.Error()))
	}
}

// alertOnEmailDeliveryFailure raises a platform-wide OpsAlert the FIRST
// time email delivery breaks within a 15-minute window, then stays quiet
// for the rest of that window even if every subsequent attempt also fails
// -- reuses internal/ratelimit's shared Postgres counter as a dedupe gate
// (limit=1 per window; see ratelimit.FixedWindowAllow) rather than the
// risk package's own day-bucketed idempotency key, since this needs to
// fire far sooner than once a day when genuinely broken. Without this, a
// customer stuck unable to verify their email or reset a password had no
// symptom anywhere an operator would see -- sendAuthLink's failure path
// was a log line and nothing else.
func alertOnEmailDeliveryFailure(detail string) {
	allowed, _ := ratelimit.FixedWindowAllow(database.DB, "opsalert-email-delivery-failure", 1, 15*time.Minute)
	if !allowed {
		return // already alerted within this window -- see this func's own doc comment
	}
	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityCritical, Source: models.AlertSourceEmailDelivery,
		Title: "Email delivery is failing", Body: detail,
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		zap.L().Error("auth: failed to raise email-delivery-failure OpsAlert", zap.Error(err))
	}
}

// verificationEmailContent doubles as this app's welcome message -- there is
// no separate "welcome" email, on purpose: the first email anyone gets from
// FlowTrade is also the one thing they actually need to act on (verifying),
// so combining the two means the one email that matters most is also the
// one guaranteed to be read.
func verificationEmailContent() (heading string, paragraphs []string) {
	return "Welcome to FlowTrade", []string{
		"Thanks for signing up. Verify your email to activate your account and start deploying strategies.",
		"This link expires in 24 hours. If you didn't create this account, you can ignore this email.",
	}
}

func passwordResetEmailContent() (heading string, paragraphs []string) {
	return "Reset your password", []string{
		"A password reset was requested for your FlowTrade account.",
		"This link expires in 1 hour. If you didn't request this, you can ignore this email -- your password will not change.",
	}
}

// issueSession mints an access/refresh pair, sets the refresh cookie, and
// writes the standard {access_token, user} success envelope -- the shared
// tail end of every flow that ends in a real, logged-in session (password
// login, a freshly-verified email, a completed MFA challenge).
func issueSession(c *gin.Context, user models.User, role string) {
	access, refresh, refreshJTI, err := auth.GenerateTokens(user.ID, role, scopesFor(user.ID), user.TokenVersion)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}
	// Best-effort, logged not fatal: a failure here means the NEXT refresh
	// with this token won't match CurrentRefreshJTI and gets treated as a
	// (false-positive) reuse -- annoying (a forced re-login) but not a
	// security hole in either direction, so it doesn't block issuing the
	// session that was actually requested.
	if err := database.DB.Model(&models.User{}).Where("id = ?", user.ID).
		Update("current_refresh_jti", refreshJTI).Error; err != nil {
		zap.L().Warn("auth: failed to record new refresh token JTI", zap.String("user_id", user.ID.String()), zap.Error(err))
	}
	setRefreshCookie(c, refresh)
	c.JSON(http.StatusOK, gin.H{
		"access_token": access,
		"user": gin.H{
			"id":    user.ID,
			"email": user.Email,
			"role":  role,
		},
	})
}

// roleFor looks up a user's role, defaulting to "user" -- the same fallback
// every other handler in this file already applies when the row is missing.
// roleFor looks up a user's coarse role ("user" or "admin"), defaulting to
// "user" if the row is somehow missing.
//
// Deliberately filters to just those two values rather than taking whatever
// row Postgres happens to return first: a user can now hold more than one
// UserRole row (the coarse role plus any of models.AdminScopes), and an
// unfiltered "first row" query would be non-deterministic about which one
// comes back -- an admin could unluckily get handed "trading_ops" as their
// Claims.Role, fail middleware.RequireRole("admin") on every request, and be
// completely locked out of a panel they actually have access to.
func roleFor(userID uuid.UUID) string {
	var role models.UserRole
	if err := database.DB.Where("user_id = ? AND role IN ?", userID, []string{"user", "admin"}).
		First(&role).Error; err != nil {
		return "user"
	}
	return role.Role
}

// scopesFor returns every granular admin scope (models.AdminScopes) userID
// currently holds, or an empty slice for a non-admin. See models.AdminScopes'
// doc comment for what each scope unlocks and middleware.RequireScope for
// how it's enforced.
func scopesFor(userID uuid.UUID) []string {
	var rows []models.UserRole
	if err := database.DB.Where("user_id = ? AND role IN ?", userID, models.AdminScopes).Find(&rows).Error; err != nil {
		return nil
	}
	scopes := make([]string, 0, len(rows))
	for _, r := range rows {
		scopes = append(scopes, r.Role)
	}
	return scopes
}

// earlyAccessAllowed reports whether email/role may use Register/Login while
// config.AppConfig.EarlyAccessMode is on. Always true when the gate itself
// is off. role is irrelevant for Register (a brand-new account has none
// yet) -- callers there pass "".
func earlyAccessAllowed(email, role string) bool {
	if !config.AppConfig.EarlyAccessMode {
		return true
	}
	if config.AppConfig.EarlyAccessOwnerEmail != "" && email == config.AppConfig.EarlyAccessOwnerEmail {
		return true
	}
	return role == "admin"
}

// recordWaitlistSignup upserts a WaitlistSignup row -- one row per email
// regardless of how many times they try, bumping AttemptCount/LastAttemptAt
// on repeats rather than growing the table unbounded. Best-effort: a failure
// here must never be the reason a blocked caller doesn't get the friendly
// response, so callers ignore the error (logged, not surfaced).
func recordWaitlistSignup(email, source string) {
	now := time.Now()
	err := database.DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "email"}},
		DoUpdates: clause.Assignments(map[string]any{
			// Table-qualified: Postgres's ON CONFLICT DO UPDATE SET sees
			// both the existing row and the proposed (excluded) row in
			// scope, so an unqualified "attempt_count" is ambiguous --
			// verified directly against Postgres (ERROR: column reference
			// "attempt_count" is ambiguous) before landing on this form.
			"attempt_count":   gorm.Expr("waitlist_signups.attempt_count + 1"),
			"last_attempt_at": now,
		}),
	}).Create(&models.WaitlistSignup{
		ID: uuid.New(), Email: email, Source: source, AttemptCount: 1,
		CreatedAt: now, LastAttemptAt: now,
	}).Error
	if err != nil {
		zap.L().Warn("Failed to record waitlist signup", zap.Error(err))
	}
}

// earlyAccessResponse is the message shown to anyone the gate blocks --
// deliberately warm rather than a bare 403, since these are exactly the
// people the product wants back once real signups open.
func earlyAccessResponse() gin.H {
	return gin.H{
		"error": "FlowTrade is still in development. We'd love to have you as one of our first customers -- " +
			"we've noted your interest and will be in touch when signups open.",
		"code": "early_access_only",
	}
}

// devLinkForResponse surfaces an emailed link directly in the API response,
// but ONLY outside production (same isProd gate as the dev JWT-secret
// fallback below). Local development and the integration test suite have no
// real mailbox to check; this is the same well-established escape hatch
// that pattern uses elsewhere, explicitly named so it can never be mistaken
// for a production response shape.
func devLinkForResponse(link string) string {
	if strings.EqualFold(config.AppConfig.Environment, "production") {
		return ""
	}
	return link
}

type RegisterRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required,min=8"`
	FullName string `json:"full_name"`
	// Not binding:"required" for the same reason FullName isn't: this
	// struct is also the target of a handful of scripted/test registration
	// paths that predate this field and don't care about it. The signup
	// FORM (frontend/src/routes/auth.tsx) is what actually enforces "every
	// real user provides a phone number" via a required input -- the API
	// boundary itself stays permissive.
	Phone string `json:"phone"`
}

func (h *AuthHandler) Register(c *gin.Context) {
	var req RegisterRequest
	if !bindJSON(c, &req) {
		return
	}

	// Normalized before both the insert and every later lookup, so casing
	// can't produce duplicate accounts on one address -- see auth.NormalizeEmail.
	email := auth.NormalizeEmail(req.Email)

	// Gate checked before any real work (password hashing, DB writes) --
	// a brand-new registration has no role yet, so only the configured
	// owner email can pass here; see earlyAccessAllowed's doc comment.
	if !earlyAccessAllowed(email, "") {
		recordWaitlistSignup(email, "register")
		c.JSON(http.StatusForbidden, earlyAccessResponse())
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		zap.L().Error("Failed to hash password", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	rawVerifyToken, verifyHash, err := auth.GenerateOpaqueToken()
	if err != nil {
		zap.L().Error("Failed to generate email verification token", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	verifyExpires := time.Now().Add(emailVerificationTTL)

	user := models.User{
		ID:                         uuid.New(),
		Email:                      email,
		PasswordHash:               hash,
		EmailVerificationTokenHash: verifyHash,
		EmailVerificationExpiresAt: &verifyExpires,
	}

	tx := database.DB.Begin()
	if err := tx.Create(&user).Error; err != nil {
		tx.Rollback()
		// Only a unique-constraint violation means "already registered". Any
		// other failure is ours, and reporting it as a conflict told the user
		// (wrongly) that the address was taken.
		if isUniqueViolation(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "an account with this email already exists"})
			return
		}
		zap.L().Error("Failed to create user", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create the account"})
		return
	}

	profile := models.Profile{
		ID:          user.ID,
		Email:       user.Email,
		FullName:    req.FullName,
		Phone:       strings.TrimSpace(req.Phone),
		KYCStatus:   "pending",
		RiskProfile: "moderate",
	}
	if err := tx.Create(&profile).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create profile"})
		return
	}

	role := models.UserRole{
		ID:     uuid.New(),
		UserID: user.ID,
		Role:   "user", // default role
	}
	if err := tx.Create(&role).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to assign role"})
		return
	}

	// Seed starting portfolios so a brand-new user can place a manual
	// trade or see a meaningful dashboard total immediately, without first
	// having to deploy an automation (which would otherwise be the only
	// thing that lazily creates a portfolio -- see
	// internal/engine/engine.go's loadOrCreatePortfolio). Cash starts at 0
	// (not a pre-loaded demo balance) at the product owner's explicit
	// request. NOTE: there is currently no deposit/add-funds endpoint
	// anywhere in the app (see PortfolioHandler) -- until one exists, a
	// new account cannot deploy any automation or place a manual trade
	// (both require available cash) without capital being added directly
	// against the database.
	// Only "paper" -- live_sim was removed (redundant with paper: it ran
	// through the exact same simulated-fill code path in engine.go, never
	// touched the real broker connection it required, and existed only as
	// an extra probationary rung between paper and live). See automation.go's
	// validAutomationModes and portfolio.go's depositableModes, the other
	// two places that used to also accept it.
	starterPortfolios := []models.Portfolio{
		{ID: uuid.New(), UserID: user.ID, Mode: "paper", Cash: 0, EquityValue: 0},
	}
	if err := tx.Create(&starterPortfolios).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create starting portfolios"})
		return
	}

	// The registration form's own "by creating an account you agree to the
	// Terms of Service and Privacy Policy" copy IS the acceptance event --
	// see models.AgreementAcceptance's doc comment for why this is where
	// it's recorded rather than a separate checkbox/endpoint.
	agreements := []models.AgreementAcceptance{
		{ID: uuid.New(), UserID: user.ID, AgreementType: models.AgreementTermsOfService,
			Version: models.AgreementCurrentVersion, IPAddress: c.ClientIP()},
		{ID: uuid.New(), UserID: user.ID, AgreementType: models.AgreementPrivacyPolicy,
			Version: models.AgreementCurrentVersion, IPAddress: c.ClientIP()},
	}
	if err := tx.Create(&agreements).Error; err != nil {
		tx.Rollback()
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record agreement acceptance"})
		return
	}

	tx.Commit()

	link := fmt.Sprintf("%s/auth/verify-email?token=%s", config.AppConfig.PublicAppURL, rawVerifyToken)
	heading, paragraphs := verificationEmailContent()
	sendAuthLink(user.Email, "verify your email", heading, paragraphs, "Verify email", link)

	notifyAdmin("new signup", "New account created", []string{
		"Name: " + orNotProvided(profile.FullName),
		"Email: " + user.Email,
		"Phone: " + orNotProvided(profile.Phone),
		"Signed up: " + time.Now().Format("02 Jan 2006, 15:04 MST"),
	})

	// No tokens: login is gated on EmailVerifiedAt (see AuthHandler.Login),
	// so there is no session yet to hand back -- only once VerifyEmail
	// succeeds does a real access/refresh pair get issued.
	c.JSON(http.StatusCreated, gin.H{
		"message":               "Account created. Check your email to verify your account before signing in.",
		"email":                 user.Email,
		"dev_verification_link": devLinkForResponse(link),
	})
}

// ---------------------------------------------------------------------------
// PER-ACCOUNT LOGIN ATTEMPT LIMITING
// ---------------------------------------------------------------------------
// middleware.RateLimit("auth", 10, time.Minute), mounted on the whole
// /api/auth group, already bounds requests per IP across
// register+login+refresh -- but it's keyed on the CALLER's address, which a
// distributed attempt (many source IPs, one targeted account) never
// touches: 10/minute/IP means effectively unlimited guesses against one
// email as long as no single IP exceeds its own separate share. This closes
// that gap the same way mfaAttemptsExceeded already closes it for the MFA
// step (see that block's own doc comment in mfa.go for the identical
// shared-Postgres-counter reasoning) -- duplicated here rather than shared
// because the two key on different identifiers: userID there, since MFA
// only ever runs once a password is already known-correct; the normalized
// email here, since a login attempt may target an account that doesn't
// even exist yet.
// ---------------------------------------------------------------------------

const (
	// maxLoginAttempts bounds failed login attempts per email within
	// loginAttemptWindow before Login refuses outright with the SAME
	// generic message a wrong password already gets -- an attacker learns
	// nothing more from hitting this limit than from an ordinary
	// wrong-password response. Matches maxMFAAttempts (mfa.go) rather than
	// the per-IP "auth" bucket's 10 -- a distinct number on purpose, so the
	// two limiters' boundaries don't coincide and mask each other.
	maxLoginAttempts = 5
	// loginAttemptWindow is deliberately longer than mfaAttemptWindow: a
	// real user mistyping their password a few times in a row clears
	// mfa's window quickly by getting the NEXT step right, but a
	// forgotten password can mean several genuine tries spread over
	// several minutes before giving up and using "forgot password" --
	// 15 minutes comfortably covers that without meaningfully helping a
	// sustained guessing attempt, which needs orders of magnitude more
	// than 10 attempts to matter against a real bcrypt-hashed password.
	loginAttemptWindow = 15 * time.Minute
)

// loginAttemptsKey namespaces this limiter's rows within the shared
// rate_limit_buckets table -- middleware.RateLimit uses the same table
// with its own "<route>|<ip>" namespace, mfaAttemptsKey uses
// "mfa-attempts|<user id>", and this must never collide with either.
func loginAttemptsKey(email string) string {
	return "login-attempts|" + email
}

// loginAttemptsExceeded is a read-only check, run before any real work (a
// DB read, a bcrypt comparison) -- see mfaAttemptsExceeded's identical
// reasoning: only an actual wrong guess, never this check itself, counts
// against the limit.
func loginAttemptsExceeded(email string) bool {
	count, _, err := ratelimit.Peek(database.DB, loginAttemptsKey(email))
	if err != nil {
		// Fails open, matching middleware.RateLimit/mfaAttemptsExceeded's
		// identical posture: this guards against a brute force, not a
		// safety-critical trading gate, so a transient DB hiccup should
		// degrade to "not limited" rather than lock every account out.
		zap.L().Warn("auth: failed to check login attempt counter", zap.Error(err))
		return false
	}
	return count >= maxLoginAttempts
}

func recordFailedLoginAttempt(email string) {
	if err := ratelimit.Increment(database.DB, loginAttemptsKey(email), loginAttemptWindow); err != nil {
		zap.L().Warn("auth: failed to record failed login attempt", zap.Error(err))
	}
}

// clearLoginAttempts resets the counter once the password is proven
// correct -- a legitimate user who fumbled their password a couple of
// times before getting it right should not carry that against a future
// login, the same forgiveness clearMFAAttempts already gives a correct
// TOTP/backup code after prior wrong guesses.
func clearLoginAttempts(email string) {
	if err := ratelimit.Reset(database.DB, loginAttemptsKey(email)); err != nil {
		zap.L().Warn("auth: failed to clear login attempt counter", zap.Error(err))
	}
}

type LoginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req LoginRequest
	if !bindJSON(c, &req) {
		return
	}

	email := auth.NormalizeEmail(req.Email)
	if loginAttemptsExceeded(email) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many failed login attempts -- please try again in a few minutes, or reset your password"})
		return
	}

	var user models.User
	if err := database.DB.Where("email = ?", email).First(&user).Error; err != nil {
		recordFailedLoginAttempt(email)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}

	if !auth.CheckPassword(req.Password, user.PasswordHash) {
		recordFailedLoginAttempt(email)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
		return
	}
	clearLoginAttempts(email)

	// Checked only after the password succeeds, same reasoning as every
	// other post-password check below: a closed account's email is
	// already scrubbed to an unreachable placeholder (see
	// handlers.CloseAccount), so this can never be reached with a real
	// email/password pair belonging to a still-open account anyway -- this
	// is a defense-in-depth backstop, not the primary gate.
	if user.ClosedAt != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "this account has been closed"})
		return
	}

	// Same reasoning as the email-verification check just below: only
	// checked once the password is known-correct, so a wrong-password
	// attempt on a non-allowed account still gets a plain "invalid
	// credentials" rather than confirming the account exists at all.
	if !earlyAccessAllowed(user.Email, roleFor(user.ID)) {
		recordWaitlistSignup(user.Email, "login")
		c.JSON(http.StatusForbidden, earlyAccessResponse())
		return
	}

	// Checked only after the password succeeds, so this can safely be a
	// specific, helpful message -- an attacker who doesn't already know the
	// password never reaches this branch, so it leaks nothing an
	// unauthenticated caller could use to enumerate accounts.
	if user.EmailVerifiedAt == nil {
		c.JSON(http.StatusForbidden, gin.H{
			"error": "please verify your email before signing in -- check your inbox, or request a new link",
			"code":  "email_unverified",
		})
		return
	}

	if user.MFAEnabled {
		pending, err := auth.GenerateMFAPendingToken(user.ID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to start MFA challenge"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"mfa_required": true, "mfa_pending_token": pending})
		return
	}

	issueSession(c, user, roleFor(user.ID))
}

// Refresh exchanges a valid, unexpired refresh token -- read from the
// httpOnly rf_refresh cookie, never from the request body (see
// setRefreshCookie) -- for a new access/refresh pair. It re-reads the user's
// role from the database rather than trusting the role embedded in the
// refresh token, so a role change (e.g. an admin demoting a user) takes
// effect on the next refresh instead of only once the old refresh token's
// full 7-day lifetime has elapsed.
func (h *AuthHandler) Refresh(c *gin.Context) {
	refreshToken, err := c.Cookie(refreshCookieName)
	if err != nil || refreshToken == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "no refresh session -- please log in again"})
		return
	}

	claims, err := auth.ValidateRefreshToken(refreshToken)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired refresh token"})
		return
	}

	var user models.User
	if err := database.DB.First(&user, "id = ?", claims.UserID).Error; err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired refresh token"})
		return
	}

	role := roleFor(user.ID)

	// The refresh token's own version must still match the stored counter --
	// a token issued before a "sign out everywhere" is dead, and refreshing
	// with it must not mint a live pair.
	if claims.TokenVersion != user.TokenVersion {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "this session has been signed out -- please log in again"})
		return
	}

	// Reuse detection: this token's own JTI must match the most recently
	// issued one on record. A mismatch means an OLDER refresh token is
	// being presented after a NEWER one already rotated it -- which can
	// only happen if the token was copied and used by someone other than
	// whoever holds the current, legitimate one (a stolen cookie, a
	// leaked backup, a browser extension that read it). The server can't
	// tell which holder is legitimate and which is the attacker, so the
	// safe response is the same one "sign out everywhere" already gives:
	// bump TokenVersion, killing every outstanding token for this account
	// -- including whichever one the attacker is now holding -- and force
	// a fresh login. See auth.Claims.RefreshJTI's own doc comment for why
	// an empty CurrentRefreshJTI on an unmigrated row never trips this.
	if claims.RefreshJTI != user.CurrentRefreshJTI {
		newVersion := user.TokenVersion + 1
		if err := database.DB.Model(&user).Update("token_version", newVersion).Error; err != nil {
			zap.L().Error("auth: failed to bump token version after detecting refresh token reuse",
				zap.String("user_id", user.ID.String()), zap.Error(err))
		} else {
			middleware.InvalidateTokenVersionCache(user.ID)
		}
		zap.L().Warn("auth: refresh token reuse detected -- every session for this account has been revoked",
			zap.String("user_id", user.ID.String()))
		clearRefreshCookie(c)
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": "a previously used session token was presented again -- every session on this account has been signed out as a precaution. Please log in again.",
			"code":  "refresh_reuse_detected",
		})
		return
	}

	access, refresh, refreshJTI, err := auth.GenerateTokens(user.ID, role, scopesFor(user.ID), user.TokenVersion)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}
	if err := database.DB.Model(&user).Update("current_refresh_jti", refreshJTI).Error; err != nil {
		zap.L().Warn("auth: failed to record rotated refresh token JTI", zap.String("user_id", user.ID.String()), zap.Error(err))
	}

	// Rotated, not reused -- a fresh refresh token on every exchange, same as
	// the old body-based flow did.
	setRefreshCookie(c, refresh)
	c.JSON(http.StatusOK, gin.H{
		"access_token": access,
	})
}

type VerifyEmailRequest struct {
	Token string `json:"token" binding:"required"`
}

// VerifyEmail is what the link in the registration email points at. Success
// logs the user straight in -- issuing a session here (rather than making
// them separately log in right after) is the whole point of a link-based
// flow instead of "go type your password in again".
func (h *AuthHandler) VerifyEmail(c *gin.Context) {
	var req VerifyEmailRequest
	if !bindJSON(c, &req) {
		return
	}

	hash := auth.HashOpaqueToken(req.Token)
	var user models.User
	err := database.DB.Where("email_verification_token_hash = ? AND email_verification_token_hash <> '' AND email_verification_expires_at > ?",
		hash, time.Now()).First(&user).Error
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "this verification link is invalid or has expired -- request a new one"})
		return
	}

	now := time.Now()
	if err := database.DB.Model(&user).Updates(map[string]any{
		"email_verified_at":             now,
		"email_verification_token_hash": "",
		"email_verification_expires_at": nil,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to verify email"})
		return
	}
	user.EmailVerifiedAt = &now

	audit.Record(c, audit.Entry{
		Action: audit.ActionAuthEmailVerified, TargetType: "user", TargetID: user.ID.String(),
		Summary: "email verified",
	})

	issueSession(c, user, roleFor(user.ID))
}

type ResendVerificationRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// genericSentResponse is deliberately identical whether or not the address
// belongs to a real, unverified account -- an attacker probing emails
// through this endpoint learns nothing either way. Contrast with Register's
// own 409, which still does leak existence (see the Login/Register split
// discussion in the codebase audit this hardened); closing that fully would
// mean removing instant account creation, a product tradeoff left alone here.
func genericSentResponse(link string) gin.H {
	return gin.H{
		"message":  "If that address has an account awaiting verification, a new link was just sent.",
		"dev_link": devLinkForResponse(link),
	}
}

func (h *AuthHandler) ResendVerification(c *gin.Context) {
	var req ResendVerificationRequest
	if !bindJSON(c, &req) {
		return
	}

	var user models.User
	err := database.DB.Where("email = ? AND email_verified_at IS NULL", auth.NormalizeEmail(req.Email)).First(&user).Error
	if err != nil {
		// Same response as the success path -- see genericSentResponse.
		c.JSON(http.StatusOK, genericSentResponse(""))
		return
	}

	rawToken, hash, err := auth.GenerateOpaqueToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	expires := time.Now().Add(emailVerificationTTL)
	database.DB.Model(&user).Updates(map[string]any{
		"email_verification_token_hash": hash,
		"email_verification_expires_at": expires,
	})

	link := fmt.Sprintf("%s/auth/verify-email?token=%s", config.AppConfig.PublicAppURL, rawToken)
	heading, paragraphs := verificationEmailContent()
	sendAuthLink(user.Email, "verify your email", heading, paragraphs, "Verify email", link)

	c.JSON(http.StatusOK, genericSentResponse(link))
}

type ForgotPasswordRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// ForgotPassword always responds identically regardless of whether the
// address is registered -- the whole reason this exists rather than a plain
// "reset my password" field is to not become another enumeration oracle.
func (h *AuthHandler) ForgotPassword(c *gin.Context) {
	var req ForgotPasswordRequest
	if !bindJSON(c, &req) {
		return
	}

	var user models.User
	if err := database.DB.Where("email = ?", auth.NormalizeEmail(req.Email)).First(&user).Error; err != nil {
		c.JSON(http.StatusOK, genericSentResponse(""))
		return
	}

	rawToken, hash, err := auth.GenerateOpaqueToken()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	expires := time.Now().Add(passwordResetTTL)
	database.DB.Model(&user).Updates(map[string]any{
		"password_reset_token_hash": hash,
		"password_reset_expires_at": expires,
	})

	link := fmt.Sprintf("%s/auth/reset-password?token=%s", config.AppConfig.PublicAppURL, rawToken)
	heading, paragraphs := passwordResetEmailContent()
	sendAuthLink(user.Email, "reset your password", heading, paragraphs, "Reset password", link)

	c.JSON(http.StatusOK, genericSentResponse(link))
}

type ResetPasswordRequest struct {
	Token       string `json:"token" binding:"required"`
	NewPassword string `json:"new_password" binding:"required,min=8"`
}

// ResetPassword also bumps TokenVersion, signing the account out everywhere
// -- the standard response to "someone just proved control of this
// account's recovery email", whether that was the legitimate owner or
// (worse) someone who'd stolen an active session and the owner is now
// locking them out.
func (h *AuthHandler) ResetPassword(c *gin.Context) {
	var req ResetPasswordRequest
	if !bindJSON(c, &req) {
		return
	}

	hash := auth.HashOpaqueToken(req.Token)
	var user models.User
	err := database.DB.Where("password_reset_token_hash = ? AND password_reset_token_hash <> '' AND password_reset_expires_at > ?",
		hash, time.Now()).First(&user).Error
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "this reset link is invalid or has expired -- request a new one"})
		return
	}

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	if err := database.DB.Model(&user).Updates(map[string]any{
		"password_hash":             newHash,
		"password_reset_token_hash": "",
		"password_reset_expires_at": nil,
		"token_version":             gorm.Expr("token_version + 1"),
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to reset password"})
		return
	}
	middleware.InvalidateTokenVersionCache(user.ID)

	audit.Record(c, audit.Entry{
		Action: audit.ActionAuthPasswordReset, TargetType: "user", TargetID: user.ID.String(),
		Summary: "password reset via emailed link -- all sessions signed out",
	})

	c.JSON(http.StatusOK, gin.H{"message": "Password reset. Please sign in with your new password."})
}

// isUniqueViolation reports whether err is Postgres' unique-constraint error
// (SQLSTATE 23505), as opposed to any other write failure.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "23505") ||
		strings.Contains(msg, "duplicate key value") ||
		strings.Contains(msg, "UNIQUE constraint")
}

// Logout revokes every token already issued to the caller by bumping their
// token version (see auth.Claims.TokenVersion). Both the access token in the
// request and any refresh token held anywhere stop working immediately.
//
// There was previously no server-side logout at all -- the frontend simply
// deleted its copy from localStorage, which does nothing to a token an
// attacker has already copied.
func (h *AuthHandler) Logout(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID, ok := userIDVal.(uuid.UUID)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "not authenticated"})
		return
	}

	if err := database.DB.Model(&models.User{}).Where("id = ?", userID).
		Update("token_version", gorm.Expr("token_version + 1")).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign out"})
		return
	}

	// Drop the cached version so the revocation bites now on this instance
	// rather than after the cache TTL.
	middleware.InvalidateTokenVersionCache(userID)
	clearRefreshCookie(c)

	audit.Record(c, audit.Entry{
		Action: audit.ActionAuthLogoutAll, TargetType: "user", TargetID: userID.String(),
		Summary: "all sessions revoked",
	})

	c.JSON(http.StatusOK, gin.H{"success": true})
}
