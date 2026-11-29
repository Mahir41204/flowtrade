package config

import (
	"reflect"
	"strings"

	"github.com/spf13/viper"
	"go.uber.org/zap"
)

type Config struct {
	Port        string `mapstructure:"PORT"`
	DatabaseURL string `mapstructure:"DATABASE_URL"`
	// MarketDataDatabaseURL, when set, points market_bars (see
	// database.ConnectMarketData) at a SEPARATE Postgres instance from
	// every other table. Added 2026-08-26 after the main database's
	// market_bars table alone grew to 1.26GB and got the whole Supabase
	// project's org quota-restricted (see git history around that date) --
	// splitting the one table that actually needs deep historical volume
	// onto its own project means it can grow against its own quota without
	// ever taking the rest of the app (users, orders, trades, audit trail)
	// down with it again. Empty (the default, and every local-dev/test
	// environment) falls back to the main DatabaseURL -- see
	// ConnectMarketData's own doc comment.
	MarketDataDatabaseURL string `mapstructure:"MARKET_DATA_DATABASE_URL"`
	JWTSecret             string `mapstructure:"JWT_SECRET"`
	Environment           string `mapstructure:"ENVIRONMENT"`
	// Role selects which parts of cmd/api/main.go this process runs:
	// "monolith" (default -- everything, the only mode this app has ever
	// run in) starts the HTTP server AND every background engine/scheduler
	// in one process, exactly as before this field existed. "api" starts
	// only the HTTP server, no background work. "worker" starts every
	// background engine/scheduler and no HTTP server. Splitting is opt-in:
	// deploying two Render services (one per role) lets HTTP throughput and
	// background-job capacity scale independently, but running exactly one
	// replica of each is still required -- see cmd/api/main.go's own doc
	// comment on the split for which schedulers still assume a single
	// writer (only the two engine ticks hold a singleton.TryAcquire lock;
	// reconcile/report/backtest/surveillance do not).
	Role string `mapstructure:"ROLE"`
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
	// UpstoxEnvironment defaults to production OAuth. Sandbox mode is for
	// isolated manual verification only and is rejected in production.
	UpstoxEnvironment        string `mapstructure:"UPSTOX_ENVIRONMENT"`
	UpstoxSandboxAccessToken string `mapstructure:"UPSTOX_SANDBOX_ACCESS_TOKEN"`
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
	//
	// Retuned AGAIN 2026-08-23 for the beyond-NIFTY-500 expansion (~2530
	// collector symbols now, ~5x this value's own 502-symbol baseline):
	// following the SAME "raise the budget less than the symbol count grew,
	// let per-symbol cadence lengthen" pattern as the 2026-08-01 change above
	// (that one raised the budget only 2x for a 10x symbol jump) rather than
	// scaling it proportionally, which would mean ~40000 unauthenticated
	// calls/session against Yahoo -- a real risk of the app's own IP getting
	// rate-limited or blocked outright, which would break data collection
	// for EVERY symbol, not just the newly added ones. 16000 keeps that risk
	// bounded while still refreshing the whole universe roughly hourly
	// instead of the ~25-minute cadence smaller universes got -- see
	// MarketFeedMaxIntervalSeconds' matching change for why the ceiling had
	// to move too, and marketfeed.Collector's own collectorConcurrency for
	// the OTHER half of this fix (raising the budget alone doesn't help if a
	// single cycle still can't finish a pass over 2500+ symbols before its
	// own timeout).
	//
	// Retuned AGAIN 2026-08-23->2026-08-31: the ~hourly cadence the 16000
	// change above landed on turned out to be a real regression, not an
	// acceptable tradeoff -- every prior expansion had silently degraded
	// cadence (5min at NIFTY 50, ~25min at NIFTY 500, ~60min at the current
	// ~2530-symbol universe) and nobody had gone back to re-tune it, which
	// starves the engine's 45-minute bar-freshness gate for large swaths of
	// the trading day. 200000 restores a ~5-minute cadence at the current
	// symbol count -- see marketfeed.Collector's dailyRefreshInterval, which
	// decoupled that same day: the daily bar fetch used to run every
	// intraday cycle too (2 real Yahoo calls/symbol/cycle even though this
	// budget's formula only ever modeled 1), so on its own this raise would
	// have doubled real call volume against the formula's expectation. With
	// daily bars pulled out to their own hourly top-up, this budget now
	// covers ONLY the intraday call per symbol per cycle, matching the
	// formula again. 200000 calls over a 6h20m session against unauthenticated
	// Yahoo is still self-imposed conservatism, not a known Yahoo limit --
	// same "raise it when a real limit is known" philosophy as every prior
	// retuning, just recalibrated to what "near-real-time" actually requires
	// at this universe size instead of drifting further from it unnoticed.
	MarketFeedDailyCallBudget int `mapstructure:"MARKET_FEED_DAILY_CALL_BUDGET"`
	// Clamps on the derived interval: the floor stops a large budget from
	// becoming a hot loop, the ceiling stops a small one from leaving charts
	// looking frozen mid-session. The ceiling was raised from 900 to 1800
	// alongside the NIFTY 500 expansion above -- at ~500 symbols the natural
	// budget-derived interval is ~25 minutes, and clamping that down to 900s
	// is what caused the real-call overshoot MarketFeedDailyCallBudget's
	// comment describes.
	//
	// Raised AGAIN 2026-08-23 to 4200 (70 min) alongside that same day's
	// budget change: at ~2530 symbols and a 16000 budget, the formula derives
	// ~3800s (~63 min) per cycle, and leaving the ceiling at 1800 would clamp
	// that back down -- silently forcing ~2.3x more cycles, and therefore
	// ~2.3x more real Yahoo calls, than MarketFeedDailyCallBudget was just
	// raised to allow. Exactly the same clamp-causes-overshoot failure mode
	// as the 2026-08-01 change's own doc comment describes, just triggered by
	// this expansion instead.
	//
	// Left at 4200 in the 2026-08-31 retune (see MarketFeedDailyCallBudget's
	// matching comment): the new 200000 budget derives to ~288s at ~2530
	// symbols, well under this ceiling, so it never clamps in normal
	// operation. Deliberately NOT tightened to track the new target cadence
	// -- it exists purely as a "don't leave charts frozen if the budget is
	// ever misconfigured too low" backstop, not as the thing that sets
	// steady-state cadence.
	MarketFeedMinIntervalSeconds int `mapstructure:"MARKET_FEED_MIN_INTERVAL_SECONDS"`
	MarketFeedMaxIntervalSeconds int `mapstructure:"MARKET_FEED_MAX_INTERVAL_SECONDS"`
	// MarketFeedIntradayInterval is the bar granularity stored during the
	// session ("1min", "5min", "15min"...).
	MarketFeedIntradayInterval string `mapstructure:"MARKET_FEED_INTRADAY_INTERVAL"`

	// FuturesDataEnabled turns the NSE F&O bhavcopy scheduler on (see
	// internal/marketfeed.FuturesScheduler). Default OFF -- single-stock
	// futures are an admin-gated, opt-in capability; nothing reads the
	// continuous "-FUT" series until an operator both runs `cmd/futsync -full`
	// once and sets this on a worker/monolith replica. No API key: the
	// bhavcopy is a plain HTTPS download (contrast TwelveDataAPIKey above). A
	// later intraday futures feed WOULD need a key and would break that
	// convention deliberately -- not in scope here.
	FuturesDataEnabled bool `mapstructure:"FUTURES_DATA_ENABLED"`
	// FuturesBackfillYears is how far back `cmd/futsync -full` seeds the raw
	// dated-contract history. Matches the equity deep-backfill depth.
	FuturesBackfillYears int `mapstructure:"FUTURES_BACKFILL_YEARS"`
	// FuturesRollOffsetDays is how many trading sessions before the near
	// month's last session the continuous series rolls into the next month
	// (see marketfeed.BuildContinuous). Backtest results are sensitive to
	// this -- worth a sweep before trusting a number other than the default.
	FuturesRollOffsetDays int `mapstructure:"FUTURES_ROLL_OFFSET_DAYS"`
	// FuturesMinCapital is the capital floor for a futures backtest or paper
	// deployment: a single stock-futures lot is often Rs.3-20 lakh, so a
	// strategy's ordinary MinCapital can't buy even one contract.
	FuturesMinCapital float64 `mapstructure:"FUTURES_MIN_CAPITAL"`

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
	// BrevoAPIURL overrides the transactional-email endpoint sendViaBrevoAPI
	// posts to. Defaults to https://api.brevo.com/v3/smtp/email; set it only
	// to point at Brevo's regional endpoint or an interposed relay. Tests set
	// it to an httptest.Server.
	BrevoAPIURL string `mapstructure:"BREVO_API_URL"`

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

	// DBMaxOpenConns/DBMaxIdleConns are a PER-REPLICA budget, not a
	// whole-deployment one -- see database.Connect's own doc comment for
	// the full story (production runs against Supabase's Supavisor pooler
	// in session mode, whose pool_size on this project is a hard ceiling
	// of 15 connections shared across EVERY replica plus anything else
	// touching the same project). These used to be hardcoded constants,
	// which meant "run more than one replica" required a code change and a
	// redeploy just to shrink this number to fit -- now it's an env var an
	// operator sets alongside the decision to scale out, computed as
	// dbPoolCeiling / replica count (with headroom held back for
	// out-of-band access like the Supabase SQL editor). Defaults (12/8)
	// match this app's historical single-replica values, so an existing
	// single-replica deployment's behavior is unchanged unless this is
	// explicitly set.
	DBMaxOpenConns int `mapstructure:"DB_MAX_OPEN_CONNS"`
	DBMaxIdleConns int `mapstructure:"DB_MAX_IDLE_CONNS"`
}

