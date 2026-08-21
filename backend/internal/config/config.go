package config

import (
	"strings"

	"github.com/spf13/viper"
	"go.uber.org/zap"
)

type Config struct {
	Port        string `mapstructure:"PORT"`
	DatabaseURL string `mapstructure:"DATABASE_URL"`
	JWTSecret   string `mapstructure:"JWT_SECRET"`
	Environment string `mapstructure:"ENVIRONMENT"`
	// Comma-separated list of origins allowed to make cross-origin requests
	// (e.g. "https://app.flowtrade.example,http://localhost:8080").
	CORSAllowedOrigins string `mapstructure:"CORS_ALLOWED_ORIGINS"`
	// PublicAppURL is the frontend's own origin, used only to build links
	// this API emails out (email verification, password reset) -- it never
	// affects routing or CORS. Defaults to the first CORS_ALLOWED_ORIGINS
	// entry, which is the frontend origin in every setup this app actually
	// has today (customer portal and admin share one app -- see CLAUDE.md's
	// "Three-application boundary").
	PublicAppURL string `mapstructure:"PUBLIC_APP_URL"`
	// TrustedProxies is a comma-separated list of CIDRs whose
	// X-Forwarded-For headers may be believed (e.g. "10.0.0.0/8" for an ALB
	// inside a VPC). EMPTY BY DEFAULT, which means no proxy header is trusted
	// and client IPs come from the direct connection.
	//
	// This matters because gin trusts every proxy unless told otherwise, and
	// every per-IP rate limit in this API -- including the brute-force guard
	// on /auth/* -- keys on the resulting address. Leave it empty unless the
	// API genuinely sits behind a proxy you control; see
	// middleware.ApplyTrustedProxies.
	TrustedProxies string `mapstructure:"TRUSTED_PROXIES"`
	// Deprecated and unread. Live market data comes from Yahoo Finance with
	// no key at all (see internal/livemarket/yahoo.go); Twelve Data's free
	// tier excludes NSE entirely, so on it this could only ever have served
	// synthetic prices. Retained only so an existing .env carrying it doesn't
	// look like a supported setting that stopped working.
	TwelveDataAPIKey string `mapstructure:"TWELVE_DATA_API_KEY"`

	// Motilal Oswal broker integration (see internal/broker/motilaloswal and
	// docs/motilal-oswal-openapi-reference.md). Unlike an XTS-style split,
	// MO's actual OpenAPI has ONE app key/secret pair -- issued to this app
	// as a vendor, used by every user's login -- while the userid/password/
	// 2FA/TOTP secret are per-user and captured through the broker Connect
	// flow (models.BrokerCredential, encrypted with CredentialEncryptionKey
	// below), never from env vars.
	MotilalAppKey    string `mapstructure:"MOTILAL_APP_KEY"`
	MotilalAppSecret string `mapstructure:"MOTILAL_APP_SECRET"`
	// "uat" (openapi.motilaloswaluat.com) or "production"
	// (openapi.motilaloswal.com). Defaults to "uat" -- switching to
	// production trades a real account's real money and should be a
	// deliberate choice, not a default.
	MotilalEnvironment string `mapstructure:"MOTILAL_ENVIRONMENT"`
	// MOClientIP/MOClientDeviceID fill the ClientLocalIp/ClientPublicIp/
	// MacAddress headers MO's API requires on every call (see
	// motilaloswal.Client.commonHeaders). These are an audit-trail
	// identifier for the exchange's algo-order-flow rules, not a literal
	// hardware lookup -- MOClientDeviceID doesn't need to be a real NIC MAC.
	// It DOES need to be shaped like one: MO's server validates the
	// MacAddress header's FORMAT, not just that it's non-empty -- a
	// correctly-non-empty-but-wrongly-shaped value (e.g. a plain hex string
	// or a UUID, no colons) is accepted at boot here but rejected by MO's
	// real API with "MacAddress is Invalid In Header Parameter (code
	// MO2008)" (confirmed against a real hosted-login attempt on
	// 2026-07-30, logged in broker_connections.last_error -- do NOT
	// generate this with `uuidgen`, despite what an earlier version of this
	// comment said). Generate a valid one with, e.g.:
	//   python3 -c "import secrets; b=bytearray(secrets.token_bytes(6)); b[0]=(b[0]&0xFC)|0x02; print(':'.join(f'{x:02X}' for x in b))"
	// (the |0x02 sets the locally-administered bit so it can't collide with
	// a real vendor's OUI) and keep it fixed. Left unset, the adapter falls
	// back to an honest 127.0.0.1/00:00:... placeholder that's fine for UAT
	// but must never reach production silently -- see the production-only
	// startup check in LoadConfig.
	MOClientIP       string `mapstructure:"MO_CLIENT_IP"`
	MOClientDeviceID string `mapstructure:"MO_CLIENT_DEVICE_ID"`
	// MotilalProxyURL, if set, routes MO API traffic through an HTTP CONNECT
	// proxy instead of dialing openapi.motilaloswal.com directly -- see
	// motilaloswal.Config.ProxyURL's doc comment for why this exists
	// (giving a host with no static outbound IP a fixed source address for
	// MO_CLIENT_IP to actually describe correctly). Format:
	// "http://user:token@host:port". Optional -- empty means dial direct,
	// unchanged from before this existed.
	MotilalProxyURL string `mapstructure:"MOTILAL_PROXY_URL"`

	// Upstox broker integration (see internal/broker/upstox). Second real
	// adapter, added 2026-08-01 "ready but not activated" -- every field
	// below is unset in every environment today, which is exactly what keeps
	// it inert (Configured() reports false, so broker.RegisterStubs' stub
	// stays authoritative for code "upstox" until these are filled in).
	// Unlike Motilal Oswal, Upstox is OAuth2/hosted-login (Model A) only --
	// there is no direct-credentials fallback to build, so there's no
	// equivalent of MotilalAppSecret's userid/password/TOTP counterpart.
	UpstoxClientID     string `mapstructure:"UPSTOX_CLIENT_ID"`
	UpstoxClientSecret string `mapstructure:"UPSTOX_CLIENT_SECRET"`
	// UpstoxRedirectURI must exactly match what's registered in Upstox's own
	// developer dashboard (https://upstox.com/developer/apps) -- their OAuth
	// flow rejects a mismatch outright, unlike MO's fixed-at-registration
	// callback. Defaults to PublicAppURL + "/app/brokers/callback/upstox"
	// when unset (see cmd/api/main.go), which is this app's own domain --
	// Upstox's docs describe no MO-style "must be a separately-trusted host"
	// restriction, so (unlike MO) this shouldn't need a Cloudflare relay.
	// Confirm that against Upstox's actual dashboard once real credentials
	// exist; override here if it turns out to need one.
	UpstoxRedirectURI string `mapstructure:"UPSTOX_REDIRECT_URI"`
	// UpstoxProxyURL, same shape and purpose as MotilalProxyURL: a SEBI
	// circular effective 2026-04-01 extended the static-outbound-IP
	// requirement industry-wide, not just to MO, so Upstox order placement
	// almost certainly needs the same fixed-IP relay treatment. Can point at
	// the same proxy box MotilalProxyURL already uses, if that proxy
	// supports relaying to more than one upstream host -- verify rather than
	// assume.
	UpstoxProxyURL string `mapstructure:"UPSTOX_PROXY_URL"`

	// Cashfree PAN verification (see internal/kyc/cashfree). "Ready but not
	// activated," same pattern as Upstox above: unset in every environment
	// today, which keeps Configured() false and handlers.SubmitKYC's
	// existing self-attested, human-reviewed flow the only path a
	// submission goes through until a real Cashfree merchant account
	// exists. When these ARE set, verification only ever adds evidence to
	// what the admin reviewer sees (see models.Profile's PANVerification*
	// fields) -- it never auto-approves or auto-rejects an account.
	CashfreeClientID     string `mapstructure:"CASHFREE_CLIENT_ID"`
	CashfreeClientSecret string `mapstructure:"CASHFREE_CLIENT_SECRET"`
	// CashfreeEnvironment: "sandbox" | "production". Defaults to "sandbox" --
	// unlike MotilalEnvironment (where a wrong default trades a real
	// account's real money), a wrong default here can only misroute a PAN
	// lookup to the wrong Cashfree host, so this errs toward the choice that
	// can't silently touch a paying merchant account.
	CashfreeEnvironment string `mapstructure:"CASHFREE_ENVIRONMENT"`

	// Persona full identity verification (see internal/kyc/persona) --
	// government ID + selfie/liveness match, a stronger check than
	// Cashfree's PAN-only lookup above. Same "ready but not activated"
	// pattern: unset in every environment today, which keeps Configured()
	// false and the existing self-attested/human-reviewed KYC flow the only
	// path a submission goes through until a real Persona account exists.
	PersonaAPIKey            string `mapstructure:"PERSONA_API_KEY"`
	PersonaWebhookSecret     string `mapstructure:"PERSONA_WEBHOOK_SECRET"`
	PersonaInquiryTemplateID string `mapstructure:"PERSONA_INQUIRY_TEMPLATE_ID"`

	// Razorpay recurring billing (see internal/billing/razorpay) -- gates
	// continued paper-trial access once the trial caps hit
	// (internal/billing.CheckAutomationLimit/CheckTradeLimit). Same
	// "ready but not activated" pattern: unset in every environment
	// today, which keeps Configured() false and every trial-cap check a
	// no-op regardless of featureflags.FlagPaidTrial (see that flag's own
	// doc comment) until a real Razorpay account AND a Plan created by
	// hand in its dashboard both exist.
	RazorpayKeyID         string `mapstructure:"RAZORPAY_KEY_ID"`
	RazorpayKeySecret     string `mapstructure:"RAZORPAY_KEY_SECRET"`
	RazorpayWebhookSecret string `mapstructure:"RAZORPAY_WEBHOOK_SECRET"`
	RazorpayPlanID        string `mapstructure:"RAZORPAY_PLAN_ID"`

	// MarketFeedEnabled turns the background bar collector on/off (see
	// internal/marketfeed). Defaults on -- charts read from the bars it
	// stores, so with it off they only show whatever is already in the table.
	MarketFeedEnabled bool `mapstructure:"MARKET_FEED_ENABLED"`
	// MarketFeedDailyCallBudget is how many upstream market-data requests
	// one trading session may spend. The poll cadence is DERIVED from this
	// (see marketfeed.PollInterval), rather than being set directly:
	//
	//     interval = 22800s / (budget / symbolCount)
	//
	// It's configuration and not a constant because Motilal Oswal doesn't
	// publish its rate limits -- their docs say to ask
	// tradingapi@motilaloswal.com. The default below is deliberately
	// conservative for the testing phase; raise it once a real limit is
	// known. Yahoo (the current chart source) publishes no limit either.
	//
	// Retuned 2026-08-01 alongside the NIFTY 50 -> NIFTY 500 universe
	// expansion (marketdata.NSESymbols, ~10x the symbol count): the OLD
	// default (4000) divided by ~500 symbols yields under 8 cycles/session,
	// which PollInterval's ceiling clamp would have silently overridden --
	// running MORE cycles than the budget actually allows (25/session at the
	// old 900s ceiling) rather than fewer, a 3x+ real overshoot against
	// unauthenticated Yahoo Finance with no alert anywhere. 8000 keeps the
	// same "conservative, self-imposed, raise later" philosophy while
	// actually landing near the formula's own math -- see
	// MarketFeedMaxIntervalSeconds' matching change below.
	MarketFeedDailyCallBudget int `mapstructure:"MARKET_FEED_DAILY_CALL_BUDGET"`
	// Clamps on the derived interval: the floor stops a large budget from
	// becoming a hot loop, the ceiling stops a small one from leaving charts
	// looking frozen mid-session. The ceiling was raised from 900 to 1800
	// alongside the NIFTY 500 expansion above -- at ~500 symbols the natural
	// budget-derived interval is ~25 minutes, and clamping that down to 900s
	// is what caused the real-call overshoot MarketFeedDailyCallBudget's
	// comment describes.
	MarketFeedMinIntervalSeconds int `mapstructure:"MARKET_FEED_MIN_INTERVAL_SECONDS"`
	MarketFeedMaxIntervalSeconds int `mapstructure:"MARKET_FEED_MAX_INTERVAL_SECONDS"`
	// MarketFeedIntradayInterval is the bar granularity stored during the
	// session ("1min", "5min", "15min"...).
	MarketFeedIntradayInterval string `mapstructure:"MARKET_FEED_INTRADAY_INTERVAL"`

	// CredentialEncryptionKey (AES-256, base64-encoded 32 bytes) encrypts
	// per-user broker credentials at rest (see internal/crypto,
	// models.BrokerCredential). Generate with: openssl rand -base64 32.
	// Deliberately no default of any kind (dev included): a real brokerage
	// password sitting behind a well-known fallback key is a materially
	// different risk than JWT_SECRET's dev default, which only protects
	// this app's own session tokens.
	CredentialEncryptionKey string `mapstructure:"CREDENTIAL_ENCRYPTION_KEY"`

	// SMTP settings for email alerts (internal/alerts). All optional: with
	// SMTPHost unset, alerts.SendEmail no-ops rather than erroring, same
	// pattern as TwelveDataAPIKey above -- the app works with alerting off,
	// just without email delivery. Works with any standard SMTP relay
	// (Gmail app password, SendGrid/Mailtrap SMTP, etc.), PLAIN auth only.
	SMTPHost     string `mapstructure:"SMTP_HOST"`
	SMTPPort     int    `mapstructure:"SMTP_PORT"`
	SMTPUsername string `mapstructure:"SMTP_USERNAME"`
	SMTPPassword string `mapstructure:"SMTP_PASSWORD"`
	// SMTPFrom is the envelope/header From address. Defaults to SMTPUsername
	// if left blank, since most relays require the two to match anyway.
	SMTPFrom string `mapstructure:"SMTP_FROM"`

	// BrevoAPIKey, if set, sends every email over Brevo's HTTPS transactional
	// API (api.brevo.com, port 443) instead of raw SMTP -- added after
	// discovering firsthand that a real deployment host can reach Postgres
	// on 5432 fine but have port 587 to an SMTP relay hang indefinitely
	// (Render's network, Brevo relay, as of this writing -- root cause
	// unconfirmed, could be either side's anti-abuse filtering, but HTTPS
	// sidesteps the question entirely). Takes priority over SMTP_* when
	// both are set; SMTP_FROM is still used as the sender address so
	// existing deployments don't need a second "from" setting. Only Brevo
	// is implemented -- this is not a generic multi-provider abstraction.
	BrevoAPIKey string `mapstructure:"BREVO_API_KEY"`

	// StaticIPConfirmed records whether this deployment's outbound egress IP
	// has been confirmed static and allowlisted with the broker -- some
	// third-party NSE integration guides mention this as a prerequisite for
	// algorithmic trading API access (see
	// docs/motilal-oswal-openapi-reference.md's "Static IP requirement"
	// note; never confirmed against Motilal Oswal's own direct API docs).
	// This flag does not itself gate anything -- it is an operator's record
	// that the prerequisite was checked, surfaced on the admin System tab.
	// Automations DO place real broker orders now (see
	// internal/engine/live.go), so if the broker enforces an IP allowlist,
	// confirming this before deploying live is on the operator. Defaults
	// false; set explicitly once actually confirmed.
	StaticIPConfirmed bool `mapstructure:"STATIC_IP_CONFIRMED"`

	// MetricsToken gates GET /metrics: a request must carry
	// "Authorization: Bearer <MetricsToken>" or handlers.Metrics returns 404
	// (not 401/403 -- an unauthenticated prober shouldn't learn the route
	// exists). Prometheus scrape configs carry a static bearer token
	// natively (bearer_token/bearer_token_file), which is why this is a
	// standalone token rather than this app's own JWTs -- a scrape target
	// can't run an interactive login. Unset means /metrics is unreachable,
	// not open: there is no "leave it public" fallback here on purpose,
	// since the endpoint exposes order volume and DB pool occupancy.
	MetricsToken string `mapstructure:"METRICS_TOKEN"`

	// EarlyAccessMode restricts Register/Login to a single owner email plus
	// anyone already holding the "admin" role -- everyone else gets a
	// friendly "still in development" response instead of a real account or
	// session (see handlers.AuthHandler's earlyAccessGate). Their email is
	// still recorded (models.WaitlistSignup) so there's something to follow
	// up with once real signups open. Defaults off: existing tests and local
	// dev register arbitrary emails and must keep working unless this is
	// explicitly turned on for a specific deployment.
	EarlyAccessMode bool `mapstructure:"EARLY_ACCESS_MODE"`
	// EarlyAccessOwnerEmail is the one non-admin address allowed through
	// while EarlyAccessMode is on. Compared case-insensitively against the
	// same normalized form Register/Login already use (auth.NormalizeEmail).
	EarlyAccessOwnerEmail string `mapstructure:"EARLY_ACCESS_OWNER_EMAIL"`

	// BetaMode blocks every broker connection -- the two real (non-stub)
	// integrations (Motilal Oswal, Upstox) and the four simulated ones
	// (zerodha, groww, angelone, dhan) alike. See handlers.betaModeBlocked,
	// checked at the top of Connect/HostedLoginURL/CompleteHostedLogin
	// before any adapter method runs: the adapters, encryption, and every
	// other piece of the real-broker integration stay exactly as built,
	// this only stops those three handlers from calling out. A friendly
	// "beta testing, coming soon" response takes the real call's place.
	// Defaults ON -- the safe default for a not-yet-launched product is
	// closed, not open; flip to false (an env var, not a code change) once
	// beta testing ends.
	BetaMode bool `mapstructure:"BETA_MODE"`

	// BcryptCost is the work factor auth.HashPassword and MFA backup-code
	// hashing use. 12 is a real, expensive-on-purpose production cost --
	// test/testutil.RequireDB lowers this to bcrypt.MinCost for test-only
	// database connections, since a single admin-token fixture
	// (RegisterAndLogin + MFA enrollment) hashes a password AND 8 backup
	// codes at this cost, and the test suite creates many of these. Never
	// touched by anything reachable in production -- LoadConfig's own
	// default keeps it at 12 unless a test explicitly overrides it.
	BcryptCost int `mapstructure:"BCRYPT_COST"`

	// RiskUnlimitedOpenPositions makes risk.CheckExposure's max-open-positions
	// gate a no-op for every user, regardless of their risk profile or
	// individually saved RiskSetting.MaxOpenPositions value -- see that
	// function's use of this flag. Added 2026-08-12 after a live account
	// running ~25 paper automations against one shared position book (see
	// CLAUDE.md's Portfolio-is-per-user-per-mode note) found most of those
	// automations' own trade signals silently rejected by their profile's
	// MaxOpenPositions ceiling (5-25) before ever reaching execution --
	// starving real strategy evaluation of the trade volume needed to tell
	// a good strategy from a bad one. There is no purchased-plan tiering
	// system yet to gate this by by account instead, so the temporary
	// answer is "nobody is gated." Defaults ON for exactly that reason.
	// Turn this OFF (an env var, not a code change) once plan-based limits
	// ship, rather than restoring the per-profile numbers by hand --
	// DefaultRiskSetting's profile table was never touched by this and
	// still holds its original, doc-derived values throughout.
	RiskUnlimitedOpenPositions bool `mapstructure:"RISK_UNLIMITED_OPEN_POSITIONS"`
}

