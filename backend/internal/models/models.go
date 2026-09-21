package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type User struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	// Email is stored lower-cased and trimmed (see auth.NormalizeEmail).
	// Without that normalization "User@x.com" and "user@x.com" pass the
	// unique index as two distinct accounts, and a user who signs up with
	// one casing and logs in with another simply can't get back in.
	Email        string `gorm:"type:text;uniqueIndex;not null" json:"email"`
	PasswordHash string `gorm:"type:text;not null" json:"-"`
	// TokenVersion is the revocation counter embedded in every issued JWT
	// (see auth.Claims.TokenVersion). Bumping it invalidates every access AND
	// refresh token already in circulation for this user, which is what makes
	// "log out everywhere" and "sign out on password change" possible at all:
	// the tokens themselves are stateless and can't otherwise be recalled
	// before their own expiry (7 days for a refresh token).
	TokenVersion int `gorm:"not null;default:0" json:"-"`
	// CurrentRefreshJTI is the JTI (see auth.Claims.RefreshJTI) of the
	// most recently issued refresh token -- the reuse-detection pointer
	// checked on every /auth/refresh call. A presented refresh token
	// whose JTI doesn't match this is an OLDER token being replayed after
	// a newer one already rotated it, which bumps TokenVersion (revoking
	// every outstanding token for this user) rather than silently issuing
	// yet another pair. Empty ("") for a row that predates this column or
	// hasn't refreshed since -- see Claims.RefreshJTI's own doc comment
	// for why that's the safe default, not a gap.
	CurrentRefreshJTI string `gorm:"type:text;not null;default:''" json:"-"`

	// EmailVerifiedAt is nil until the user follows the link from their
	// verification email (see handlers.AuthHandler.VerifyEmail). New
	// registrations must verify before logging in; rows that predate this
	// column are backfilled to "verified at signup" (see
	// database.backfillEmailVerification) so the requirement never locks out
	// someone who registered before it existed.
	EmailVerifiedAt *time.Time `json:"email_verified_at"`
	// EmailVerificationTokenHash/EmailVerificationExpiresAt hold a SHA-256
	// hash of the single outstanding verification token (see
	// internal/auth/tokens.go) -- never the raw token, so reading the row
	// alone (a DB dump, a backup) can't mint a working link. Cleared once
	// verification succeeds; overwritten (not appended to) on every resend.
	EmailVerificationTokenHash string     `gorm:"type:text" json:"-"`
	EmailVerificationExpiresAt *time.Time `json:"-"`

	// PasswordResetTokenHash/PasswordResetExpiresAt are the same pattern for
	// "forgot password" -- one outstanding token at a time, hashed at rest,
	// overwritten by each new request rather than accumulating.
	PasswordResetTokenHash string     `gorm:"type:text" json:"-"`
	PasswordResetExpiresAt *time.Time `json:"-"`

	// MFA is TOTP (RFC 6238) -- the same primitive
	// internal/broker/motilaloswal already implements for its own 2FA, now
	// shared via internal/crypto.TOTP rather than reimplemented here.
	// MFASecretEncrypted is AES-256-GCM (internal/crypto.Encrypt) using
	// CREDENTIAL_ENCRYPTION_KEY, exactly like a broker credential -- never
	// stored or serialized in the clear. MFABackupCodesHash is a JSON array
	// of bcrypt-hashed one-time recovery codes; a code is removed from the
	// array the moment it's used, so it can never be replayed.
	MFAEnabled         bool   `gorm:"not null;default:false" json:"mfa_enabled"`
	MFASecretEncrypted string `gorm:"type:text" json:"-"`
	MFABackupCodesHash string `gorm:"type:text" json:"-"`

	// ClosedAt is set once by handlers.CloseAccount and never cleared --
	// this app has no "reopen a closed account" flow, matching CLAUDE.md's
	// broader posture that a historical fact, once recorded, isn't quietly
	// reversed. A closed account can no longer log in (see AuthHandler.
	// Login's own check) -- everything identifying WHO the account belonged
	// to is scrubbed at closure time (email replaced with an
	// unreachable placeholder, full name/phone/PAN/DOB cleared, broker
	// credentials deleted outright), but the row itself, and every
	// financial/audit record tied to its UserID (Trade, Order, RiskEvent,
	// AuditLog, StrategyDecision), is deliberately NOT deleted -- CLAUDE.md's
	// append-only rule for those tables holds regardless of an account
	// closure request. See handlers.CloseAccount's own doc comment for the
	// full scope of what is and isn't touched, and for why this is framed
	// as "close" rather than "delete" -- the two are not the same request
	// and this app can only safely offer the former without a definitive
	// answer (see SPEC's own open question) on which historical fields
	// India's DPDP Act actually requires retaining.
	ClosedAt *time.Time `json:"closed_at"`

	CreatedAt time.Time `gorm:"default:now();not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// Profile.KYCStatus moves through pending -> submitted -> verified|rejected.
// A rejected user can resubmit (back to submitted); verified is terminal --
// see api/handlers/kyc.go for the state machine.
type Profile struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	FullName string    `gorm:"type:text" json:"full_name"`
	Email    string    `gorm:"type:text" json:"email"`
	// Phone is collected at signup (see AuthHandler.Register) -- plaintext,
	// not encrypted like PAN/DOB below: it's contact information, not
	// government ID material, and the admin notification email needs to
	// read it directly. Empty for any account created before this field
	// existed; no backfill possible (nothing to derive it from).
	Phone string `gorm:"type:text" json:"phone"`
	// PhoneVerified gates paper/live trading (see handlers.
	// ManualTradeHandler.Place and handlers.AutomationHandler.Create) --
	// there's no free SMS/OTP gateway wired in (every real provider --
	// MSG91, Twilio, Vonage -- charges per message, none has a viable
	// permanent free tier), so this is self-attested: VerifyPhone flips it
	// straight to true on request, the same posture SubmitKYC's own doc
	// comment already discloses for identity details generally. Resets to
	// false whenever Phone changes (see UpdateProfile) -- otherwise a
	// verified flag would keep applying to a DIFFERENT, never-verified
	// number after an edit.
	PhoneVerified bool   `gorm:"not null;default:false" json:"phone_verified"`
	KYCStatus     string `gorm:"type:text;default:'pending';not null" json:"kyc_status"`
	// PANEncrypted/DOBEncrypted hold the user's government ID material,
	// AES-256-GCM encrypted with CREDENTIAL_ENCRYPTION_KEY exactly like
	// BrokerCredential's secrets (see internal/crypto). A PAN is regulated
	// personal data under India's DPDP Act; it previously sat here in
	// plaintext and serialized straight into API responses, including the
	// admin KYC queue's bulk listing. Neither field is ever serialized now --
	// the API exposes a masked derivation instead (see MaskPAN), and the full
	// value never leaves the server at all.
	//
	// Only populated once the user submits KYC; both empty is
	// indistinguishable from "never submitted" (KYCStatus 'pending' covers
	// that case).
	PANEncrypted string `gorm:"type:text" json:"-"`
	DOBEncrypted string `gorm:"type:text" json:"-"` // dd/mm/yyyy, same convention as broker.Credentials.DOB
	// PAN/DOB are the legacy plaintext columns, retained only so
	// database.MigratePlaintextKYC can find and clear rows written before
	// encryption existed. Never read or written by application code, and
	// never serialized. Drop them once every deployment has migrated.
	PAN            string     `gorm:"type:text" json:"-"`
	DOB            string     `gorm:"type:text" json:"-"`
	KYCSubmittedAt *time.Time `gorm:"type:timestamptz" json:"kyc_submitted_at"`
	KYCReviewedAt  *time.Time `gorm:"type:timestamptz" json:"kyc_reviewed_at"`
	// KYCReviewerNotes carries the admin's reason on rejection, or an
	// optional note on approval -- shown back to the user either way.
	KYCReviewerNotes string    `gorm:"type:text" json:"kyc_reviewer_notes"`
	RiskProfile      string    `gorm:"type:text;default:'moderate';not null" json:"risk_profile"`
	CreatedAt        time.Time `gorm:"default:now();not null" json:"created_at"`
	// PANMask is a display-only derivation ("ABCDE1234F" -> "XXXXX1234X"),
	// populated by the handler that returns this profile to its owner. Not a
	// column -- it's recomputed from the decrypted PAN on the way out so the
	// real value never has to leave the server to render the "we have your
	// PAN on file" state.
	PANMask string `gorm:"-" json:"pan_mask,omitempty"`
	// KYCSubmitted reports whether identity details are on file, replacing
	// the old "is the pan field non-empty" check callers used to do against
	// the now-unserialized plaintext column.
	KYCSubmitted bool `gorm:"-" json:"kyc_submitted"`

	// PANVerification* records the result of a real vendor check against
	// the current submission (see internal/kyc/cashfree), populated by
	// handlers.SubmitKYC only when CASHFREE_CLIENT_ID/SECRET are
	// configured. Empty/false/nil means "not checked" -- either the vendor
	// isn't configured, or the check itself failed and SubmitKYC degraded
	// gracefully rather than blocking the submission on it. This is
	// evidence for the human reviewer in ReviewKYC, never a gate on its
	// own: nothing in this codebase auto-approves or auto-rejects KYC based
	// on these fields. Deliberately doesn't store the vendor's registered
	// name -- see cashfree.VerifyPANResult's doc comment for why.
	PANVerificationChecked   bool       `gorm:"not null;default:false" json:"pan_verification_checked"`
	PANVerificationValid     bool       `gorm:"not null;default:false" json:"pan_verification_valid"`
	PANVerificationStatus    string     `gorm:"type:text;default:''" json:"pan_verification_status"`
	PANVerificationNameMatch string     `gorm:"type:text;default:''" json:"pan_verification_name_match"`
	PANVerificationCheckedAt *time.Time `gorm:"type:timestamptz" json:"pan_verification_checked_at"`

	// Persona* records the state of a full identity-verification inquiry
	// (government ID + selfie/liveness match) against internal/kyc/persona --
	// PANVerification*'s single-endpoint-check shape doesn't fit this: a
	// Persona inquiry is a multi-step flow the user completes on Persona's
	// own hosted page, and the result arrives asynchronously via
	// handlers.PersonaWebhook, not inline in the request that started it.
	// Same governing rule as PANVerification*: evidence for the human
	// reviewer in ReviewKYC, never an auto-approve/auto-reject gate on its
	// own. PersonaInquiryID is the most recent inquiry created for this
	// profile -- a resubmission (see SubmitKYC) starts a fresh one rather
	// than reusing a stale in-progress inquiry.
	PersonaInquiryID string     `gorm:"type:text;default:''" json:"persona_inquiry_id"`
	PersonaStatus    string     `gorm:"type:text;default:''" json:"persona_status"`
	PersonaCheckedAt *time.Time `gorm:"type:timestamptz" json:"persona_checked_at"`
}

// MaskPAN renders a PAN for display without revealing it: India's format is
// 5 letters, 4 digits, 1 letter, and the 4 digits alone don't identify
// anyone, so they're the part kept for recognisability.
func MaskPAN(pan string) string {
	if len(pan) != 10 {
		if pan == "" {
			return ""
		}
		return "XXXXXXXXXX"
	}
	return "XXXXX" + pan[5:9] + "X"
}

// RateLimitBucket backs ratelimit.Peek/Increment/Reset/FixedWindowAllow --
// the shared-state, multi-replica-safe counter behind middleware.RateLimit
// and the MFA guess limiter (handlers.mfaAttemptsExceeded), replacing what
// used to be two independent in-memory map+mutex implementations. Key is
// caller-namespaced (e.g. "auth|203.0.113.5", "mfa-attempts|<user-id>") so
// unrelated limiters sharing this one table never collide.
type RateLimitBucket struct {
	Key        string    `gorm:"type:text;primaryKey" json:"-"`
	Count      int       `gorm:"not null;default:0" json:"-"`
	WindowEnds time.Time `gorm:"type:timestamptz;not null" json:"-"`
}

// RateLimitTokenBucket backs ratelimit.TokenBucketAllow -- the same
// shared-Postgres-state approach for a continuous-refill token bucket,
// used by livemarket.Service to guard the real, account-wide Twelve Data
// API quota across every replica of this process.
type RateLimitTokenBucket struct {
	Key        string    `gorm:"type:text;primaryKey" json:"-"`
	Tokens     float64   `gorm:"not null" json:"-"`
	LastRefill time.Time `gorm:"type:timestamptz;not null" json:"-"`
}

type UserRole struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_role" json:"user_id"`
	Role   string    `gorm:"type:text;not null;uniqueIndex:idx_user_role" json:"role"`
}