var AppConfig Config

// configEnvKeys returns every mapstructure tag on Config, in field order --
// the full list of env var names LoadConfig can populate. Shared by
// bindAllConfigEnvVars (which needs the list to bind) and this package's
// own tests (which need it to assert nothing was missed) so the two can
// never drift apart from each other the way the old hand-written BindEnv
// list drifted from the struct.
func configEnvKeys() []string {
	t := reflect.TypeOf(Config{})
	keys := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		if tag := t.Field(i).Tag.Get("mapstructure"); tag != "" {
			keys = append(keys, tag)
		}
	}
	return keys
}

// bindAllConfigEnvVars registers every Config field as an env var viper
// will read. See LoadConfig's call site for why this replaced a
// hand-maintained list of key name strings: reflection over the struct
// itself cannot fall a field behind the way a parallel list can.
//
// Binding a key that also carries a viper.SetDefault (below, in LoadConfig)
// is harmless -- BindEnv only registers where a value MAY come from, it
// doesn't override anything already set, so this loop and the SetDefault
// calls don't conflict for a key present in both.
func bindAllConfigEnvVars() {
	for _, key := range configEnvKeys() {
		_ = viper.BindEnv(key)
	}
}

// devOnlyJWTSecret is intentionally obvious and grep-able so it can never be
// mistaken for a real secret if it leaks into a log or a screenshot.
const devOnlyJWTSecret = "dev-only-insecure-jwt-secret-do-not-use-in-production"

