// Package testutil provides shared setup for integration tests that need a
// real Postgres database. These tests are opt-in: they skip automatically
// unless TEST_DATABASE_URL is set, so `go test ./...` works out of the box
// with no database running (only the pure unit tests in test/unit run in
// that case), and the full suite runs wherever TEST_DATABASE_URL is
// available (docker-compose locally, the Postgres service container in CI).
package testutil

import (
	"os"
	"testing"
	"time"

	"ruleforge/internal/config"
	"ruleforge/internal/database"
	"ruleforge/internal/livemarket"
	"ruleforge/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// RequireDB connects to TEST_DATABASE_URL, migrates the schema, and returns
// a *gorm.DB. It calls t.Skip if TEST_DATABASE_URL is not set, and
// t.Fatal if it is set but unusable (a real connection/migration failure
// should be loud, not silently skipped).
//
// It also points internal/database.DB and internal/config.AppConfig at the
// same connection, since a lot of the code under test (risk gates, seed
// helpers) reaches for the database package-level global rather than
// taking a *gorm.DB parameter.
func RequireDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set -- skipping integration test. " +
			"Run `docker compose up -d postgres` and set TEST_DATABASE_URL to run these; see backend/test/README.md.")
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to connect to TEST_DATABASE_URL: %v", err)
	}

	if err := models.Migrate(db); err != nil {
		t.Fatalf("failed to migrate test database: %v", err)
	}

	database.DB = db
	if config.AppConfig.JWTSecret == "" {
		config.AppConfig.JWTSecret = "integration-test-jwt-secret-not-for-production-use"
	}
	if config.AppConfig.CORSAllowedOrigins == "" {
		config.AppConfig.CORSAllowedOrigins = "http://localhost:8080"
	}
	if livemarket.Svc == nil {
		// No API key -- internal/livemarket/twelvedata.go's get() returns
		// ErrNotConfigured before making any HTTP call, so this is fully
		// deterministic and makes no real network access.
		livemarket.Svc = livemarket.NewService(
			livemarket.NewTwelveDataClient(""),
			livemarket.WithTTLs(2*time.Second, 2*time.Second),
		)
	}

	TruncateAll(t, db)
	t.Cleanup(func() { TruncateAll(t, db) })

	return db
}

// tablesInDependency order lists every table that gets rows created by the
// tests in this suite, in an order safe for TRUNCATE ... CASCADE (CASCADE
// makes strict ordering unnecessary, but an explicit list makes it obvious
// what this touches, and avoids ever truncating a table a future test adds
// data to without remembering to list here).
var tablesInDependencyOrder = []string{
	"notifications",
	"risk_events",
	"orders",
	"trades",
	"positions",
	"portfolio_histories",
	"portfolios",
	"automations",
	"broker_connections",
	"watchlist_items",
	"user_strategies",
	"risk_settings",
	"user_roles",
	"profiles",
	"users",
}

// TruncateAll clears every table this test suite touches. Using TRUNCATE
// (not DELETE) so sequences/identities reset too, and CASCADE so foreign
// key ordering can't bite us if this list is ever slightly out of order.
func TruncateAll(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range tablesInDependencyOrder {
		if err := db.Exec("TRUNCATE TABLE " + table + " CASCADE").Error; err != nil {
			t.Fatalf("failed to truncate table %q: %v", table, err)
		}
	}
}