// Granular admin scopes. A user still needs the coarse "admin" UserRole row
// to reach the /api/admin group at all (unchanged -- see middleware.RequireRole
// on adminGroup); these are additional UserRole rows, held alongside it, that
// middleware.RequireScope checks for the specific admin endpoints that need
// finer control than "any admin." Before this existed every admin account was
// the same single role, so a customer-support hire reviewing KYC submissions
// necessarily also had the ability to flatten a user's live positions or
// revoke a SEBI filing -- there was no way to grant one without the other.
//
// idx_user_role is unique on (user_id, role) together, not on user_id alone,
// so one user holding "admin" plus one or more of these needs no schema
// change -- just more rows.
const (
	AdminScopeCustomerSupport = "customer_support" // read-only admin views + KYC review
	AdminScopeTradingOps      = "trading_ops"      // + halt/resume, restrictions, flatten, SEBI filing, backtest recompute, alerts
	AdminScopePlatformAdmin   = "platform_admin"   // + min-capital changes, granting/revoking these scopes
)

// AdminScopes lists every granular admin scope. Used by the backfill that
// grandfathers pre-existing "admin" accounts into all three (see
// database.backfillAdminScopes) and by the admin role-management endpoints
// to validate a requested scope string.
var AdminScopes = []string{AdminScopeCustomerSupport, AdminScopeTradingOps, AdminScopePlatformAdmin}

type Strategy struct {
	ID              uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Name            string     `gorm:"type:text;not null" json:"name"`
	EngineKey       string     `gorm:"type:text;not null;default:''" json:"engine_key"`
	Category        string     `gorm:"type:text;not null" json:"category"`
	Description     string     `gorm:"type:text;not null" json:"description"`
	LongDescription string     `gorm:"type:text" json:"long_description"`
	Config          string     `gorm:"type:jsonb;default:'{}';not null" json:"config"`
	Stats           string     `gorm:"type:jsonb;default:'{}';not null" json:"stats"`
	RiskLevel       string     `gorm:"type:text;default:'medium';not null" json:"risk_level"`
	HoldingPeriod   string     `gorm:"type:text;default:'swing';not null" json:"holding_period"`
	MinCapital      float64    `gorm:"type:numeric;default:50000;not null" json:"min_capital"`
	IsPublic        bool       `gorm:"default:true;not null" json:"is_public"`
	AuthorID        *uuid.UUID `gorm:"type:uuid" json:"author_id"`
	// SEBIRegistrationStatus is one of the gates on real-money deployment:
	// unregistered|pending|registered. api/handlers/automation.go's Create
	// refuses mode "live" unless this reads "registered", alongside verified
	// KYC, a paper deployment on record for the strategy (see that file's
	// shadowModeMinDays -- currently 0 by product decision, so this is not
	// timed) and a connected broker.
	//
	// It is an operator attestation, not a verified fact -- an admin sets it
	// by hand (see admin.go's UpdateSEBIStatus, which is audit-logged). SEBI's
	// algo-registration requirement is specifically about automated order flow
	// reaching an exchange, which is exactly what mode "live" does.
	SEBIRegistrationStatus string `gorm:"type:text;default:'unregistered';not null" json:"sebi_registration_status"`
	// DataQuality declares what kind of data this strategy's rules actually
	// run against, and it IS an enforcement gate (unlike
	// SEBIRegistrationStatus above, which is only one input to the live
	// gate):
	//
	//   "real"                   -- every input is real market data.
	//   "simulated_fundamentals" -- the price series is real, but the
	//                               financial-statement inputs are generated
	//                               (see marketdata/fundamentals.go, which
	//                               fabricates EBIT/book value/the nine
	//                               Piotroski signals from a seeded PRNG).
	//
	// Magic Formula and Piotroski F-Score rank REAL NSE securities on those
	// invented numbers. They are genuinely interesting to watch in paper
	// mode and completely unfit to allocate money against, so
	// api/handlers/automation.go refuses to deploy a "simulated_fundamentals"
	// strategy in any mode other than paper until a real fundamentals feed
	// replaces the generator. Empty is treated as "real" for rows written
	// before this field existed.
	DataQuality string `gorm:"type:text;default:'real';not null" json:"data_quality"`
	// BeginnerFriendly flags a strategy as suitable for a first-time user's
	// first deploy: simple, explainable entry/exit logic (not a multi-factor
	// or fundamentals-based rank), a real backtested Sharpe ratio above zero
	// and max drawdown comfortably under 40%, a holding period measured in
	// days-to-weeks rather than months-to-years, and no unusually high
	// MinCapital. Set by hand (database.backfillBeginnerFriendlyStrategies),
	// not derived automatically -- a strategy's Stats can go stale or get
	// recomputed, and this shouldn't silently flip because of that.
	BeginnerFriendly bool `gorm:"default:false;not null" json:"beginner_friendly"`
	// SupportsFutures marks a strategy as eligible to run on NSE single-stock
	// futures (the continuous "-FUT" universe) rather than only cash equity.
	// Admin-set (database.backfillFuturesCapableStrategies + an admin PATCH),
	// mirroring BeginnerFriendly -- a strategy must also be engine.SymbolScoped
	// (it has to rank over a pool; a fixed-sleeve strategy makes no sense on
	// single-stock futures). Default false: every existing strategy is
	// equity-only until explicitly opted in.
	SupportsFutures bool      `gorm:"default:false;not null" json:"supports_futures"`
	CreatedAt       time.Time `gorm:"default:now();not null" json:"created_at"`
}

// FuturesCapable reports whether this strategy may be deployed / backtested on
// single-stock futures. See SupportsFutures.
func (s Strategy) FuturesCapable() bool { return s.SupportsFutures }

// SEBIRegistration is one filing record for one strategy's SEBI
// algo-trading registration status -- replacing the bare
// Strategy.SEBIRegistrationStatus string with something actually auditable:
// who filed it, when, under what registration/certificate number, and (if
// later revoked) who lifted it and why. Modeled as a log for the same
// reason as UserRestriction: a compliance status that can change needs its
// own history, not a single overwritable snapshot that loses the story the
// moment someone edits it again.
//
// Strategy.SEBIRegistrationStatus stays as a denormalized cache of the
// latest record's outcome (same pattern as Strategy.Stats caching the
// latest canonical backtest) -- automation.go's live-mode gate reads that
// single field with no join, exactly as before; this table is what makes
// "registered" mean something checkable rather than a checkbox anyone with
// admin access can flip with no trace of why.
type SEBIRegistration struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	StrategyID uuid.UUID `gorm:"type:uuid;not null;index:idx_sebireg_strategy_filed" json:"strategy_id"`
	// Status: pending | registered. Never "unregistered" here -- that's the
	// ABSENCE of any record for a strategy, not a value a filing takes; and
	// never "revoked" here either -- see RevokedAt below, which marks a
	// registered/pending record as no longer active without rewriting what
	// it originally said.
	Status string `gorm:"type:text;not null" json:"status"`
	// RegistrationNumber/DocumentReference are free text on purpose -- SEBI's
	// actual certificate/reference format isn't encoded here as a validated
	// pattern, since getting that wrong would silently reject a real
	// registration number over a formatting guess.
	RegistrationNumber string     `gorm:"type:text" json:"registration_number"`
	DocumentReference  string     `gorm:"type:text" json:"document_reference"`
	Notes              string     `gorm:"type:text" json:"notes"`
	FiledBy            uuid.UUID  `gorm:"type:uuid;not null" json:"filed_by"`
	FiledAt            time.Time  `gorm:"default:now();not null;index:idx_sebireg_strategy_filed" json:"filed_at"`
	RevokedBy          *uuid.UUID `gorm:"type:uuid" json:"revoked_by"`
	RevokedAt          *time.Time `json:"revoked_at"`
	RevokedReason      string     `gorm:"type:text" json:"revoked_reason"`
}

const (
	SEBIRegistrationStatusPending    = "pending"
	SEBIRegistrationStatusRegistered = "registered"
	// SEBIStrategyStatusUnregistered/Revoked are Strategy.SEBIRegistrationStatus
	// values, not SEBIRegistration.Status values -- see that field's own doc
	// comment on why "unregistered" and "revoked" never appear as a filing's
	// own status.
	SEBIStrategyStatusUnregistered = "unregistered"
	SEBIStrategyStatusRevoked      = "revoked"
)

// DataQuality values. See Strategy.DataQuality.
const (
	DataQualityReal                  = "real"
	DataQualitySimulatedFundamentals = "simulated_fundamentals"
)

