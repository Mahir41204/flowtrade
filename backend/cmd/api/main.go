package main

import (
	"ruleforge/internal/api"
	"ruleforge/internal/api/middleware"
	"ruleforge/internal/broker"
	"ruleforge/internal/broker/motilaloswal"
	"ruleforge/internal/config"
	"ruleforge/internal/database"
	"ruleforge/internal/engine"
	"ruleforge/internal/livemarket"
	"ruleforge/internal/models"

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
		BaseURL:              config.AppConfig.MotilalBaseURL,
		AppKey:               config.AppConfig.MotilalAppKey,
		AppSecret:            config.AppConfig.MotilalAppSecret,
		InteractiveAPIKey:    config.AppConfig.MotilalInteractiveAPIKey,
		InteractiveAPISecret: config.AppConfig.MotilalInteractiveAPISecret,
		ClientCode:           config.AppConfig.MotilalClientCode,
	}))

	// 5. Start the simulation engine now that the database is ready.
	simEngine := engine.NewSimulationRuntime(logger)
	simEngine.Start()
	defer simEngine.Stop()

	// 5b. Wire up live market data (watchlist quotes/charts). Works with
	// no API key at all -- see internal/livemarket/service.go -- so this
	// is safe to initialize unconditionally.
	if config.AppConfig.TwelveDataAPIKey == "" {
		zap.L().Warn("TWELVE_DATA_API_KEY not set -- watchlist/live charts will use synthetic data only")
	}
	livemarket.Svc = livemarket.NewService(livemarket.NewTwelveDataClient(config.AppConfig.TwelveDataAPIKey))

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
