package testdb

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"

	"flowtrade/internal/models"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	initOnce sync.Once
	sharedDB *gorm.DB
	initErr  error
)

// RequireDB returns a package-scoped test database connection. Each test
// binary gets its own random Postgres schema, which keeps concurrently
// running packages in `go test ./...` from racing on the same tables.
func RequireDB(t interface {
	Helper()
	Skip(args ...any)
	Fatalf(format string, args ...any)
}, prefix string) *gorm.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set -- skipping DB-backed test")
	}

	initOnce.Do(func() {
		sharedDB, initErr = openIsolatedDB(dsn, prefix)
	})
	if initErr != nil {
		t.Fatalf("failed to initialize isolated test database: %v", initErr)
	}
	return sharedDB
}

func openIsolatedDB(baseDSN, prefix string) (*gorm.DB, error) {
	adminDB, err := gorm.Open(postgres.Open(baseDSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("connect to TEST_DATABASE_URL: %w", err)
	}

	schemaName := schemaPrefix(prefix) + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := adminDB.Exec(`CREATE SCHEMA "` + schemaName + `"`).Error; err != nil {
		return nil, fmt.Errorf("create schema %q: %w", schemaName, err)
	}

	isolatedDSN, err := withSearchPath(baseDSN, schemaName)
	if err != nil {
		return nil, fmt.Errorf("apply search_path for schema %q: %w", schemaName, err)
	}

	db, err := gorm.Open(postgres.Open(isolatedDSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("connect isolated schema %q: %w", schemaName, err)
	}

	if err := models.Migrate(db); err != nil {
		return nil, fmt.Errorf("migrate isolated schema %q: %w", schemaName, err)
	}
	// Tests run on ONE database, so the market-data models (market_bars,
	// future_contract_bars -- see models.MigrateMarketData, which production
	// can point at a separate Postgres) have to be migrated into the same
	// isolated schema. Without this, every test that touches market_bars
	// (SeedMarketBar, the backtest sweep, futures) fails with "relation ...
	// does not exist".
	if err := models.MigrateMarketData(db); err != nil {
		return nil, fmt.Errorf("migrate market-data models in schema %q: %w", schemaName, err)
	}

	return db, nil
}

func schemaPrefix(prefix string) string {
	cleaned := strings.ToLower(prefix)
	cleaned = strings.ReplaceAll(cleaned, "-", "_")
	if cleaned == "" {
		cleaned = "pkg"
	}
	return "test_" + cleaned + "_"
}

func withSearchPath(baseDSN, schemaName string) (string, error) {
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		return "", err
	}

	query := parsed.Query()
	query.Set("search_path", schemaName)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