// UsesSimulatedData reports whether this strategy is barred from anything
// other than paper mode. Empty DataQuality (pre-existing rows) means "real".
func (s Strategy) UsesSimulatedData() bool {
	return s.DataQuality == DataQualitySimulatedFundamentals
}

type UserStrategy struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_strategy" json:"user_id"`
	StrategyID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_strategy" json:"strategy_id"`
	IsFavorite bool      `gorm:"default:true;not null" json:"is_favorite"`
}

// StrategyRating is one user's 1-5 star rating of a strategy -- deliberately
// numeric-only, no free-text review body. A written-review field would open
// a whole new user-generated content surface needing its own moderation
// (profanity/spam filtering, admin review queue for the text itself) on top
// of what StrategyReport below already adds; a star alone gets "ratings"
// without that. Unique per (user, strategy) -- rating again overwrites the
// previous value, the same upsert shape ToggleFavorite already uses for
// UserStrategy above.
type StrategyRating struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_strategy_rating" json:"user_id"`
	StrategyID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_strategy_rating" json:"strategy_id"`
	Stars      int       `gorm:"not null" json:"stars"`
	CreatedAt  time.Time `gorm:"default:now();not null" json:"created_at"`
	UpdatedAt  time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// StrategyReport is one user's report of a public strategy (spam, misleading
// claims, something that looks unsafe to deploy) -- modeled as an append/
// resolve log the same way UserRestriction is: a report is never deleted or
// silently edited, only ever resolved with a note attached (CLAUDE.md's
// audit/explainability rules apply to moderation actions same as risk
// decisions). ResolvedBy/ResolvedAt/ResolutionNote stay nil/empty for an
// open report. There is deliberately no per-user rate limit column here --
// see the handler's own rate limiting instead (matches SupportHandler's
// precedent for a free-text user-submitted endpoint).
type StrategyReport struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	StrategyID     uuid.UUID  `gorm:"type:uuid;not null;index:idx_report_strategy_status" json:"strategy_id"`
	ReporterUserID uuid.UUID  `gorm:"type:uuid;not null" json:"reporter_user_id"`
	Reason         string     `gorm:"type:text;not null" json:"reason"`
	Status         string     `gorm:"type:text;default:'open';not null;index:idx_report_strategy_status" json:"status"`
	CreatedAt      time.Time  `gorm:"default:now();not null" json:"created_at"`
	ResolvedBy     *uuid.UUID `gorm:"type:uuid" json:"resolved_by"`
	ResolvedAt     *time.Time `json:"resolved_at"`
	ResolutionNote string     `gorm:"type:text" json:"resolution_note"`
	// Unpublished records whether resolving this report also flipped the
	// strategy's IsPublic to false -- lets the admin UI show "resolved, and
	// taken down" vs. "resolved, left up" without re-deriving it from the
	// strategy's current (possibly since-changed-again) IsPublic value.
	Unpublished bool `gorm:"not null;default:false" json:"unpublished"`
}

const (
	StrategyReportStatusOpen     = "open"
	StrategyReportStatusResolved = "resolved"
)

type BrokerConnection struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Broker       string    `gorm:"type:text;not null" json:"broker"`
	AccountLabel string    `gorm:"type:text" json:"account_label"`
	Status       string    `gorm:"type:text;default:'connected';not null" json:"status"`
	Permissions  string    `gorm:"type:jsonb;default:'[\"read\",\"trade\"]';not null" json:"permissions"`
	// LastError holds the reason the last Connect() attempt failed (empty
	// when Status is healthy) -- so a real broker's login failure is
	// explainable rather than a bare "error" status (see CLAUDE.md's
	// explainability rule).
	LastError string `gorm:"type:text" json:"last_error"`
	// AutoTradingEnabled gates whether the autonomous engine may route real
	// orders through this connection. Defaults OFF and is enforced by
	// engine.LiveRuntime, which refuses to place any order through a
	// connection with it disabled and halts the automation's entries with a
	// reason the user can read.
	//
	// It was previously written by the API and read by nothing at all, so a
	// user switching it off believed they had disarmed unattended real-money
	// trading while the runtime carried on placing orders regardless. A
	// safety control that does nothing is worse than not offering one.
	AutoTradingEnabled bool `gorm:"default:false;not null" json:"auto_trading_enabled"`
	// AuthMode mirrors BrokerCredential.AuthMode below, denormalized onto
	// this (fully serialized) model so the frontend can tell "hosted" (MO's
	// own login page; daily 6 AM token expiry needs a manual reconnect)
	// apart from "direct" (password on file; re-auths silently) without a
	// second request. Empty for the stub brokers, which have no credential
	// row at all.
	AuthMode    string    `gorm:"type:text" json:"auth_mode"`
	ConnectedAt time.Time `gorm:"default:now();not null" json:"connected_at"`
	LastPingAt  time.Time `gorm:"default:now();not null" json:"last_ping_at"`
}

// BrokerCredential holds a real broker's per-user login material -- kept in
// its own table (not on BrokerConnection) so it can eventually get tighter
// access control, matching db-design.md's original broker_credentials
// design ("no role has broad SELECT"). Every `json:"-"` field must never
// serialize into an API response -- handlers should never return this
// struct directly.
type BrokerCredential struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"-"`
	BrokerConnectionID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"-"`
	// AuthMode records which Connect flow produced this row: "hosted"
	// (Model A -- the broker's own login page; default, this app never sees
	// the password, so the fields below stay empty) or "direct" (Model B --
	// opt-in, this app holds the password/DOB/TOTP secret so it can
	// re-authenticate silently through the broker's daily token expiry). See
	// broker.HostedLoginBroker and api/handlers/broker.go's resolveSession,
	// which branches on this to decide whether a lapsed session can be
	// silently refreshed or needs the user to reconnect.
	AuthMode string `gorm:"type:text;default:'hosted';not null" json:"-"`
	// ExternalUserID is the broker's own account/client identifier (e.g.
	// Motilal Oswal's userid) -- not secret, just an identifier.
	ExternalUserID string `gorm:"type:text;not null" json:"-"`
	// Only populated when AuthMode is "direct". Encrypted via internal/crypto
	// (AES-256-GCM, CREDENTIAL_ENCRYPTION_KEY). DOB is the broker's "2FA"
	// value (date of birth); TOTPSecret is the base32 authenticator-app
	// secret used to generate login codes for automatic daily re-auth (see
	// internal/broker/motilaloswal).
	PasswordEncrypted   string `gorm:"type:text" json:"-"`
	DOBEncrypted        string `gorm:"type:text" json:"-"`
	TOTPSecretEncrypted string `gorm:"type:text" json:"-"`
	// Cached session -- short-lived (Motilal Oswal's expires daily at 6 AM
	// exchange time) and re-derived from the encrypted credentials above
	// whenever it lapses, so it's stored in plaintext: it grants no more
	// access than those credentials already would, and rotates on its own.
	SessionToken string `gorm:"type:text" json:"-"`
	// SessionExtra is a JSON-encoded map[string]string for broker-specific
	// secondary session state (e.g. Motilal Oswal's separately-issued
	// accesstoken) -- see broker.Session.Extra.
	SessionExtra     string     `gorm:"type:jsonb;default:'{}'" json:"-"`
	SessionExpiresAt *time.Time `json:"-"`
	CreatedAt        time.Time  `gorm:"default:now();not null" json:"-"`
	UpdatedAt        time.Time  `gorm:"default:now();not null" json:"-"`
}

type Portfolio struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_mode" json:"user_id"`
	Mode   string    `gorm:"type:text;not null;uniqueIndex:idx_user_mode" json:"mode"`
	Cash   float64   `gorm:"type:numeric;default:0;not null" json:"cash"`
	// EquityValue is the MARK-TO-MARKET value of this portfolio's open
	// positions, refreshed every engine tick (see engine.markToMarket) and on
	// every manual fill -- not the cost basis it used to accumulate. That
	// distinction is load-bearing well beyond display: portfolio value feeds
	// the single-position cap, the sector cap, the cash-reserve floor, the
	// allocation ceiling, ComputeSize's equity base and ValidateTrade's
	// backstop, all of which were previously sizing against a number that
	// never moved with the market.
	EquityValue float64 `gorm:"type:numeric;default:0;not null" json:"equity_value"`
	// CostBasis is the same book at what was paid for it. Kept alongside
	// EquityValue so unrealized P&L (EquityValue - CostBasis) is a stored
	// fact rather than something every consumer re-derives from positions.
	CostBasis float64 `gorm:"type:numeric;default:0;not null" json:"cost_basis"`
	// Version implements the optimistic locking CLAUDE.md requires of any
	// mutable table with concurrent writers, which this very much is: the
	// engine tick loop and a manual trade can both be mid read-modify-write
	// on the same row. Both paths now go through
	// portfolio.ApplyFill/portfolio.Save, which bump this and refuse a write
	// whose base version has moved underneath them.
	Version   int       `gorm:"not null;default:0" json:"version"`
	UpdatedAt time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// TotalValue is cash plus the marked-to-market book -- the figure every risk
// percentage is a percentage OF.
func (p Portfolio) TotalValue() float64 { return p.Cash + p.EquityValue }

// UnrealizedPnL is what the open book has made or lost but not yet realized.
func (p Portfolio) UnrealizedPnL() float64 { return p.EquityValue - p.CostBasis }

