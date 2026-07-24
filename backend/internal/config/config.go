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
	// (e.g. "https://app.ruleforge.example,http://localhost:8080").
	CORSAllowedOrigins string `mapstructure:"CORS_ALLOWED_ORIGINS"`
	// Optional. Without it, /api/market/* and /api/watchlist quotes fall
	// back to the synthetic engine (internal/marketdata) -- the app still
	// works with no signup required, just without real prices. Get a free
	// key at https://twelvedata.com/pricing.
	TwelveDataAPIKey string `mapstructure:"TWELVE_DATA_API_KEY"`

	// Motilal Oswal broker integration (see internal/broker/motilaloswal).
	// MO's OpenAPI is built on Symphony Fintech's XTS framework, which
	// splits credentials into two independent pairs:
	//   - Market Data API key/secret: quotes, candles, instrument master.
	//     Read-only, no trading-account access.
	//   - Interactive API key/secret: everything account-shaped (orders,
	//     positions, holdings, balance). Real order placement requires this.
	// Get MotilalBaseURL from your MO OpenAPI developer portal/docs -- it is
	// broker-specific (white-labeled per XTS deployment) and deliberately
	// has no hardcoded default here.
	MotilalBaseURL              string `mapstructure:"MOTILAL_BASE_URL"`
	MotilalAppKey               string `mapstructure:"MOTILAL_APP_KEY"`
	MotilalAppSecret            string `mapstructure:"MOTILAL_APP_SECRET"`
	MotilalInteractiveAPIKey    string `mapstructure:"MOTILAL_INTERACTIVE_API_KEY"`
	MotilalInteractiveAPISecret string `mapstructure:"MOTILAL_INTERACTIVE_API_SECRET"`
	MotilalClientCode           string `mapstructure:"MOTILAL_CLIENT_CODE"`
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

	if AppConfig.MotilalAppKey != "" && AppConfig.MotilalBaseURL == "" {
		zap.L().Warn("MOTILAL_APP_KEY is set but MOTILAL_BASE_URL is not -- " +
			"Motilal Oswal market data will stay unconfigured until you set it (see your MO OpenAPI developer portal).")
	}
	if AppConfig.MotilalInteractiveAPIKey == "" {
		zap.L().Info("MOTILAL_INTERACTIVE_API_KEY not set -- Motilal Oswal trading " +
			"(orders/positions/holdings/balance) stays disabled; market data can still work independently.")
	}

	if AppConfig.DatabaseURL == "" {
		if isProd {
			zap.L().Fatal("DATABASE_URL is not set. Refusing to start in production with no database configured.")
		}
		zap.L().Warn("DATABASE_URL is not set -- using the default local docker-compose Postgres. " +
			"Set DATABASE_URL in .env to point at a different database.")
		AppConfig.DatabaseURL = "postgres://ruleforge:ruleforge_dev_only@postgres:5432/ruleforge?sslmode=disable"
	}
}
