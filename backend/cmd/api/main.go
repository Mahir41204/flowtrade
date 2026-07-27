package main

import (
	"context"
	"time"

	"ruleforge/internal/api"
	"ruleforge/internal/api/middleware"
	"ruleforge/internal/broker"
	"ruleforge/internal/broker/motilaloswal"
	"ruleforge/internal/config"
	"ruleforge/internal/database"
	"ruleforge/internal/engine"
	"ruleforge/internal/livemarket"
	"ruleforge/internal/marketdata"
	"ruleforge/internal/marketfeed"
	"ruleforge/internal/models"
	"ruleforge/internal/reconcile"
	"ruleforge/internal/report"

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

	// 4. Seed the ten marketplace strategies (idempotent -- safe on every boot).
	database.SeedStrategies()

	// 4b. Wire up the Broker Adapter Layer. Motilal Oswal is the one real
	// adapter today (internal/broker/motilaloswal); every other broker code
	// the Connect flow accepts gets an empty placeholder that reports
	// broker.ErrNotImplemented until a real adapter is built for it.
	broker.RegisterStubs()
	broker.Register(motilaloswal.New(motilaloswal.Config{
		AppKey:      config.AppConfig.MotilalAppKey,
		AppSecret:   config.AppConfig.MotilalAppSecret,
		Environment: config.AppConfig.MotilalEnvironment,
	}))

	// 5. Start the simulation engine now that the database is ready.
	simEngine := engine.NewSimulationRuntime(logger)
	simEngine.Start()
	defer simEngine.Stop()

	// 5a2. Live automation runtime -- real broker orders, gated to "live"
	// mode automations only (see automation.go's Create: KYC verified,
	// SEBI-registered strategy, 14-day paper track record, connected
	// broker). Separate ticker/goroutine from simEngine on purpose -- see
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
		// politeness cap rather than a documented ceiling.
		livemarket.WithRateLimit(60, 120),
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

	// 6. Setup Router
	if config.AppConfig.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.Default()

	// Middleware
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.CORS())

	// Routes
	api.SetupRoutes(r)

	// 7. Start Server
	port := config.AppConfig.Port
	zap.L().Info("Starting server", zap.String("port", port))
	if err := r.Run(":" + port); err != nil {
		zap.L().Fatal("Server failed to start", zap.Error(err))
	}
}