type Position struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	PortfolioID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_portfolio_symbol" json:"portfolio_id"`
	UserID      uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	// Mode is denormalized from the owning Portfolio so a position can be
	// attributed to paper vs live without a join. The API returns
	// positions across every portfolio a user has; without this the frontend
	// could not tell modes apart at all, so the dashboard was summing every
	// book into one "portfolio value" and the equity curve labelled "Paper
	// portfolio" interleaved all of them.
	Mode   string  `gorm:"type:text;not null;default:'paper'" json:"mode"`
	Symbol string  `gorm:"type:text;not null;uniqueIndex:idx_portfolio_symbol" json:"symbol"`
	Qty    float64 `gorm:"type:numeric;default:0;not null" json:"qty"`
	// AvgCost is per UNIT (per share for equity, per underlying-unit for a
	// future). Blended notional / units, so notional = Qty*AvgCost regardless
	// of instrument.
	AvgCost float64 `gorm:"type:numeric;default:0;not null" json:"avg_cost"`
	// InstrumentType is "equity" (default; every row written before this
	// existed) or "futures". A continuous "-FUT" Symbol is already a distinct
	// string from its underlying, so the (portfolio_id, symbol) unique index
	// needs no change -- cash RELIANCE and RELIANCE-FUT are separate rows.
	InstrumentType string `gorm:"type:text;default:'equity';not null" json:"instrument_type"`
	// LotSize is the futures contract's board lot in units (1 for equity),
	// carried so the UI can show "N units = M lots" without a catalog lookup.
	LotSize float64 `gorm:"type:numeric;default:1;not null" json:"lot_size"`
	// UnderlyingSymbol is the cash-equity ticker a "-FUT" position tracks
	// ("RELIANCE"), for grouping in the portfolio UI. Empty for equity.
	UnderlyingSymbol string    `gorm:"type:text" json:"underlying_symbol"`
	UpdatedAt        time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type Automation struct {
	ID                 uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID             uuid.UUID  `gorm:"type:uuid;not null" json:"user_id"`
	StrategyID         uuid.UUID  `gorm:"type:uuid;not null" json:"strategy_id"`
	BrokerConnectionID *uuid.UUID `gorm:"type:uuid" json:"broker_connection_id"`
	Mode               string     `gorm:"type:text;default:'paper';not null" json:"mode"`
	Capital            float64    `gorm:"type:numeric;default:100000;not null" json:"capital"`
	Status             string     `gorm:"type:text;default:'running';not null" json:"status"`
	RiskConfig         string     `gorm:"type:jsonb;default:'{}';not null" json:"risk_config"`
	// Symbols is a JSON array of tickers this automation's candidate pool is
	// confined to, overriding the user's shared watchlist for this
	// automation only (see engine.ResolveUniverse). The default "[]" means
	// "no override" -- falls back to the pre-existing watchlist/full-index
	// rule, so every row written before this field existed keeps behaving
	// exactly as it did. Only meaningful for a strategy engine.SymbolScoped
	// reports true for; api/handlers/automation.go's Create refuses to set
	// this for any other strategy rather than silently ignore it.
	Symbols string `gorm:"type:jsonb;default:'[]';not null" json:"symbols"`
	// UniverseMode picks which rule decides this automation's candidate pool
	// -- see engine.UniverseModeAll/Watchlist/Custom's own doc comments for
	// what each does. The column default ("watchlist") is deliberately NOT
	// what new deployments get -- api/handlers/automation.go's Create
	// defaults an omitted request field to "all" instead -- it exists purely
	// so every Automation row written before this field did keeps its exact
	// original behavior (watchlist-if-set, else full index) with zero
	// backfill needed.
	UniverseMode string `gorm:"type:text;default:'watchlist';not null" json:"universe_mode"`
	// Timeframe is the bar granularity this automation's strategy signals
	// are generated from -- "1day" (the default, and the ONLY behavior that
	// existed before this field) means every tick reads the same daily bars
	// it always has; anything else means the engine first resamples that
	// same stored daily history into coarser candles (see
	// engine.resampleForTimeframe) before handing them to the strategy
	// function, exactly the same "1week"/"1month"/"3month"/"6month"/"1year"
	// buckets GET /api/market/candles already offers for chart viewing (see
	// marketfeed.ResampleDaily) -- reusing proven bucketing rather than a
	// second implementation. "custom" is a fixed N-trading-day bucket
	// instead of a calendar one; see CustomTimeframeDays.
	//
	// A strategy's own period-based parameters (a "200-day SMA", a "12-1
	// month momentum" lookback) are expressed in units of WHATEVER
	// timeframe it's fed -- selecting "1week" doesn't rescale those
	// parameters, it reinterprets what one period means, the same way
	// switching a TradingView chart from daily to weekly candles changes
	// what a "200" moving average means without changing the number 200.
	// That's a deliberate, disclosed tradeoff (see the deploy UI's own
	// copy), not an oversight: rescaling every strategy's own constants per
	// timeframe would need per-strategy work this field doesn't attempt.
	//
	// The default ('1day') needs no backfill despite AutoMigrate never
	// populating new columns for existing rows (see CLAUDE.md) -- an empty
	// string reads identically to "1day" everywhere this is checked, so a
	// pre-existing row is behaviorally unchanged whether or not the column
	// default itself back-populated it.
	Timeframe string `gorm:"type:text;default:'1day';not null" json:"timeframe"`
	// CustomTimeframeDays is only read when Timeframe == "custom" -- the
	// bucket size in trading days (e.g. 10 -- "every 10 stored daily bars
	// become one candle"), not calendar days, so it isn't distorted by
	// weekends/holidays the way a calendar-day count would be.
	CustomTimeframeDays int `gorm:"default:0;not null" json:"custom_timeframe_days"`
	// InstrumentType is "equity" (default; every existing row) or "futures".
	// A "futures" automation ranks over marketdata.FUTSymbols instead of
	// NSESymbols, sizes in whole lots, and (until Stage 4) is paper-only and
	// gated behind featureflags.FlagSingleStockFutures. Empty reads as
	// "equity" everywhere it's checked, so no backfill is behaviourally
	// required.
	InstrumentType  string     `gorm:"type:text;default:'equity';not null" json:"instrument_type"`
	StartedAt       time.Time  `gorm:"default:now();not null" json:"started_at"`
	LastTickAt      *time.Time `json:"last_tick_at"`
	LastRebalanceAt *time.Time `json:"last_rebalance_at"`

	// EntriesHaltedAt/EntriesHaltedReason record that the engine has stopped
	// opening NEW positions for this automation while leaving exits enabled
	// -- today only the funding gate sets them (see
	// internal/engine/funding.go), when the account can no longer fund even
	// the smallest permissible order.
	//
	// This is distinct from Status: the automation is still "running" and
	// still evaluating the market, it just isn't allowed to add risk. Stored
	// on the row rather than recomputed so the UI can explain a quiet
	// automation without re-deriving the Risk Engine's cash arithmetic, and
	// so the halt survives a restart.
	EntriesHaltedAt     *time.Time `json:"entries_halted_at"`
	EntriesHaltedReason string     `gorm:"type:text" json:"entries_halted_reason"`

	// SuspendedReason explains a Status of "suspended", which the Risk Engine
	// sets on its own when an automation breaches its drawdown threshold (see
	// risk.CheckAndUpdateSuspension). Stored rather than recomputed so the UI
	// can show WHY without re-deriving the drawdown, and so the explanation
	// survives a restart -- previously the status flipped to "suspended" with
	// no reason recorded anywhere the user could reach, and the Automations
	// page didn't render that status at all, leaving the automation greyed out
	// with no explanation and no way to resume it.
	SuspendedReason string `gorm:"type:text" json:"suspended_reason"`

	// HaltedByAdminAt marks that this automation's current "paused" status
	// came from AdminHandler.HaltAutomations (the platform-wide emergency
	// stop), not from the user pausing it themselves. Without this
	// distinction, a "resume all" action to pair with halt-all would have
	// no way to avoid also resuming automations a user deliberately paused
	// on their own -- see AdminHandler.ResumeAutomations. Cleared whenever
	// the automation's status changes away from "paused" for any reason
	// (see AutomationHandler.UpdateStatus), so it never lingers stale.
	HaltedByAdminAt *time.Time `json:"halted_by_admin_at"`

	Strategy Strategy `gorm:"foreignKey:StrategyID" json:"strategies"` // Eager load
}

// Automation lifecycle statuses. Canonical strings -- previously typed as
// literals in six files, with "suspended" (which only the Risk Engine ever
// wrote) missing from the frontend's handling entirely.
const (
	// AutomationRunning is evaluating normally.
	AutomationRunning = "running"
	// AutomationPaused was paused by the user. No evaluation at all.
	AutomationPaused = "paused"
	// AutomationStopped is finished. No evaluation at all.
	AutomationStopped = "stopped"
	// AutomationSuspended was auto-halted by the Risk Engine on a drawdown
	// breach. Still evaluated, but ONLY exits are permitted (see
	// risk.Validate's suspension stage) -- the user must resume it explicitly
	// to allow new entries again. Deliberately not the same as "paused":
	// freezing a drawn-down book with its stop-losses disabled would turn a
	// risk control into a trap.
	AutomationSuspended = "suspended"
)

// IsEvaluated reports whether the engine should still tick this automation.
// Suspended automations ARE evaluated -- they need to be able to exit.
func (a Automation) IsEvaluated() bool {
	return a.Status == AutomationRunning || a.Status == AutomationSuspended
}

type Order struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID  `gorm:"type:uuid;not null" json:"user_id"`
	AutomationID *uuid.UUID `gorm:"type:uuid" json:"automation_id"`
	Mode         string     `gorm:"type:text;default:'paper';not null" json:"mode"`
	Symbol       string     `gorm:"type:text;not null" json:"symbol"`
	Side         string     `gorm:"type:text;not null" json:"side"`
	OrderType    string     `gorm:"type:text;default:'market';not null" json:"order_type"`
	// Qty is in UNITS (lots x lot size for a future). InstrumentType is
	// "equity" (default) or "futures"; LotSize is the future's board lot in
	// units (1 for equity). Both default so no existing row needs a backfill.
	Qty            float64  `gorm:"type:numeric;not null" json:"qty"`
	InstrumentType string   `gorm:"type:text;default:'equity';not null" json:"instrument_type"`
	LotSize        float64  `gorm:"type:numeric;default:1;not null" json:"lot_size"`
	LimitPrice     *float64 `gorm:"type:numeric" json:"limit_price"`
	StopPrice      *float64 `gorm:"type:numeric" json:"stop_price"`
	AlgoID         string   `gorm:"type:text" json:"algo_id"`
	Status         string   `gorm:"type:text;default:'pending';not null" json:"status"`
	Reason         string   `gorm:"type:text" json:"reason"`
	// Purpose distinguishes an order's INTENT from OrderType's mechanism --
	// "entry" (the default) for a normal order a strategy or user placed on
	// purpose; "protective_stop" for a broker-side STOPLOSS order
	// engine/live.go places automatically to guard a live position after
	// entry (see LiveRuntime.placeProtectiveStop). A protective stop never
	// gets a Trade at placement -- see reconcile.reconcileTrade -- so this
	// field is how reconcile recognizes one when it's later discovered
	// filled, and how live.go finds "the current stop for this position" to
	// cancel before a normal strategy exit.
	Purpose string `gorm:"type:text;default:'entry';not null" json:"purpose"`
	// ProtectsOrderID links a protective_stop order back to the entry order
	// whose resulting position it guards -- nil for anything that isn't a
	// protective stop.
	ProtectsOrderID *uuid.UUID `gorm:"type:uuid" json:"protects_order_id"`
	// default:'{}' matters, not just documentation: without it, Go's zero
	// value ("") gets inserted as-is, and Postgres rejects an empty string
	// as invalid JSON for a jsonb column (SQLSTATE 22P02) -- gorm only
	// skips a zero-value field on Create() when the column has a declared
	// default to fall back to. Four call sites in manual_trade.go hit
	// exactly this before the default was added here.
	RiskEval string `gorm:"type:jsonb;default:'{}'" json:"risk_eval"`
	// BrokerConnectionID is set only for orders actually routed to a real
	// broker (see api/handlers/manual_trade.go) -- nil for paper/live-sim
	// orders, which never leave this app's own simulated engine.
	BrokerConnectionID *uuid.UUID `gorm:"type:uuid" json:"broker_connection_id"`
	// BrokerOrderID is the broker's own order identifier, for reconciling
	// against its order book/execution reports later.
	BrokerOrderID string `gorm:"type:text" json:"broker_order_id"`
	// IdempotencyKey makes every order-creation path safe to retry: callers
	// (engine.go, manual_trade.go) always set this before Create(), which
	// uses INSERT ... ON CONFLICT (idempotency_key) DO NOTHING -- a retried
	// tick/request with the same key is a no-op, not a duplicate order.
	// Deliberately no `not null`/`default` here: AutoMigrate would otherwise
	// need to backfill a unique value into every pre-existing row in one
	// statement. Left nullable at the DB level (Postgres allows any number
	// of NULLs in a unique index) -- old rows stay NULL, every new row gets
	// a real key from application code.
	IdempotencyKey string `gorm:"type:text;uniqueIndex" json:"idempotency_key"`
	// ExpiresAt gives a RESTING paper order (status "pending" -- a limit or
	// stop that hasn't been triggered yet, see
	// engine.SimulationRuntime.workRestingOrders) a day-order lifetime,
	// matching how NSE treats an unfilled DAY order. Nil for anything that
	// filled or was rejected synchronously, and for real broker orders, whose
	// expiry the broker owns.
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `gorm:"default:now();not null;index:idx_order_user_created" json:"created_at"`
}