var AppConfig Config

// devOnlyJWTSecret is intentionally obvious and grep-able so it can never be
// mistaken for a real secret if it leaks into a log or a screenshot.
const devOnlyJWTSecret = "dev-only-insecure-jwt-secret-do-not-use-in-production"

// minJWTSecretLength guards against someone setting JWT_SECRET to a short,
// brute-forceable string in production.
const minJWTSecretLength = 32

func LoadConfig() {
	viper.SetConfigFile(".env")
	viper.AutomaticEnv()

	viper.SetDefault("PORT", "3000")
	viper.SetDefault("ENVIRONMENT", "development")
	viper.SetDefault("CORS_ALLOWED_ORIGINS", "http://localhost:8080")
	viper.SetDefault("TRUSTED_PROXIES", "")

	viper.SetDefault("MARKET_FEED_ENABLED", true)
	// 8000 calls across a 6h20m session, ~500 tracked symbols (NIFTY 500 as
	// of 2026-08-01) -- derives to roughly a 25-minute cadence per symbol.
	// See MarketFeedDailyCallBudget/MarketFeedMaxIntervalSeconds' own doc
	// comments in the Config struct above for why both moved together from
	// their NIFTY-50-era values (4000 / 900s). Conservative on purpose while
	// MO's real limit is unknown, same philosophy as before the expansion.
	viper.SetDefault("MARKET_FEED_DAILY_CALL_BUDGET", 8000)
	viper.SetDefault("MARKET_FEED_MIN_INTERVAL_SECONDS", 30)
	viper.SetDefault("MARKET_FEED_MAX_INTERVAL_SECONDS", 1800)
	viper.SetDefault("MARKET_FEED_INTRADAY_INTERVAL", "5min")
	viper.SetDefault("STATIC_IP_CONFIRMED", false)
	viper.SetDefault("SMTP_PORT", 587)
	viper.SetDefault("EARLY_ACCESS_MODE", false)
	viper.SetDefault("BETA_MODE", true)
	viper.SetDefault("RISK_UNLIMITED_OPEN_POSITIONS", true)
	viper.SetDefault("BCRYPT_COST", 12)

	// Every key below has no meaningful default, so unlike the SetDefault
	// keys above, AutomaticEnv alone won't make Unmarshal see them -- viper
	// only unmarshals keys it already knows about (from a default, a config
	// file entry, or an explicit bind). Without this, a real env var goes
	// unnoticed and the corresponding AppConfig field comes back empty --
	// invisibly, since nothing here errors, it just silently doesn't take
	// effect. This is exactly the deployment style .env.example itself
	// documents as the production path ("set these as real environment
	// variables ... don't ship a .env file"), so it has to work with no
	// .env file present at all, not just alongside one.
	//
	// A regression here was caught by test/unit/config_test.go's
	// MO_CLIENT_IP scenario running with no .env file: MOTILAL_APP_KEY was
	// silently read as empty even though the env var was set, which masked
	// the production client-identity check below entirely.
	for _, key := range []string{
		"JWT_SECRET", "DATABASE_URL",
		"TWELVE_DATA_API_KEY",
		"MOTILAL_APP_KEY", "MOTILAL_APP_SECRET", "MOTILAL_ENVIRONMENT",
		"MO_CLIENT_IP", "MO_CLIENT_DEVICE_ID", "MOTILAL_PROXY_URL",
		"UPSTOX_CLIENT_ID", "UPSTOX_CLIENT_SECRET", "UPSTOX_REDIRECT_URI", "UPSTOX_PROXY_URL",
		"CASHFREE_CLIENT_ID", "CASHFREE_CLIENT_SECRET", "CASHFREE_ENVIRONMENT",
		"CREDENTIAL_ENCRYPTION_KEY",
		"SMTP_HOST", "SMTP_USERNAME", "SMTP_PASSWORD", "SMTP_FROM",
		"PUBLIC_APP_URL",
		"EARLY_ACCESS_OWNER_EMAIL",
		"BREVO_API_KEY",
		// Missing from this list, METRICS_TOKEN unmarshals as "" whenever no
		// .env file is present (the production/distroless case) even with the
		// real env var set -- viper's Unmarshal only sees keys it already
		// knows about via SetDefault/config-file/BindEnv, and AutomaticEnv()
		// alone doesn't register one. handlers.Metrics then takes its "no
		// token configured" branch and 404s every request, including one
		// carrying the correct token. Confirmed against viper directly with
		// no .env present and the env var set.
		"METRICS_TOKEN",
	} {
		_ = viper.BindEnv(key)
	}

	if err := viper.ReadInConfig(); err != nil {
		zap.L().Warn("No .env file found, relying on environment variables")
	}

	if err := viper.Unmarshal(&AppConfig); err != nil {
		zap.L().Fatal("Failed to unmarshal config", zap.Error(err))
	}

	isProd := strings.EqualFold(AppConfig.Environment, "production")

	if AppConfig.JWTSecret == "" {
		if isProd {
			zap.L().Fatal("JWT_SECRET is not set. Refusing to start in production with no secret " +
				"(a missing secret must never silently fall back to a well-known default).")
		}
		zap.L().Warn("JWT_SECRET is not set -- using an insecure development-only default. " +
			"Set JWT_SECRET in .env before deploying anywhere reachable by anyone else.")
		AppConfig.JWTSecret = devOnlyJWTSecret
	} else if isProd && len(AppConfig.JWTSecret) < minJWTSecretLength {
		zap.L().Fatal("JWT_SECRET is too short for production use",
			zap.Int("length", len(AppConfig.JWTSecret)),
			zap.Int("minimum_required", minJWTSecretLength))
	}

	if AppConfig.MotilalEnvironment == "" {
		AppConfig.MotilalEnvironment = "uat"
	}
	if AppConfig.MotilalAppKey != "" && AppConfig.CredentialEncryptionKey == "" {
		zap.L().Warn("MOTILAL_APP_KEY is set but CREDENTIAL_ENCRYPTION_KEY is not -- " +
			"users won't be able to connect a Motilal Oswal account until it's set (see internal/crypto).")
	}

	// A production MO integration must carry real client-identity headers,
	// not the 127.0.0.1/00:00:... placeholder every request would otherwise
	// silently send to the exchange (see motilaloswal.Client.commonHeaders).
	// UAT gets only a warning: the sandbox tolerates the placeholder, and
	// that's exactly the environment for setting these up before the
	// switch to production ever happens.
	motilalInProd := AppConfig.MotilalAppKey != "" && strings.EqualFold(AppConfig.MotilalEnvironment, "production")
	if motilalInProd && (AppConfig.MOClientIP == "" || AppConfig.MOClientDeviceID == "") {
		zap.L().Fatal("MOTILAL_ENVIRONMENT is production but MO_CLIENT_IP/MO_CLIENT_DEVICE_ID are not set. " +
			"Refusing to start rather than send a fake client identity to a real-money exchange connection " +
			"(see internal/config/config.go's doc comment on MOClientIP).")
	}
	if AppConfig.MotilalAppKey != "" && !motilalInProd && (AppConfig.MOClientIP == "" || AppConfig.MOClientDeviceID == "") {
		zap.L().Warn("MO_CLIENT_IP/MO_CLIENT_DEVICE_ID are not set -- Motilal Oswal requests carry a " +
			"placeholder client identity (127.0.0.1 / 00:00:...). Fine for UAT, but this must be set " +
			"before MOTILAL_ENVIRONMENT switches to production.")
	}

	if AppConfig.UpstoxClientID != "" {
		if AppConfig.CredentialEncryptionKey == "" {
			zap.L().Warn("UPSTOX_CLIENT_ID is set but CREDENTIAL_ENCRYPTION_KEY is not -- " +
				"users won't be able to connect an Upstox account until it's set (see internal/crypto).")
		}
		if AppConfig.UpstoxClientSecret == "" {
			zap.L().Warn("UPSTOX_CLIENT_ID is set but UPSTOX_CLIENT_SECRET is not -- " +
				"the OAuth token exchange will fail on every login attempt until both are set together.")
		}
		// Warn rather than refuse to boot (unlike the MO production check
		// above): the static-IP mandate is a 2026-04-01 industry-wide SEBI
		// circular, not something confirmed against Upstox's own enforcement
		// yet the way MO's MacAddress validation was confirmed against a real
		// call -- see UpstoxProxyURL's doc comment. Escalate this to a Fatal
		// once that's verified against a real Upstox order attempt.
		if isProd && AppConfig.UpstoxProxyURL == "" {
			zap.L().Warn("UPSTOX_CLIENT_ID is set in production with no UPSTOX_PROXY_URL -- order " +
				"placement likely needs a static outbound IP under SEBI's 2026-04-01 circular, the same " +
				"requirement Motilal Oswal already has (see MotilalProxyURL). Confirm against Upstox's own " +
				"docs/support before relying on this in production.")
		}
	}

	if AppConfig.CashfreeEnvironment == "" {
		AppConfig.CashfreeEnvironment = "sandbox"
	}
	if AppConfig.CashfreeClientID != "" && AppConfig.CashfreeClientSecret == "" {
		zap.L().Warn("CASHFREE_CLIENT_ID is set but CASHFREE_CLIENT_SECRET is not -- every PAN " +
			"verification call will fail authentication until both are set together.")
	}
	if AppConfig.PersonaAPIKey != "" && AppConfig.PersonaInquiryTemplateID == "" {
		zap.L().Warn("PERSONA_API_KEY is set but PERSONA_INQUIRY_TEMPLATE_ID is not -- every " +
			"inquiry-creation call will fail until both are set together.")
	}
	if AppConfig.PersonaAPIKey != "" && AppConfig.PersonaWebhookSecret == "" {
		zap.L().Warn("PERSONA_API_KEY is set but PERSONA_WEBHOOK_SECRET is not -- inquiry " +
			"results from Persona will never be recorded, since every webhook call will fail " +
			"signature verification and be rejected.")
	}
	if AppConfig.RazorpayKeyID != "" && (AppConfig.RazorpayKeySecret == "" || AppConfig.RazorpayPlanID == "") {
		zap.L().Warn("RAZORPAY_KEY_ID is set but RAZORPAY_KEY_SECRET/RAZORPAY_PLAN_ID are not -- " +
			"every subscription-creation call will fail until all three are set together.")
	}
	if AppConfig.RazorpayKeyID != "" && AppConfig.RazorpayWebhookSecret == "" {
		zap.L().Warn("RAZORPAY_KEY_ID is set but RAZORPAY_WEBHOOK_SECRET is not -- subscription " +
			"status changes from Razorpay will never be recorded, since every webhook call will " +
			"fail signature verification and be rejected.")
	}

	if AppConfig.PublicAppURL == "" {
		first, _, _ := strings.Cut(AppConfig.CORSAllowedOrigins, ",")
		AppConfig.PublicAppURL = strings.TrimSpace(first)
	}
	AppConfig.PublicAppURL = strings.TrimRight(AppConfig.PublicAppURL, "/")

	if AppConfig.SMTPFrom == "" {
		AppConfig.SMTPFrom = AppConfig.SMTPUsername
	}
	if AppConfig.SMTPHost == "" {
		zap.L().Info("SMTP_HOST is not set -- email alerts are disabled (in-app notifications and webhook alerts still work).")
	}

	if AppConfig.DatabaseURL == "" {
		if isProd {
			zap.L().Fatal("DATABASE_URL is not set. Refusing to start in production with no database configured.")
		}
		zap.L().Warn("DATABASE_URL is not set -- using the default local docker-compose Postgres. " +
			"Set DATABASE_URL in .env to point at a different database.")
		AppConfig.DatabaseURL = "postgres://flowtrade:flowtrade_dev_only@postgres:5432/flowtrade?sslmode=disable"
	}

	if AppConfig.BetaMode {
		zap.L().Info("BETA_MODE is on -- every broker connect/hosted-login call is blocked " +
			"(see handlers.betaModeBlocked)")
	}

	if AppConfig.RiskUnlimitedOpenPositions {
		zap.L().Info("RISK_UNLIMITED_OPEN_POSITIONS is on -- risk.CheckExposure's max-open-positions " +
			"gate is a no-op for every user regardless of risk profile")
	}

	AppConfig.EarlyAccessOwnerEmail = strings.ToLower(strings.TrimSpace(AppConfig.EarlyAccessOwnerEmail))
	if AppConfig.EarlyAccessMode {
		if AppConfig.EarlyAccessOwnerEmail == "" {
			zap.L().Warn("EARLY_ACCESS_MODE is on but EARLY_ACCESS_OWNER_EMAIL is not set -- " +
				"only accounts already holding the admin role will be able to log in.")
		} else {
			zap.L().Info("EARLY_ACCESS_MODE is on -- Register/Login are restricted to the owner email and admins",
				zap.String("owner_email", AppConfig.EarlyAccessOwnerEmail))
		}
	}
}
