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
	// Second real adapter, "ready but not activated" -- see
	// internal/broker/upstox's own doc comment. Registered unconditionally,
	// same as Motilal Oswal above: with UpstoxClientID/Secret unset,
	// Configured() is false and every real call fails fast with
	// broker.ErrNotConfigured, exactly like an unconfigured MO would. This
	// still overwrites the "upstox" stub (broker.Register's own doc comment)
	// with a real (if unconfigured) client -- safe only because the
	// frontend's simulated-connect flow no longer offers "upstox" as a fake
	// option (see frontend/src/lib/providers/broker/simulated.ts), so the
	// only way a BrokerConnection row for it can exist is a real OAuth login
	// that itself required real credentials to succeed.
	redirectURI := config.AppConfig.UpstoxRedirectURI
	if redirectURI == "" && config.AppConfig.PublicAppURL != "" {
		redirectURI = config.AppConfig.PublicAppURL + "/app/brokers/callback/upstox"
	}
	broker.Register(upstox.New(upstox.Config{
		ClientID:     config.AppConfig.UpstoxClientID,
		ClientSecret: config.AppConfig.UpstoxClientSecret,
		RedirectURI:  redirectURI,
		ProxyURL:     config.AppConfig.UpstoxProxyURL,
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

	// 5. Start the simulation engine now that the database is ready.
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
		livemarket.WithSharedRateLimit(database.DB, "yahoo-market-data", 60, 120),
	)

	// 5c. Start the bar collector, which keeps models.MarketBar current so
	// charts read from our own table instead of a vendor call per page load
	// (see internal/marketfeed). It polls only during NSE's 09:15-15:30 IST
	// session and sleeps through to the next open, which is what holds the
	// closing data steady overnight.
	var collector *marketfeed.Collector
	if config.AppConfig.MarketFeedEnabled {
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
	} else {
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
	deepBackfillCtx, cancelDeepBackfill := context.WithCancel(context.Background())
	defer cancelDeepBackfill()
	go marketfeed.DeepBackfill(deepBackfillCtx, yahooClient, marketdata.CollectorSymbols())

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

	// 6. Setup Router
	if config.AppConfig.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.Default()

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