type Trade struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID  `gorm:"type:uuid;not null;index:idx_trade_user_mode_time" json:"user_id"`
	OrderID      *uuid.UUID `gorm:"type:uuid" json:"order_id"`
	AutomationID *uuid.UUID `gorm:"type:uuid;index:idx_trade_automation_time" json:"automation_id"`
	Mode         string     `gorm:"type:text;default:'paper';not null;index:idx_trade_user_mode_time" json:"mode"`
	Symbol       string     `gorm:"type:text;not null" json:"symbol"`
	Side         string     `gorm:"type:text;not null" json:"side"`
	// Qty is in UNITS (lots x lot size for a future). InstrumentType/LotSize
	// mirror Order; both default so no existing trade row needs a backfill.
	Qty            float64 `gorm:"type:numeric;not null" json:"qty"`
	InstrumentType string  `gorm:"type:text;default:'equity';not null" json:"instrument_type"`
	LotSize        float64 `gorm:"type:numeric;default:1;not null" json:"lot_size"`
	// Price is the price actually filled at. IntendedPrice is the reference
	// price the decision was made against; the two differ by slippage, which
	// is why both are stored rather than deriving one from the other later --
	// the reference price is not recoverable after the fact.
	Price         float64 `gorm:"type:numeric;not null" json:"price"`
	IntendedPrice float64 `gorm:"type:numeric;default:0;not null" json:"intended_price"`
	// PriceSource names where Price came from ("yahoo_close", "synthetic",
	// a broker fill) so a backtest or slippage study can exclude fills that
	// were never real prices to begin with.
	PriceSource string    `gorm:"type:text" json:"price_source"`
	PnL         float64   `gorm:"type:numeric;default:0;not null" json:"pnl"`
	Explanation string    `gorm:"type:jsonb;default:'{}';not null" json:"explanation"`
	ExecutedAt  time.Time `gorm:"default:now();not null;index:idx_trade_user_mode_time;index:idx_trade_automation_time" json:"executed_at"`
}

// StrategyDecision is the trade journal: one append-only row per candidate
// signal a strategy produced, recorded whether or not it became an order.
//
// The rejected and no-op rows are the point. A journal of fills alone can
// only ever explain what was traded, never what was considered and passed
// over -- which is exactly the evidence needed to tell "this strategy has no
// edge" apart from "the risk gate blocked everything it tried". Per
// CLAUDE.md's append-only rule this is never updated or deleted; a
// correction is a new row.
type StrategyDecision struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID `gorm:"type:uuid;not null;index:idx_decision_user_time" json:"user_id"`
	AutomationID uuid.UUID `gorm:"type:uuid;not null;index:idx_decision_automation_time" json:"automation_id"`
	// EngineKey identifies the strategy implementation (models.Strategy's
	// EngineKey), stored flat so a journal query doesn't need a join to
	// group by strategy.
	EngineKey string `gorm:"type:text;not null;index" json:"engine_key"`
	Mode      string `gorm:"type:text;not null" json:"mode"`
	Symbol    string `gorm:"type:text;not null;index" json:"symbol"`
	// Outcome is one of: "filled", "rejected" (risk gate said no), "noop"
	// (approved but already at target / below minimum increment).
	Outcome string `gorm:"type:text;not null;index" json:"outcome"`
	// OrderID links to the resulting order when Outcome is "filled".
	OrderID *uuid.UUID `gorm:"type:uuid" json:"order_id"`

	TargetWeight  float64 `gorm:"type:numeric;not null" json:"target_weight"`
	TriggeredRule string  `gorm:"type:text" json:"triggered_rule"`
	Reason        string  `gorm:"type:text" json:"reason"`
	// RiskReason is the risk engine's explanation when Outcome is "rejected".
	RiskReason string `gorm:"type:text" json:"risk_reason"`

	// ReferencePrice is the price the decision was evaluated against, and
	// BarTS is the timestamp of the most recent bar that fed it -- together
	// they pin the decision to a specific point in the price series, so a
	// later replay can reconstruct exactly what the strategy could see.
	ReferencePrice float64    `gorm:"type:numeric" json:"reference_price"`
	BarTS          *time.Time `json:"bar_ts"`
	// BarCount is how much history the strategy actually had. A decision made
	// on 210 bars is not comparable to one made on 400.
	BarCount int `gorm:"not null;default:0" json:"bar_count"`

	// Features carries the strategy's own numeric inputs at decision time
	// (e.g. {"momentum12_1": 18.4, "sma200": 271.3}). Populated from
	// TargetPosition.Features -- empty for strategies that don't yet report
	// them, see internal/engine/strategies.go.
	Features string `gorm:"type:jsonb;default:'{}';not null" json:"features"`
	// RegimeTag is reserved for the market-regime classifier that gates
	// strategy eligibility; always empty until that exists. Present now so
	// journal rows written before it lands are still shaped to hold it.
	RegimeTag string `gorm:"type:text" json:"regime_tag"`

	DecidedAt time.Time `gorm:"default:now();not null;index:idx_decision_user_time;index:idx_decision_automation_time" json:"decided_at"`
}

// ReconciliationRun is an append-only audit trail of comparing this app's
// local record of a broker connection's orders against what the broker
// itself reports (see internal/reconcile) -- one row per run, never
// updated, so "did we check, and what did we find" stays answerable after
// the fact even if the discrepancies it found were later fixed.
type ReconciliationRun struct {
	ID                 uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID             uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	BrokerConnectionID uuid.UUID `gorm:"type:uuid;not null;index" json:"broker_connection_id"`
	Status             string    `gorm:"type:text;not null" json:"status"` // ok|discrepancies_found|error
	OrdersChecked      int       `gorm:"not null;default:0" json:"orders_checked"`
	OrdersUpdated      int       `gorm:"not null;default:0" json:"orders_updated"`
	// Discrepancies is a jsonb array of {type, order_id, symbol, detail}
	// objects -- see internal/reconcile.discrepancy.
	Discrepancies string    `gorm:"type:jsonb;default:'[]';not null" json:"discrepancies"`
	ErrorMessage  string    `gorm:"type:text" json:"error_message"`
	RanAt         time.Time `gorm:"default:now();not null;index" json:"ran_at"`
}

// BacktestRun is one full replay of a strategy against stored real market
// history (see internal/backtest) -- append-only: a strategy's rule logic
// doesn't change between runs, but re-running periodically as more real
// history accumulates is expected, so history isn't overwritten in place.
// The aggregate numbers here are also copied onto Strategy.Stats (jsonb)
// after a successful run so the marketplace UI, which already reads
// stats.cagr/sharpe/max_dd/win_rate, picks them up with no separate query.
type BacktestRun struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	StrategyID        uuid.UUID `gorm:"type:uuid;not null;index" json:"strategy_id"`
	RequestedByUserID uuid.UUID `gorm:"type:uuid;not null" json:"requested_by_user_id"`
	// TriggeredBy: "user" | "scheduled" | "admin". RequestedByUserID is the
	// zero UUID for the latter two -- there's no real requesting user, and
	// the column stays NOT NULL without a schema change since the Go zero
	// value is a valid (all-zero), non-NULL uuid. Defaults to 'user' so
	// every row written before this field existed keeps its true meaning
	// (they were, in fact, all user-requested).
	TriggeredBy string `gorm:"type:text;default:'user';not null" json:"triggered_by"`
	// Instrument is "equity" (default; every existing run) or "futures" -- a
	// futures run is over the continuous "-FUT" universe with lot-rounded
	// quantities and is admin-triggered only (never the marketplace sweep, so
	// it never overwrites Strategy.Stats).
	Instrument     string    `gorm:"type:text;default:'equity';not null" json:"instrument"`
	Status         string    `gorm:"type:text;not null" json:"status"` // completed|failed
	BarsAvailable  int       `gorm:"not null;default:0" json:"bars_available"`
	StartDate      time.Time `json:"start_date"`
	EndDate        time.Time `json:"end_date"`
	CAGRPct        float64   `gorm:"type:numeric" json:"cagr_pct"`
	Sharpe         float64   `gorm:"type:numeric" json:"sharpe"`
	MaxDrawdownPct float64   `gorm:"type:numeric" json:"max_drawdown_pct"`
	WinRatePct     float64   `gorm:"type:numeric" json:"win_rate_pct"`
	TotalTrades    int       `gorm:"not null;default:0" json:"total_trades"`
	AvgHoldDays    float64   `gorm:"type:numeric" json:"avg_hold_days"`
	// Assumptions is a jsonb array of plain-English strings describing what
	// this run does and doesn't model (see backtest.Result.Assumptions) --
	// carried onto the row so a result viewed later still shows its own
	// caveats, not just whatever the current code comment says.
	Assumptions  string    `gorm:"type:jsonb;default:'[]';not null" json:"assumptions"`
	ErrorMessage string    `gorm:"type:text" json:"error_message"`
	CreatedAt    time.Time `gorm:"default:now();not null;index" json:"created_at"`
}