// minJWTSecretLength guards against someone setting JWT_SECRET to a short,
// brute-forceable string in production.
const minJWTSecretLength = 32

// supabaseSessionPoolCeiling documents the actual hard limit
// DBMaxOpenConns is a share of: Supabase's Supavisor pooler, in session
// mode, on this project's plan, allows 15 total connections across every
// consumer -- see database.Connect's own doc comment for the 2026-08-11
// outage that established this number. This is a documentation constant
// for the boot-time sanity check below, not itself a limit this process
// enforces beyond a warning -- the actual enforcement is Supabase refusing
// the connection.
const supabaseSessionPoolCeiling = 15

func LoadConfig() {
	viper.SetConfigFile(".env")
	viper.AutomaticEnv()

	viper.SetDefault("PORT", "3000")
	viper.SetDefault("ENVIRONMENT", "development")
	viper.SetDefault("ROLE", "monolith")
	viper.SetDefault("CORS_ALLOWED_ORIGINS", "http://localhost:8080")
	viper.SetDefault("TRUSTED_PROXIES", "")

	viper.SetDefault("MARKET_FEED_ENABLED", true)
	// 200000 calls across a 6h20m session, ~2530 tracked symbols -- derives to
	// a ~5-minute intraday cadence per symbol (restored 2026-08-31 after the
	// prior 16000 default had silently drifted cadence out to ~hourly; see
	// MarketFeedDailyCallBudget's own doc comment in the Config struct above
	// for the full history and why this is safe against the same real-call
	// overshoot risk the smaller values were guarding against: the daily bar
	// fetch decoupled to its own hourly cadence the same day, so this budget
	// now covers only the intraday call/symbol/cycle it was always modeled
	// on).
	viper.SetDefault("MARKET_FEED_DAILY_CALL_BUDGET", 200000)
	viper.SetDefault("MARKET_FEED_MIN_INTERVAL_SECONDS", 30)
	viper.SetDefault("MARKET_FEED_MAX_INTERVAL_SECONDS", 4200)
	viper.SetDefault("MARKET_FEED_INTRADAY_INTERVAL", "5min")
	viper.SetDefault("FUTURES_DATA_ENABLED", false)
	viper.SetDefault("FUTURES_BACKFILL_YEARS", 10)
	viper.SetDefault("FUTURES_ROLL_OFFSET_DAYS", 1)
	viper.SetDefault("FUTURES_MIN_CAPITAL", 300000)
	viper.SetDefault("STATIC_IP_CONFIRMED", false)
	viper.SetDefault("SMTP_PORT", 587)
	viper.SetDefault("EARLY_ACCESS_MODE", false)
	viper.SetDefault("BETA_MODE", true)
	viper.SetDefault("RISK_UNLIMITED_OPEN_POSITIONS", true)
	viper.SetDefault("BCRYPT_COST", 12)
	viper.SetDefault("DB_MAX_OPEN_CONNS", 12)
	viper.SetDefault("DB_MAX_IDLE_CONNS", 8)

	// Every Config field needs an explicit viper.BindEnv, or AutomaticEnv()
	// alone won't make Unmarshal see it -- viper only unmarshals keys it
	// already knows about (from a default, a config file entry, or an
	// explicit bind). Without this, a real env var goes unnoticed and the
	// corresponding AppConfig field comes back empty -- invisibly, since
	// nothing here errors, it just silently doesn't take effect. This is
	// exactly the deployment style .env.example itself documents as the
	// production path ("set these as real environment variables ... don't
	// ship a .env file"), so it has to work with no .env file present at
	// all, not just alongside one.
	//
	// bindAllConfigEnvVars (below) used to be a hand-maintained list of key
	// name strings here, kept in sync with the struct by hand. It wasn't:
	// METRICS_TOKEN was added to the struct without ever being added to the
	// list (caught by test/unit/config_test.go's MO_CLIENT_IP scenario, see
	// that comment's history), and later PERSONA_API_KEY/
	// PERSONA_WEBHOOK_SECRET/PERSONA_INQUIRY_TEMPLATE_ID and all four
	// RAZORPAY_* keys were added to the struct and never added here either
	// -- confirmed by building and running this exact Unmarshal against the
	// module with no .env file present: METRICS_TOKEN (on the old list)
	// came back correctly set, PERSONA_API_KEY and RAZORPAY_KEY_ID (not on
	// it) both came back "". That left Persona/Razorpay permanently
	// unConfigured() in every production deployment with no error anywhere.
	// A hand-maintained list can only ever be a step behind the struct it's
	// supposed to mirror; reflection over the struct itself cannot drift.
	bindAllConfigEnvVars()

	if err := viper.ReadInConfig(); err != nil {
		zap.L().Warn("No .env file found, relying on environment variables")
	}

	if err := viper.Unmarshal(&AppConfig); err != nil {
		zap.L().Fatal("Failed to unmarshal config", zap.Error(err))
	}

	isProd := strings.EqualFold(strings.TrimSpace(AppConfig.Environment), "production")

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
	if AppConfig.UpstoxEnvironment == "" {
		AppConfig.UpstoxEnvironment = "production"
	}
	AppConfig.UpstoxEnvironment = strings.ToLower(strings.TrimSpace(AppConfig.UpstoxEnvironment))
	if !strings.EqualFold(AppConfig.UpstoxEnvironment, "production") && !strings.EqualFold(AppConfig.UpstoxEnvironment, "sandbox") {
		zap.L().Fatal("UPSTOX_ENVIRONMENT must be either production or sandbox")
	}
	if strings.EqualFold(AppConfig.UpstoxEnvironment, "sandbox") {
		if isProd {
			zap.L().Fatal("UPSTOX_ENVIRONMENT=sandbox is only allowed when ENVIRONMENT is not production")
		}
		if AppConfig.UpstoxSandboxAccessToken == "" {
			zap.L().Fatal("UPSTOX_ENVIRONMENT=sandbox requires UPSTOX_SANDBOX_ACCESS_TOKEN")
		}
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
	if AppConfig.BrevoAPIURL == "" {
		AppConfig.BrevoAPIURL = "https://api.brevo.com/v3/smtp/email"
	}
	if AppConfig.SMTPHost == "" && AppConfig.BrevoAPIKey == "" {
		zap.L().Info("neither SMTP_HOST nor BREVO_API_KEY is set -- email delivery is disabled " +
			"(verification, password-reset, and report emails will no-op; in-app notifications and webhooks still work).")
	} else if AppConfig.BrevoAPIKey != "" && AppConfig.SMTPFrom == "" {
		zap.L().Warn("BREVO_API_KEY is set but SMTP_FROM is empty -- Brevo rejects every send from an " +
			"unset or unverified sender address, so no email will actually be delivered until SMTP_FROM is a verified Brevo sender.")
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

	// A single replica claiming the WHOLE shared pool ceiling on its own
	// leaves nothing for the Supabase SQL editor, a one-off admin script,
	// or a second replica -- Fatal rather than Warn, since this repeats
	// the exact continuous-failure shape the 2026-08-11 incident already
	// caused once (see database.Connect's doc comment), just moved earlier
	// to boot time instead of surfacing as a wall of "max clients reached"
	// errors under load. Production-only: supabaseSessionPoolCeiling
	// documents THIS project's Supabase plan specifically, and doesn't
	// apply to a local/dev Postgres with its own, unrelated connection
	// limit (or none at all).
	if isProd && AppConfig.DBMaxOpenConns > supabaseSessionPoolCeiling {
		zap.L().Fatal("DB_MAX_OPEN_CONNS exceeds the entire shared connection pool ceiling for one replica alone",
			zap.Int("db_max_open_conns", AppConfig.DBMaxOpenConns),
			zap.Int("pool_ceiling", supabaseSessionPoolCeiling))
	}
	// Purely a reminder, not a violation: this process has no way to know
	// how many OTHER replicas are also about to claim DBMaxOpenConns each
	// -- see DBMaxOpenConns' own doc comment on why this is a PER-REPLICA
	// number the operator must divide by hand when scaling out.
	if AppConfig.DBMaxOpenConns != 12 || AppConfig.DBMaxIdleConns != 8 {
		zap.L().Info("DB_MAX_OPEN_CONNS/DB_MAX_IDLE_CONNS overridden from their single-replica defaults -- "+
			"remember this is a PER-REPLICA budget against a shared ceiling of a few connections",
			zap.Int("db_max_open_conns", AppConfig.DBMaxOpenConns),
			zap.Int("db_max_idle_conns", AppConfig.DBMaxIdleConns),
			zap.Int("pool_ceiling", supabaseSessionPoolCeiling))
	}
}
