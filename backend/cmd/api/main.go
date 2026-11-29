package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"flowtrade/internal/api"
	"flowtrade/internal/api/middleware"
	"flowtrade/internal/backtest"
	"flowtrade/internal/billing/razorpay"
	"flowtrade/internal/broker"
	"flowtrade/internal/broker/motilaloswal"
	"flowtrade/internal/broker/upstox"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/kyc/cashfree"
	"flowtrade/internal/kyc/persona"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"flowtrade/internal/ratelimit"
	"flowtrade/internal/reconcile"
	"flowtrade/internal/report"
	"flowtrade/internal/risk"
	"flowtrade/internal/surveillance"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func main() {
	// 1. Initialize Logger
	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)
	defer logger.Sync()

	// 2. Load Configuration
	config.LoadConfig()

	// Role selects which parts of this file actually run -- see
	// config.Config.Role's own doc comment. "monolith" (unset ROLE) runs
	// everything below exactly as this process always has; "api"/"worker"
	// split the HTTP server from the background engines/schedulers across
	// two separately-scaled processes, deployed as two Render services
	// pointed at the same DATABASE_URL. Boot-time setup above and below
	// this point (DB connect/migrate/backfill, strategy seeding, feature
	// flag registration, broker/KYC/billing adapter wiring, live market
	// data wiring) stays unconditional in every role: it's all cheap and
	// idempotent, and both roles need the resulting package-level globals
	// (broker.Register, livemarket.Svc, etc.) populated to serve requests
	// or run ticks correctly -- only the API role serves HTTP, but a
	// "worker" process still calls into KYC/broker code paths indirectly
	// through the engines, so nothing here is truly API-only.
	role := config.AppConfig.Role
	if role != "api" && role != "worker" && role != "monolith" {
		zap.L().Fatal("Invalid ROLE -- must be \"api\", \"worker\", or \"monolith\"", zap.String("role", role))
	}
	runAPI := role == "api" || role == "monolith"
	runWorker := role == "worker" || role == "monolith"
	zap.L().Info("Starting", zap.String("role", role))

	// 3. Connect to Database and Migrate
	//
	// This MUST happen before the simulation engine starts. Previously the
	// engine's ticker was started first, and its first tick() ran in a
	// goroutine concurrently with database.Connect()/Migrate() below -- a
	// startup race that could hit a nil database.DB on a slow DB connection.
	database.Connect()
	if err := models.Migrate(database.DB); err != nil {
		zap.L().Fatal("Database migration failed", zap.Error(err))
	}
	// market_bars can live on a separate Postgres instance from everything
	// else (see database.MarketDB's own doc comment) -- must run after
	// Connect() (ConnectMarketData's fallback branch reuses database.DB) and
	// is its own Fatal gate for the same reason the main migration is: a
	// broken market-data connection should stop boot, not silently leave
	// every collector/backtest read failing at request time instead.
	database.ConnectMarketData()
	if err := models.MigrateMarketData(database.MarketDB); err != nil {
		zap.L().Fatal("Market data database migration failed", zap.Error(err))
	}
	// AutoMigrate adds columns but never populates them, so rows written
	// before a schema change sit at the new column's default even when the
	// correct value is derivable. Backfill fixes those up; every step is
	// idempotent and safe on every boot. See internal/database/backfill.go.
	database.Backfill()

	// 4. Seed the marketplace strategies (idempotent -- safe on every boot).
	database.SeedStrategies()

	// Register every known Phase 2 feature flag so it shows up in the admin
	// panel immediately, even before anyone's touched it -- idempotent,
	// never overwrites an admin's existing Enabled choice (see
	// featureflags.EnsureDefined's own doc comment).
	if err := featureflags.EnsureDefined(featureflags.FlagCustomStrategyBuilder,
		"Rule-based custom strategy builder (marketplace/build.tsx) -- lets a user compose entry/exit rules from indicators instead of picking a seeded strategy."); err != nil {
		zap.L().Warn("failed to register feature flag", zap.String("key", featureflags.FlagCustomStrategyBuilder), zap.Error(err))
	}
	if err := featureflags.EnsureDefined(featureflags.FlagAIRecommendations,
		"\"Recommended for you\" marketplace section (internal/recommend) -- rule-based strategy suggestions scored off the user's own automations/favorites."); err != nil {
		zap.L().Warn("failed to register feature flag", zap.String("key", featureflags.FlagAIRecommendations), zap.Error(err))
	}
	if err := featureflags.EnsureDefined(featureflags.FlagCommunityStrategies,
		"Community strategies at scale -- creator attribution, star ratings, and user reporting/admin moderation for public user-authored strategies."); err != nil {
		zap.L().Warn("failed to register feature flag", zap.String("key", featureflags.FlagCommunityStrategies), zap.Error(err))
	}
	if err := featureflags.EnsureDefined(featureflags.FlagIdentityVerification,
		"Full identity verification via Persona (internal/kyc/persona) -- government ID + selfie/liveness match, evidence for the human KYC reviewer, on top of the existing Cashfree PAN check."); err != nil {
		zap.L().Warn("failed to register feature flag", zap.String("key", featureflags.FlagIdentityVerification), zap.Error(err))
	}
	if err := featureflags.EnsureDefined(featureflags.FlagPaidTrial,
		"Paid trial gating (internal/billing) -- 7-day/strategy-count/trade-count paper-trial caps + Razorpay subscription checkout. No admin bypass on purpose -- flip on to test the caps themselves."); err != nil {
		zap.L().Warn("failed to register feature flag", zap.String("key", featureflags.FlagPaidTrial), zap.Error(err))
	}
	if err := featureflags.EnsureDefined(featureflags.FlagSingleStockFutures,
		"NSE single-stock futures -- admin-only paper trading + backtest on the continuous \"-FUT\" universe (free NSE F&O bhavcopy data). Flip on to open the deploy-page instrument toggle to all users."); err != nil {
		zap.L().Warn("failed to register feature flag", zap.String("key", featureflags.FlagSingleStockFutures), zap.Error(err))
	}

	// The NSE trading-holiday calendar is maintained by hand and will lapse
	// (see internal/risk/holidays.go). Warn while there's still time to add
	// the next year rather than discovering it on a holiday, when the engine
	// would trade against a stale close.
	if coverage := risk.HolidayCalendarCoverage(); coverage <= time.Now().Year() {
		zap.L().Warn("NSE holiday calendar runs out at the end of this year -- add next year's "+
			"published list to internal/risk/holidays.go, or the engine will treat its holidays as trading days",
			zap.Int("covered_through", coverage))
	}
	// A year having ANY entry isn't the same as having a COMPLETE one -- see
	// risk.ThinYears's own doc comment. Checked separately so a half-filled
	// current/past year is caught even though HolidayCalendarCoverage alone
	// would call it "covered."
	if thin := risk.ThinYears(time.Now().Year()); len(thin) > 0 {
		zap.L().Warn("NSE holiday calendar has a suspiciously thin year on file -- verify it against "+
			"NSE's published list and fill in whatever's missing in internal/risk/holidays.go",
			zap.Ints("thin_years", thin))
	}

	// 4b. Wire up the Broker Adapter Layer. Motilal Oswal is the one real
	// adapter today (internal/broker/motilaloswal); every other broker code
	// the Connect flow accepts gets an empty placeholder that reports
	// broker.ErrNotImplemented until a real adapter is built for it.
	broker.RegisterStubs()
	broker.Register(motilaloswal.New(motilaloswal.Config{
		AppKey:         config.AppConfig.MotilalAppKey,
		AppSecret:      config.AppConfig.MotilalAppSecret,
		Environment:    config.AppConfig.MotilalEnvironment,
		ClientIP:       config.AppConfig.MOClientIP,
		ClientDeviceID: config.AppConfig.MOClientDeviceID,
		ProxyURL:       config.AppConfig.MotilalProxyURL,
	}))
	// Second real adapter -- see internal/broker/upstox's own doc comment.
	// Registered unconditionally, same as Motilal Oswal above: production
	// OAuth requires UpstoxClientID/Secret; explicit non-production sandbox
	// mode instead requires UpstoxSandboxAccessToken. With neither configured,
	// Configured() is false and real calls fail fast with
	// broker.ErrNotConfigured. This
	// still overwrites the "upstox" stub (broker.Register's own doc comment)
	// with a real (if unconfigured) client -- safe only because the
	// frontend's simulated-connect flow no longer offers "upstox" as a fake
	// option (see frontend/src/lib/providers/broker/simulated.ts), so the
	// only way a BrokerConnection row for it can exist is a real OAuth login
	// or the explicit non-production sandbox connection path.
	redirectURI := config.AppConfig.UpstoxRedirectURI
	if redirectURI == "" && config.AppConfig.PublicAppURL != "" {
		redirectURI = config.AppConfig.PublicAppURL + "/app/brokers/callback/upstox"
	}
	broker.Register(upstox.New(upstox.Config{
		ClientID:           config.AppConfig.UpstoxClientID,
		ClientSecret:       config.AppConfig.UpstoxClientSecret,
		Environment:        config.AppConfig.UpstoxEnvironment,
		SandboxAccessToken: config.AppConfig.UpstoxSandboxAccessToken,
		RedirectURI:        redirectURI,
		ProxyURL:           config.AppConfig.UpstoxProxyURL,
	}))

	// 4a. PAN verification, "ready but not activated" the same way -- see
	// internal/kyc/cashfree's own doc comment. Wired unconditionally: with
	// CashfreeClientID/Secret unset, Configured() is false and
	// handlers.SubmitKYC's verifyPANIfConfigured skips the vendor call
	// entirely, leaving the existing self-attested/human-reviewed flow
	// exactly as it's always been.
	cashfree.Svc = cashfree.New(cashfree.Config{
		ClientID:     config.AppConfig.CashfreeClientID,
		ClientSecret: config.AppConfig.CashfreeClientSecret,
		Environment:  config.AppConfig.CashfreeEnvironment,
	})
	// Full identity verification (see internal/kyc/persona) -- same
	// "ready but not activated" shape as Cashfree just above.
	persona.Svc = persona.New(persona.Config{
		APIKey:            config.AppConfig.PersonaAPIKey,
		WebhookSecret:     config.AppConfig.PersonaWebhookSecret,
		InquiryTemplateID: config.AppConfig.PersonaInquiryTemplateID,
	})
	// Recurring billing (see internal/billing/razorpay) -- same "ready but
	// not activated" shape as Cashfree/Persona above.
	razorpay.Svc = razorpay.New(razorpay.Config{
		KeyID:         config.AppConfig.RazorpayKeyID,
		KeySecret:     config.AppConfig.RazorpayKeySecret,
		WebhookSecret: config.AppConfig.RazorpayWebhookSecret,
		PlanID:        config.AppConfig.RazorpayPlanID,
	})

	// 5. Start the simulation engine now that the database is ready. Worker
	// role only: both engine ticks already hold a singleton.TryAcquire
	// advisory lock (see internal/singleton), so this is safe to run on
	// exactly one "worker"/"monolith" replica -- running it on more than one
	// wastes ticks (the lock loser skips silently) rather than double-firing.
	if runWorker {
		simEngine := engine.NewSimulationRuntime(logger)
		simEngine.Start()
		defer simEngine.Stop()

		// 5a2. Live automation runtime -- real broker orders, gated to "live"
		// mode automations only (see automation.go's Create: KYC verified,
		// SEBI-registered strategy, a paper deployment on record for that
		// strategy -- see shadowModeMinDays, currently 0 by product decision, not
		// a timed holding period -- and a connected broker). Separate
		// ticker/goroutine from simEngine on purpose -- see
		// internal/engine/live.go's own doc comment for why a real broker
		// round-trip must never share a goroutine with the fast simulated loop.
		liveEngine := engine.NewLiveRuntime(logger)
		liveEngine.Start()
		defer liveEngine.Stop()
	}

	// 5b. Wire up live market data (watchlist quotes/charts). Works with no
	// API key at all -- see internal/livemarket/service.go -- so this is
	// safe to initialize unconditionally.
	//
	// Yahoo, not Twelve Data: every symbol here is an NSE stock, and Twelve
	// Data's free tier excludes Indian exchanges entirely (an NSE symbol
	// returns "available starting with the Grow or Venture plan" while a US
	// symbol succeeds on the same key). On the free tier it could therefore
	// only ever serve synthetic data for this app. Yahoo covers NSE with no
	// key -- see internal/livemarket/yahoo.go, including its caveats.
	yahooClient := livemarket.NewYahooClient()
	livemarket.Svc = livemarket.NewService(
		yahooClient,
		// Yahoo publishes no rate limit; this bucket is a self-imposed
		// politeness cap rather than a documented ceiling. Backed by Postgres
		// (not the in-memory default) so this stays one shared allowance
		// across every replica, not one per replica -- see
		// livemarket.WithSharedRateLimit's doc comment.
		//
		// Raised 60/120 -> 200/200 on 2026-09-04: this bucket is shared by
		// every ON-DEMAND quote consumer (automation P&L, the admin/
		// marketplace quote endpoints, AI recommendations) and is separate
		// from marketfeed.Collector's own budget above -- the collector
		// calls Provider() directly, bypassing this limiter entirely (see
		// that method's own doc comment), so raising MarketFeedDailyCallBudget
		// on 2026-08-31 never touched this number. It was set 2026-08-04,
		// 19 days BEFORE the beyond-NIFTY-500 expansion grew the tracked
		// universe from ~500 to ~2530 symbols, and was never revisited --
		// the same "sized for an earlier, smaller universe" gap that caused
		// the collector cadence regression. automation.GetPnL explicitly
		// refuses a synthetic quote for P&L purposes (falls back to "held
		// at cost", i.e. that position's unrealized P&L silently reads as
		// zero) rather than showing a fake number, which is the right
		// safety call but means a starved bucket reads to a user as "this
		// stock's value isn't updating" and their P&L looking wrong --
		// found live 2026-09-04, the bucket observed sitting well below its
		// old 60-token cap under real traffic. 200/200 stays well under
		// what the collector alone already proves this IP can sustain
		// against Yahoo without any throttling (500+ calls/min, see
		// MarketFeedDailyCallBudget's own history) -- conservative
		// self-imposed politeness, not a ceiling raised to its limit.
		livemarket.WithSharedRateLimit(database.DB, "yahoo-market-data", 200, 200),
	)

	// 5c. Start the bar collector, which keeps models.MarketBar current so
	// charts read from our own table instead of a vendor call per page load
	// (see internal/marketfeed). It polls only during NSE's 09:15-15:30 IST
	// session and sleeps through to the next open, which is what holds the
	// closing data steady overnight. Worker role only -- an "api" replica
	// still reads models.MarketBar (via handlers.GetCandles) and still
	// calls livemarket.Svc directly for on-demand quotes, it just isn't the
	// one polling Yahoo to keep the table current.
	var collector *marketfeed.Collector
	if runWorker && config.AppConfig.MarketFeedEnabled {
		collector = marketfeed.New(livemarket.Svc.Provider(), marketfeed.Config{
			DailyCallBudget:  config.AppConfig.MarketFeedDailyCallBudget,
			MinInterval:      time.Duration(config.AppConfig.MarketFeedMinIntervalSeconds) * time.Second,
			MaxInterval:      time.Duration(config.AppConfig.MarketFeedMaxIntervalSeconds) * time.Second,
			IntradayInterval: config.AppConfig.MarketFeedIntradayInterval,
			// Stock universe plus the ETFs standing in for the broad asset
			// classes (see marketdata.AssetFeedSymbols) -- DualMomentumGEM,
			// PermanentPortfolio and TrendFollowing200SMA trade those rather
			// than individual stocks, so they need bars collected too.
			// Deduplicated (see CollectorSymbols) since GOLDBEES now appears
			// in both lists.
			Symbols: marketdata.CollectorSymbols(),
		})
		collector.Start()
		defer collector.Stop()
	} else if runWorker {
		zap.L().Warn("MARKET_FEED_ENABLED is false -- charts will only show bars already stored")
	}

	// 5c-2. One-time-per-symbol deep backfill: fetches each symbol's FULL
	// daily history since listing (Yahoo's "max" range -- decades for an
	// old blue chip, whatever's available for a recent listing), not just
	// the rolling ~300-bar window Collector keeps current above. Runs in
	// the background so it never delays server startup; skips any symbol
	// that already has enough stored history (see
	// marketfeed.DeepBackfill's threshold), so a restart doesn't re-fetch
	// everything every time. Powers the long-horizon chart timeframes
	// (1W/1M/3M/6M/1Y/All) in handlers.GetCandles, which resample from
	// whatever's in models.MarketBar rather than calling Yahoo per-timeframe.
	// Worker role only, same reasoning as the collector above.
	if runWorker {
		deepBackfillCtx, cancelDeepBackfill := context.WithCancel(context.Background())
		defer cancelDeepBackfill()
		go marketfeed.DeepBackfill(deepBackfillCtx, yahooClient, marketdata.CollectorSymbols())
	}

	// 5d-5g are all periodic DB-backed sweeps with no singleton lock of
	// their own (unlike the two engine ticks above) -- correctness assumes
	// exactly one replica runs them. That's true today (this whole function
	// runs as one Render service) and stays true under a role split as long
	// as "worker" is scaled at exactly one replica; scaling worker beyond
	// one would need each of these given the same singleton.TryAcquire
	// treatment engine.go/live.go already have. Not done here -- flagged as
	// a followup, not silently assumed away.
	if runWorker {
		// 5d. Background broker reconciliation sweep (internal/reconcile) --
		// periodically cross-checks local order/position records against
		// Motilal Oswal for every connected user, alerting on drift instead of
		// requiring someone to remember to check the Reconciliation tab.
		reconcileScheduler := reconcile.NewScheduler(logger)
		reconcileScheduler.Start()
		defer reconcileScheduler.Stop()

		// 5e. Background trade-report scheduler (internal/report) -- sends each
		// user's daily/weekly/monthly report (weekly + monthly on by default)
		// without anyone needing to visit the Reports tab.
		reportScheduler := report.NewScheduler(logger)
		reportScheduler.Start()
		defer reportScheduler.Stop()

		// 5f. Background canonical backtest sweep (internal/backtest) -- keeps
		// every public strategy's marketplace CAGR/Sharpe/Max DD current without
		// depending on some user happening to run a backtest from an empty
		// watchlist, the only way that number was ever getting set before this.
		backtestScheduler := backtest.NewScheduler(logger)
		backtestScheduler.Start()
		defer backtestScheduler.Stop()

		// 5f1. NSE F&O bhavcopy scheduler (internal/marketfeed) -- pulls each
		// trading day's end-of-day derivatives bhavcopy and rebuilds the
		// continuous single-stock-futures series in market_bars. Off unless
		// FUTURES_DATA_ENABLED: single-stock futures are an admin-gated,
		// opt-in capability and nothing reads the "-FUT" series until an
		// operator has also run `cmd/futsync -full` once.
		if config.AppConfig.FuturesDataEnabled {
			futuresScheduler := marketfeed.NewFuturesScheduler(logger, config.AppConfig.FuturesRollOffsetDays)
			futuresScheduler.Start()
			defer futuresScheduler.Stop()
		}

		// 5f2. Suspicious-activity monitoring: rule-based sweeps over real
		// recorded activity (risk decisions, fills, broker disconnects), see
		// internal/surveillance's own doc comment for why this is checked
		// periodically rather than inline on every request.
		surveillanceScheduler := surveillance.NewScheduler(logger)
		surveillanceScheduler.Start()
		defer surveillanceScheduler.Stop()

		// 5g. Periodic cleanup of expired rate-limit buckets (internal/ratelimit)
		// -- without this, rate_limit_buckets grows by one row per distinct
		// (route, IP)/(mfa-attempts, user) key forever, the same slow leak the
		// old in-memory implementations' own cleanup tickers existed to avoid.
		stopRateLimitCleanup := ratelimit.StartCleanup(database.DB, 10*time.Minute, time.Hour, func(err error) {
			zap.L().Warn("ratelimit: failed to clean up expired buckets", zap.Error(err))
		})
		defer stopRateLimitCleanup()
	}

	// 5h. Periodic cleanup of expired token-revocation cache entries
	// (internal/api/middleware) -- the in-memory (not DB-backed, unlike
	// ratelimit above) revocation cache otherwise grows by one entry per
	// distinct user who has ever made an authenticated request, forever.
	// API role only: this cache is populated by middleware.JWTAuth, which
	// only ever runs on a replica that's actually serving HTTP requests.
	if runAPI {
		stopRevocationCleanup := middleware.StartCleanup(middleware.RevocationCleanupInterval)
		defer stopRevocationCleanup()
	}

	if !runAPI {
		// Worker-only role: no HTTP server to run. Block here until the
		// same shutdown signal the API role's server loop below listens
		// for, so the deferred Stop() calls above still run in order on a
		// graceful termination instead of being skipped by an early
		// process exit.
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
		sig := <-quit
		zap.L().Info("Shutdown signal received, stopping background runtimes", zap.String("signal", sig.String()))
		return
	}

	// 6. Setup Router
	if config.AppConfig.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	// gin.New() + explicit Recovery/RequestLogger, not gin.Default(): its
	// bundled Logger() writes plain text with no request ID and no
	// structured fields, which made "find the log line for this one
	// failed request" a grep-and-guess exercise. gin.Recovery() is kept
	// as-is; only the access-log half changes -- see
	// middleware.RequestLogger's own doc comment.
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(middleware.RequestLogger())

	// Trust no proxy headers by default.
	//
	// Gin trusts X-Forwarded-For from ANY source unless told otherwise, and
	// c.ClientIP() is what every rate limiter here keys on -- including the
	// 10/minute limit on /auth/*, the only thing standing between this API
	// and unlimited credential stuffing. With the default in place an
	// attacker simply varied one header per request and had no limit at all.
	//
	// Set TRUSTED_PROXIES (comma-separated CIDRs) when deploying behind a
	// load balancer that genuinely terminates client connections, so real
	// client IPs are recovered from the header IT sets -- and only from it.
	if err := middleware.ApplyTrustedProxies(r, config.AppConfig.TrustedProxies); err != nil {
		zap.L().Fatal("Invalid TRUSTED_PROXIES configuration", zap.Error(err))
	}

	// Middleware
	// MaxBodySize first, ahead of everything else that touches the request
	// body (including gzip's own request-decompression, which sits below):
	// wrapping c.Request.Body as early as possible means every later
	// middleware and every handler already reads through the capped
	// reader, rather than only some of them.
	r.Use(middleware.MaxBodySize(middleware.DefaultMaxBodyBytes))
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.CORS())
	// Every response was going out uncompressed -- for a JSON API this is
	// routinely a 60-80% size cut for free, and bandwidth is exactly what
	// pushed the free hosting plan into a billing suspension (see git log
	// around 2026-08-08). gzip.DefaultCompression balances CPU against size;
	// this box is bandwidth-constrained, not CPU-constrained, so it's the
	// right tradeoff. gzip.WithExcludedPaths skips /health -- a monitoring
	// ping's response is a few bytes already; compressing it only adds
	// CPU/header overhead for no size benefit.
	r.Use(gzip.Gzip(gzip.DefaultCompression, gzip.WithExcludedPaths([]string{"/health"})))

	// Routes
	api.SetupRoutes(r)

	// 7. Start the server with real timeouts, and shut down gracefully.
	//
	// This was r.Run(), which has no timeouts at all (every connection can be
	// held open indefinitely -- Slowloris) and blocks until the process is
	// killed, so every `defer ...Stop()` above was unreachable dead code: the
	// collector, both engine runtimes and both schedulers were terminated
	// mid-work by the signal rather than stopped in order. That matters most
	// for the live runtime, which can be halfway through placing a real
	// broker order when a deploy rolls the pod.
	srv := &http.Server{
		Addr:    ":" + config.AppConfig.Port,
		Handler: r,
		// Generous enough for a slow mobile connection, finite enough that a
		// deliberately-stalled request can't pin a connection forever.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Longer than the others on purpose: a backtest is synchronous and
		// legitimately takes seconds (see api/handlers/backtest.go).
		WriteTimeout: 120 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		zap.L().Info("Starting server", zap.String("port", config.AppConfig.Port))
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErr:
		zap.L().Fatal("Server failed to start", zap.Error(err))
	case sig := <-quit:
		zap.L().Info("Shutdown signal received, draining", zap.String("signal", sig.String()))
	}

	// Stop accepting new requests and let in-flight ones finish before the
	// deferred Stop() calls above tear the background runtimes down.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		zap.L().Warn("Server did not shut down cleanly within the grace period", zap.Error(err))
	}
	zap.L().Info("Server stopped; stopping background runtimes")
}