// BacktestWindowResult is one walk-forward slice of a BacktestRun -- same
// shape as the run's own aggregate fields, scoped to [WindowStart,
// WindowEnd) instead of the full period. See backtest.PeriodResult.
type BacktestWindowResult struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	BacktestRunID  uuid.UUID `gorm:"type:uuid;not null;index" json:"backtest_run_id"`
	WindowIndex    int       `gorm:"not null" json:"window_index"`
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
	CAGRPct        float64   `gorm:"type:numeric" json:"cagr_pct"`
	Sharpe         float64   `gorm:"type:numeric" json:"sharpe"`
	MaxDrawdownPct float64   `gorm:"type:numeric" json:"max_drawdown_pct"`
	WinRatePct     float64   `gorm:"type:numeric" json:"win_rate_pct"`
	TotalTrades    int       `gorm:"not null;default:0" json:"total_trades"`
	AvgHoldDays    float64   `gorm:"type:numeric" json:"avg_hold_days"`
}

// StrategyExampleTrade is one hand-picked example -- the most recent
// WINNING close, or the most recent LOSING close -- pulled from a
// strategy's own canonical backtest sweep. This is the concrete "here is
// what a real trade from this strategy looks like" evidence behind the
// admin Strategy Guide, alongside its written explainer
// (engine.StrategyExplainers).
//
// Refreshed every time backtest.RunAndPersist completes a CANONICAL
// (full-universe) run for this strategy -- the same daily scheduled sweep
// / admin "Recompute backtests" action that already refreshes
// Strategy.Stats, see backtest.updateExampleTrades. Never computed on a
// page view: handlers.BacktestHandler.ExampleTrades only ever reads these
// rows back, which is what makes that endpoint fast regardless of how
// expensive the underlying backtest is.
//
// One row per (StrategyID, Kind): "win" or "loss" -- upserted in place, not
// append-only like BacktestRun, since this is a single current example, not
// a history of every run.
type StrategyExampleTrade struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	StrategyID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_strategy_example_kind" json:"strategy_id"`
	Kind       string    `gorm:"type:text;not null;uniqueIndex:idx_strategy_example_kind" json:"kind"` // win|loss
	Symbol     string    `gorm:"type:text;not null" json:"symbol"`
	EntryDate  time.Time `gorm:"not null" json:"entry_date"`
	EntryPrice float64   `gorm:"type:numeric;not null" json:"entry_price"`
	ExitDate   time.Time `gorm:"not null" json:"exit_date"`
	ExitPrice  float64   `gorm:"type:numeric;not null" json:"exit_price"`
	Qty        float64   `gorm:"type:numeric;not null" json:"qty"`
	PnL        float64   `gorm:"type:numeric;not null" json:"pnl"`
	PnLPct     float64   `gorm:"type:numeric;not null" json:"pnl_pct"`
	HoldDays   int       `gorm:"not null" json:"hold_days"`
	ComputedAt time.Time `gorm:"not null" json:"computed_at"`
}

type Notification struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Kind   string    `gorm:"type:text;not null" json:"kind"`
	Title  string    `gorm:"type:text;not null" json:"title"`
	Body   string    `gorm:"type:text" json:"body"`
	// default:'{}' for the same reason as models.Order.RiskEval above --
	// five of six Notification-creating call sites across the backend hit
	// this before the default was added (only engine.go's, which always
	// marshals real JSON, happened to avoid it).
	Meta      string     `gorm:"type:jsonb;default:'{}'" json:"meta"`
	ReadAt    *time.Time `json:"read_at"`
	CreatedAt time.Time  `gorm:"default:now();not null" json:"created_at"`
}

// UserAlertPreference is one row per user (see internal/alerts), created
// lazily on first read/write rather than at signup -- most users never
// touch this, so there's no reason every registration should insert one.
// Applies to every Notification.Kind uniformly; no per-kind granularity
// (e.g. "email me on rejections but not fills") yet.
type UserAlertPreference struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID       uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"user_id"`
	EmailEnabled bool      `gorm:"default:false;not null" json:"email_enabled"`
	// EmailAddress overrides the account's login email when set -- blank
	// means "use User.Email".
	EmailAddress   string    `gorm:"type:text" json:"email_address"`
	WebhookEnabled bool      `gorm:"default:false;not null" json:"webhook_enabled"`
	WebhookURL     string    `gorm:"type:text" json:"webhook_url"`
	UpdatedAt      time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// ReportPreference is per-user scheduling for the trade report feature (see
// internal/report). Cadences are independent toggles, not a single choice --
// the product default is weekly + monthly both on, daily off, and a user can
// freely enable/disable any combination of the three. Last*ReportAt guards
// against sending the same period's report twice if the scheduler ticks more
// than once within it (see report.Scheduler).
type ReportPreference struct {
	UserID              uuid.UUID  `gorm:"type:uuid;primaryKey" json:"user_id"`
	DailyEnabled        bool       `gorm:"default:false;not null" json:"daily_enabled"`
	WeeklyEnabled       bool       `gorm:"default:true;not null" json:"weekly_enabled"`
	MonthlyEnabled      bool       `gorm:"default:true;not null" json:"monthly_enabled"`
	LastDailyReportAt   *time.Time `json:"last_daily_report_at"`
	LastWeeklyReportAt  *time.Time `json:"last_weekly_report_at"`
	LastMonthlyReportAt *time.Time `json:"last_monthly_report_at"`
	UpdatedAt           time.Time  `gorm:"default:now();not null" json:"updated_at"`
}

// ReportFile holds a generated report's bytes so the notification announcing
// it can link to a download rather than inlining a large attachment into
// every delivery channel. Postgres bytea rather than a filesystem path or
// object-storage bucket -- consistent with how the rest of this app persists
// everything, and reports (one user's trades over a day/week/month) are
// small enough that this carries no real cost. Not linked to a
// notification_id: DownloadReport (api/handlers/report.go) authorizes by
// UserID match instead, so a report can be fetched even if its announcing
// notification was deleted.
type ReportFile struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID      uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	Filename    string    `gorm:"type:text;not null" json:"filename"`
	ContentType string    `gorm:"type:text;not null" json:"content_type"`
	Data        []byte    `gorm:"type:bytea;not null" json:"-"`
	CreatedAt   time.Time `gorm:"default:now();not null" json:"created_at"`
}

// AuditLog is the append-only record of privileged and
// security-consequential actions CLAUDE.md requires and this codebase did
// not have: who did what, to whom, when, and from where. Every admin action
// (halting all automations, changing a strategy's SEBI status or minimum
// capital, approving or rejecting a KYC submission) and every change to a
// user's own risk limits writes one row here.
//
// Append-only in the strict sense: never updated, never deleted. A
// correction is a new row. The Before/After snapshots are stored as jsonb so
// "what did this value used to be" is answerable without replaying every
// row.
type AuditLog struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	// ActorUserID is who performed the action. Nil only for actions the
	// system takes on its own behalf (scheduled jobs).
	ActorUserID *uuid.UUID `gorm:"type:uuid;index" json:"actor_user_id"`
	ActorRole   string     `gorm:"type:text" json:"actor_role"`
	// Action is a stable dotted verb, e.g. "admin.automations.halt_all",
	// "admin.kyc.review", "risk.settings.update".
	Action string `gorm:"type:text;not null;index" json:"action"`
	// TargetType/TargetID identify what was acted on ("strategy", "profile",
	// "user"...). TargetID is a string rather than a UUID because some
	// targets are global ("all_automations").
	TargetType string `gorm:"type:text" json:"target_type"`
	TargetID   string `gorm:"type:text;index" json:"target_id"`
	Summary    string `gorm:"type:text" json:"summary"`
	Before     string `gorm:"type:jsonb;default:'{}'" json:"before"`
	After      string `gorm:"type:jsonb;default:'{}'" json:"after"`
	IPAddress  string `gorm:"type:text" json:"ip_address"`
	UserAgent  string `gorm:"type:text" json:"user_agent"`
	// No UpdatedAt, and no UPDATE/DELETE anywhere -- see CLAUDE.md's
	// immutable-table convention.
	CreatedAt time.Time `gorm:"default:now();not null;index" json:"created_at"`
}

// AgreementAcceptance is an append-only compliance record of when a user
// accepted a legal document (Terms of Service, Privacy Policy) -- the
// `customer.agreement_acceptances` table SPEC.md's own schema map (§5)
// describes but never had a real model behind it. Same immutable-record
// posture as AuditLog: no UpdatedAt, no UPDATE/DELETE anywhere. Recorded
// automatically at registration (see handlers.AuthHandler.Register) since
// the registration form's own "by creating an account you agree to..."
// copy is the acceptance event -- there's no separate checkbox to capture
// a distinct moment from.
type AgreementAcceptance struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	// UserID has no unique constraint with AgreementType -- re-accepting the
	// same agreement type (e.g. after a document version change) is a NEW
	// row, not an update to the old one, so the history of what a user
	// agreed to and when is never lost.
	UserID uuid.UUID `gorm:"type:uuid;not null;index:idx_agreement_user_type" json:"user_id"`
	// AgreementType: "terms_of_service" | "privacy_policy" -- see the
	// Agreement* constants below.
	AgreementType string `gorm:"type:text;not null;index:idx_agreement_user_type" json:"agreement_type"`
	// Version is a stable identifier for which revision of the document was
	// in effect at acceptance time -- not the document text itself, which
	// lives in docs/legal/ and is out of this app's scope to store or serve
	// as structured data. See AgreementCurrentVersion.
	Version    string    `gorm:"type:text;not null" json:"version"`
	IPAddress  string    `gorm:"type:text" json:"ip_address"`
	AcceptedAt time.Time `gorm:"default:now();not null;index" json:"accepted_at"`
}

const (
	AgreementTermsOfService = "terms_of_service"
	AgreementPrivacyPolicy  = "privacy_policy"
	// AgreementCurrentVersion is the version tag stamped on every
	// acceptance recorded today. A real version scheme (tied to actual
	// docs/legal/ revisions once those documents get a real legal review)
	// is a legal/product decision, not something to invent here -- this
	// placeholder is a plain "which month" marker so a future real version
	// number can still be cross-referenced against approximately when an
	// acceptance happened, rather than every row recorded before that
	// change having no version marker at all.
	AgreementCurrentVersion = "2026-08"
)

// Subscription is one user's Razorpay recurring-billing state -- see
// internal/billing/razorpay. One row per user (UserID unique): a fresh
// CreateSubscription call upserts this row rather than growing a new one,
// since only the CURRENT subscription state matters for gating (unlike
// AuditLog/AgreementAcceptance, this isn't a history log -- Razorpay
// itself is the system of record for what happened, this is just a local
// cache of "are they currently paying"). Status mirrors Razorpay's own
// subscription states verbatim (created, authenticated, active, halted,
// cancelled, completed) rather than being collapsed into a bool, so the
// admin panel can show the real state rather than a lossy "paid/not paid".
type Subscription struct {
	ID                     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID                 uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"user_id"`
	RazorpaySubscriptionID string    `gorm:"type:text;not null" json:"razorpay_subscription_id"`
	Status                 string    `gorm:"type:text;not null" json:"status"`
	CreatedAt              time.Time `gorm:"default:now();not null" json:"created_at"`
	UpdatedAt              time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type RiskEvent struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID        uuid.UUID  `gorm:"type:uuid;not null;index:idx_riskevent_user_created" json:"user_id"`
	AutomationID  *uuid.UUID `gorm:"type:uuid;index" json:"automation_id"`
	Kind          string     `gorm:"type:text;not null" json:"kind"`
	Severity      string     `gorm:"type:text;default:'info';not null" json:"severity"`
	Symbol        string     `gorm:"type:text" json:"symbol"`
	RuleTriggered string     `gorm:"type:text" json:"rule_triggered"`
	Threshold     *float64   `gorm:"type:numeric" json:"threshold"`
	Decision      string     `gorm:"type:text" json:"decision"`
	Reason        string     `gorm:"type:text" json:"reason"`
	Payload       string     `gorm:"type:jsonb" json:"payload"`
	CreatedAt     time.Time  `gorm:"default:now();not null;index:idx_riskevent_user_created" json:"created_at"`
}

// OpsAlert is an admin-facing operational alert requiring human attention --
// deliberately distinct from RiskEvent, which logs every single risk
// decision (thousands of routine approvals/rejections a day). An OpsAlert is
// raised only when something needs a person to look at it: a RiskEvent
// severe enough to warrant escalation (see gates.go's drawdown auto-suspend,
// the one place that currently raises severity "critical"), or a manually
// raised test alert used to verify this flow actually works end to end.
type OpsAlert struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	// Severity: info | warning | critical. Kept as free text like
	// RiskEvent.Severity rather than a native enum, per CLAUDE.md's
	// online-migration-safe convention for this kind of column.
	Severity string `gorm:"type:text;not null;default:'info'" json:"severity"`
	// Source: risk_engine | manual_test -- where this alert came from, so the
	// admin UI can label it honestly and a future source can be added without
	// changing the shape.
	Source string `gorm:"type:text;not null" json:"source"`
	Title  string `gorm:"type:text;not null" json:"title"`
	Body   string `gorm:"type:text;not null" json:"body"`
	// UserID is nil for a platform-wide alert (e.g. a manually raised test
	// alert isn't about any one customer).
	UserID      *uuid.UUID `gorm:"type:uuid;index" json:"user_id"`
	RiskEventID *uuid.UUID `gorm:"type:uuid" json:"risk_event_id"`
	CreatedAt   time.Time  `gorm:"default:now();not null;index:idx_opsalert_created" json:"created_at"`
	// Acknowledged* stay nil/empty until an admin acts (see
	// handlers.AdminHandler.AcknowledgeAlert). Mutated in place, like
	// Strategy.SEBIRegistrationStatus -- this is operational status, not a
	// financial or audit record, so CLAUDE.md's append-only rule doesn't
	// apply; the change itself is still recorded separately in the
	// immutable audit log.
	AcknowledgedBy   *uuid.UUID `gorm:"type:uuid" json:"acknowledged_by"`
	AcknowledgedAt   *time.Time `json:"acknowledged_at"`
	AcknowledgedNote string     `gorm:"type:text" json:"acknowledged_note"`
}

const (
	AlertSeverityInfo     = "info"
	AlertSeverityWarning  = "warning"
	AlertSeverityCritical = "critical"

	AlertSourceRiskEngine         = "risk_engine"
	AlertSourceManualTest         = "manual_test"
	AlertSourceBacktest           = "backtest"
	AlertSourceSupportMessage     = "support_message"
	AlertSourceSuspiciousActivity = "suspicious_activity"
	// AlertSourceEmailDelivery covers both an unconfigured email path in
	// production and a real SMTP/Brevo send failure -- see
	// handlers.sendAuthLink, the one place either of those was previously
	// only a log line: a customer stuck unable to complete email
	// verification or a password reset had no symptom anywhere an
	// operator would see it.
	AlertSourceEmailDelivery = "email_delivery"
	// AlertSourceEngineTickPanic covers a recovered panic inside either
	// tick loop (see engine.SimulationRuntime.safeTick/
	// engine.LiveRuntime.safeTick) -- previously only a zap.Error log
	// line, which meant something serious enough to crash a strategy or
	// risk evaluation mid-tick had no symptom an operator would see
	// without going looking for it in the logs.
	AlertSourceEngineTickPanic = "engine_tick_panic"
	// AlertSourceDataFeed covers checkDataGate closing during market
	// hours (see engine.checkDataGate) -- the feed FT-05 exists to guard
	// against going stale/empty long enough to matter. Previously a
	// log-only Warn/Debug line.
	AlertSourceDataFeed = "data_feed"
	// AlertSourceBrokerSession covers a live automation's broker session
	// repeatedly failing to resolve (see engine.LiveRuntime.evaluate) --
	// previously a log-only Warn line, distinct from the connection-
	// missing case (which already suspends the automation and raises a
	// customer notification, see LiveRuntime.suspend).
	AlertSourceBrokerSession = "broker_session"
	// AlertSourceReconciliationDrift mirrors reconcile.Run's existing
	// customer-facing notify.Create calls with an admin-facing one --
	// previously drift between this app's local records and the broker's
	// own was visible only to the affected customer, never to ops.
	AlertSourceReconciliationDrift = "reconciliation_drift"
)

// FeatureFlag is a named on/off switch an admin can flip without a code
// deploy -- see internal/featureflags. Introduced specifically to replace
// the pattern of a hardcoded "if role != admin" rollout gate per Phase 2
// feature (manual_trade.go/automation.go's live-trading gate predates this
// and is left as-is; every Phase 2 feature going forward uses a flag
// instead, see handlers.requirePhase2Gate). Key is the stable identifier
// code references (e.g. "phase2.custom_strategy_builder"); Enabled defaults
// false, matching CLAUDE.md's "the safe default for a not-yet-launched
// product is closed, not open" reasoning already applied to BETA_MODE.
type FeatureFlag struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Key         string     `gorm:"type:text;uniqueIndex;not null" json:"key"`
	Enabled     bool       `gorm:"not null;default:false" json:"enabled"`
	Description string     `gorm:"type:text;not null;default:''" json:"description"`
	UpdatedAt   time.Time  `gorm:"not null;default:now()" json:"updated_at"`
	UpdatedBy   *uuid.UUID `gorm:"type:uuid" json:"updated_by"`
}

// UserRestriction is an admin-imposed limit on one user's account, narrower
// than pausing their automations (see AdminHandler.HaltUserAutomations):
// each Kind maps to exactly one enforcement point, so what a restriction
// actually does is never ambiguous. Modeled as a log (ImposedAt/LiftedAt)
// rather than a boolean flag on User/Profile so a lifted restriction's
// history survives -- "was this account ever restricted, by whom, and why"
// has to stay answerable after the fact, the same reasoning behind every
// other admin action this codebase now audits.
//
// Both kinds are increase-only gates, deliberately mirroring the Risk
// Engine's own "reducing risk is never blocked" philosophy (see
// risk/pipeline.go's doc comment): ManualTradingBlocked stops NEW manual buy
// orders but not sells, and DeploymentsBlocked stops NEW automations but
// never touches ones already running. A restriction is a precaution while
// something is reviewed, not a trap that strands a user's existing
// position or automation.
type UserRestriction struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID    uuid.UUID  `gorm:"type:uuid;not null;index:idx_restriction_user_active" json:"user_id"`
	Kind      string     `gorm:"type:text;not null" json:"kind"`
	Reason    string     `gorm:"type:text;not null" json:"reason"`
	ImposedBy uuid.UUID  `gorm:"type:uuid;not null" json:"imposed_by"`
	ImposedAt time.Time  `gorm:"default:now();not null" json:"imposed_at"`
	LiftedBy  *uuid.UUID `gorm:"type:uuid" json:"lifted_by"`
	LiftedAt  *time.Time `json:"lifted_at"`
}

const (
	RestrictionManualTradingBlocked = "manual_trading_blocked"
	RestrictionDeploymentsBlocked   = "deployments_blocked"
)

type RiskSetting struct {
	UserID                        uuid.UUID `gorm:"type:uuid;primaryKey" json:"user_id"`
	RiskProfile                   string    `gorm:"type:text;default:'balanced';not null" json:"risk_profile"`
	MaxDailyLossPct               float64   `gorm:"type:numeric;default:3;not null" json:"max_daily_loss_pct"`
	MaxWeeklyLossPct              float64   `gorm:"type:numeric;default:6;not null" json:"max_weekly_loss_pct"`
	MaxMonthlyLossPct             float64   `gorm:"type:numeric;default:13.5;not null" json:"max_monthly_loss_pct"`
	MaxPositionPct                float64   `gorm:"type:numeric;default:15;not null" json:"max_position_pct"`
	MaxSectorPct                  float64   `gorm:"type:numeric;default:25;not null" json:"max_sector_pct"`
	CashReservePct                float64   `gorm:"type:numeric;default:10;not null" json:"cash_reserve_pct"`
	MaxOpenPositions              int       `gorm:"default:8;not null" json:"max_open_positions"`
	LeverageAllowed               bool      `gorm:"default:false;not null" json:"leverage_allowed"`
	RiskPerTradePct               float64   `gorm:"type:numeric;default:1;not null" json:"risk_per_trade_pct"`
	CorrelationThreshold          float64   `gorm:"type:numeric;default:0.7;not null" json:"correlation_threshold"`
	MaxCorrelatedPositions        int       `gorm:"default:3;not null" json:"max_correlated_positions"`
	AccountAutoSuspendDrawdownPct float64   `gorm:"type:numeric;default:13.5;not null" json:"account_auto_suspend_drawdown_pct"`
	KillSwitch                    bool      `gorm:"default:false;not null" json:"kill_switch"`
	// MaxPositionPctOfCapital, when > 0, additionally caps a single position
	// at this percentage of the AUTOMATION's own allocated capital, on top
	// of MaxPositionPct's existing whole-account check. 0 (the default for
	// every account and every existing row) means disabled -- opt-in only,
	// per-automation via automationRiskOverride (see profiles.go), not yet
	// exposed on the account-wide Risk Controls page. Added 2026-09-12:
	// MaxPositionPct alone is deliberately whole-account-scoped (so one
	// automation can't be sized up to 15% cross-multiplied by running the
	// same symbol in several automations at once), but that means it does
	// NOT bound any ONE automation's own worst-case position size when the
	// user's total account is larger than that automation's own capital
	// slice -- found live on Breakout Rider, where ATR-based sizing put
	// three positions at 20-22% of their automation's own capital despite
	// its risk_config saying 15%, because the check was against the whole
	// account, not that automation.
	MaxPositionPctOfCapital float64 `gorm:"type:numeric;default:0;not null" json:"max_position_pct_of_capital"`
	// LotStopLossPct, when > 0, forces an immediate exit of a SPECIFIC held
	// lot once its unrealized loss from its own average cost reaches this
	// percentage -- independent of whatever the strategy's own exit rule
	// says, and checked every tick regardless of whether the strategy even
	// mentions that symbol. 0 (default) means disabled. Opt-in,
	// per-automation only (see profiles.go) as of 2026-09-12; not yet
	// exposed as an account-wide default. See risk.ForcedLotStopLossExits.
	LotStopLossPct float64 `gorm:"type:numeric;default:0;not null" json:"lot_stop_loss_pct"`
	// LotTakeProfitPct, when > 0, forces an immediate exit of a SPECIFIC held
	// lot once its unrealized GAIN from its own average cost reaches this
	// percentage -- the profit-side mirror of LotStopLossPct above, same
	// semantics (independent of the strategy's own exit rule, checked every
	// tick, per-automation opt-in only). 0 (default) means disabled. Added
	// 2026-09-21 at the user's explicit request for a symmetric "how much
	// profit" barrier to go with the existing "how much loss" one -- until
	// now a user could cap downside per-lot but had no equivalent way to lock
	// in a gain; every position rode the strategy's own exit rule uncapped on
	// the upside. See risk.ForcedLotTakeProfitExits.
	LotTakeProfitPct float64   `gorm:"type:numeric;default:0;not null" json:"lot_take_profit_pct"`
	UpdatedAt        time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type PortfolioHistory struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID uuid.UUID `gorm:"type:uuid;not null" json:"user_id"`
	Mode   string    `gorm:"type:text;not null" json:"mode"`
	Equity float64   `gorm:"type:numeric;not null" json:"equity"`
	TS     time.Time `gorm:"default:now();not null" json:"ts"`
}

// MarketBar is a persisted OHLCV bar. Charts read from this table rather
// than calling a vendor per page load, which is what makes the "freeze
// outside market hours" behaviour fall out for free: the collector (see
// internal/marketfeed) simply stops writing at the 15:30 IST close, and
// reads keep serving the last stored bars until the next session opens.
//
// Deliberately NOT append-only, unlike the financial/audit tables CLAUDE.md
// governs: a bar for the current interval is refined by later ticks within
// that same interval (high/low/close/volume all move), so the collector
// upserts on the (symbol, interval, ts) unique index. These are market
// observations, not records of anything this platform did.
type MarketBar struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Symbol   string    `gorm:"type:text;not null;uniqueIndex:idx_bar_symbol_interval_ts" json:"symbol"`
	Interval string    `gorm:"type:text;not null;uniqueIndex:idx_bar_symbol_interval_ts" json:"interval"`
	// TS is the bar's opening timestamp, stored UTC (see CLAUDE.md's
	// timestamp convention); presentation converts to IST.
	TS     time.Time `gorm:"not null;uniqueIndex:idx_bar_symbol_interval_ts;index:idx_bar_symbol_interval_ts_desc,sort:desc" json:"ts"`
	Open   float64   `gorm:"type:numeric;not null" json:"open"`
	High   float64   `gorm:"type:numeric;not null" json:"high"`
	Low    float64   `gorm:"type:numeric;not null" json:"low"`
	Close  float64   `gorm:"type:numeric;not null" json:"close"`
	Volume int64     `gorm:"not null;default:0" json:"volume"`
	// Source names where the bar came from ("motilal_oswal", "yahoo",
	// "synthetic") so a chart can be labelled honestly and a bad vendor's
	// data can be identified and purged without touching the rest.
	Source    string    `gorm:"type:text;not null" json:"source"`
	UpdatedAt time.Time `gorm:"default:now();not null" json:"updated_at"`
}

// FutureContractBar is one daily bar for one DATED single-stock futures
// contract, straight from NSE's end-of-day F&O bhavcopy -- the raw source of
// truth that marketfeed.BuildContinuous ratio-back-adjusts into the continuous
// "<UNDERLYING>-FUT" series stored in MarketBar.
//
// Kept as its own table (not folded into MarketBar) because the continuous
// series is derived and re-derivable: a roll day re-scales every prior bar, so
// the reconstruction has to replay from un-adjusted per-contract history. It is
// also exactly what a future Stage-4 live path (which trades a specific dated
// contract, not the continuous abstraction) will read.
//
// Not append-only, same reasoning as MarketBar: a settlement/OI figure for the
// current session can be revised by a later bhavcopy correction, so the sync
// upserts on (underlying, expiry, ts). Lives on database.MarketDB alongside
// MarketBar (see MigrateMarketData).
type FutureContractBar struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	// Underlying is the NSE F&O bhavcopy symbol (TckrSymb / SYMBOL), e.g.
	// "RELIANCE" -- NOT the internal "-FUT" ticker.
	Underlying string `gorm:"type:text;not null;uniqueIndex:idx_fcb_und_exp_ts" json:"underlying"`
	// Expiry is the contract's expiry date, IST calendar day normalised to
	// midnight UTC. Part of a contract's identity: three months trade at once.
	Expiry time.Time `gorm:"not null;uniqueIndex:idx_fcb_und_exp_ts" json:"expiry"`
	// TS is the session date (bar open), stored UTC.
	TS    time.Time `gorm:"not null;uniqueIndex:idx_fcb_und_exp_ts;index:idx_fcb_ts" json:"ts"`
	Open  float64   `gorm:"type:numeric;not null" json:"open"`
	High  float64   `gorm:"type:numeric;not null" json:"high"`
	Low   float64   `gorm:"type:numeric;not null" json:"low"`
	Close float64   `gorm:"type:numeric;not null" json:"close"`
	// Settle is the exchange settlement price -- the canonical EOD mark, and
	// what the continuous series and its roll ratios are built from.
	Settle       float64   `gorm:"type:numeric;not null" json:"settle"`
	OpenInterest int64     `gorm:"not null;default:0" json:"open_interest"`
	Volume       int64     `gorm:"not null;default:0" json:"volume"`
	LotSize      int       `gorm:"not null;default:0" json:"lot_size"`
	Source       string    `gorm:"type:text;not null" json:"source"` // "nse_bhavcopy"
	UpdatedAt    time.Time `gorm:"default:now();not null" json:"updated_at"`
}

type WatchlistItem struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_user_symbol" json:"user_id"`
	Symbol    string    `gorm:"type:text;not null;uniqueIndex:idx_user_symbol" json:"symbol"`
	Notes     string    `gorm:"type:text" json:"notes"`
	CreatedAt time.Time `gorm:"default:now();not null" json:"created_at"`
}

// WaitlistSignup records interest from anyone who hit the Register/Login
// early-access gate (see config.Config.EarlyAccessMode and
// handlers.AuthHandler's earlyAccessGate) while the app is restricted to a
// single owner email plus admins. Append-only by convention -- there's no
// UpdatedAt and nothing ever updates or deletes a row -- but not a genuine
// financial/audit record in CLAUDE.md's sense, so a duplicate signup just
// overwrites LastAttemptAt via upsert rather than growing a new row per
// attempt.
type WaitlistSignup struct {
	ID    uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Email string    `gorm:"type:text;uniqueIndex;not null" json:"email"`
	// Source is "register" or "login" -- which gate they hit.
	Source        string    `gorm:"type:text;not null" json:"source"`
	AttemptCount  int       `gorm:"not null;default:1" json:"attempt_count"`
	CreatedAt     time.Time `gorm:"default:now();not null" json:"created_at"`
	LastAttemptAt time.Time `gorm:"default:now();not null" json:"last_attempt_at"`
}

// Migrate will auto migrate all tables
func Migrate(db *gorm.DB) error {
	return db.AutoMigrate(
		&User{},
		&Profile{},
		&UserRole{},
		&Strategy{},
		&SEBIRegistration{},
		&UserStrategy{},
		&BrokerConnection{},
		&BrokerCredential{},
		&Portfolio{},
		&Position{},
		&Automation{},
		&Order{},
		&Trade{},
		&Notification{},
		&RiskEvent{},
		&OpsAlert{},
		&UserRestriction{},
		&RiskSetting{},
		&PortfolioHistory{},
		&WatchlistItem{},
		&StrategyDecision{},
		&UserAlertPreference{},
		&ReportPreference{},
		&ReportFile{},
		&ReconciliationRun{},
		&BacktestRun{},
		&BacktestWindowResult{},
		&StrategyExampleTrade{},
		&AuditLog{},
		&WaitlistSignup{},
		&RateLimitBucket{},
		&RateLimitTokenBucket{},
		&FeatureFlag{},
		&StrategyRating{},
		&StrategyReport{},
		&AgreementAcceptance{},
		&Subscription{},
	)
}

// MigrateMarketData auto-migrates MarketBar only, against whatever *gorm.DB
// it's given -- separate from Migrate because MarketBar can live on a
// genuinely different Postgres instance from every other table (see
// database.MarketDB's own doc comment). Called with database.MarketDB,
// which is either that separate instance or database.DB itself (the
// fallback when no split is configured) -- either way, this is the one
// place MarketBar's schema gets created/updated.
func MigrateMarketData(db *gorm.DB) error {
	return db.AutoMigrate(&MarketBar{}, &FutureContractBar{})
}
