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

	"flowtrade/internal/config"
	"flowtrade/internal/crypto"
	"flowtrade/internal/database"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

	db := testdb.RequireDB(t, "integration")

	database.DB = db
	// Tests always use one database for everything -- see
	// database.MarketDB's own doc comment for why production can split
	// market_bars onto a second Postgres instance, which doesn't apply
	// here (no MARKET_DATA_DATABASE_URL in any test environment).
	database.MarketDB = db
	if config.AppConfig.JWTSecret == "" {
		config.AppConfig.JWTSecret = "integration-test-jwt-secret-not-for-production-use"
	}
	if config.AppConfig.CORSAllowedOrigins == "" {
		config.AppConfig.CORSAllowedOrigins = "http://localhost:8080"
	}
	if config.AppConfig.BcryptCost == 0 {
		// Production cost (12) applied to every RegisterAndLogin/adminTokenFor
		// call -- a password hash plus 8 MFA backup-code hashes per admin
		// fixture -- made this package's total runtime creep toward (and, once,
		// past) go test's default 10-minute package timeout as more tests
		// accumulated. bcrypt.MinCost is fine for tests: nothing here depends
		// on the hash actually resisting a real brute-force attempt, only on
		// CheckPassword/consumeBackupCode round-tripping correctly.
		config.AppConfig.BcryptCost = bcrypt.MinCost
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

	// The marketplace's 20 strategies are shared fixture data, seeded once
	// and never truncated (see tablesInDependencyOrder's own doc comment) --
	// exactly like production's boot-time seeding (cmd/api/main.go), and
	// SeedStrategies is documented safe to call on every startup (an
	// upsert). Without this, any test asserting against the marketplace
	// (e.g. an admin listing) only passes if some other process happened to
	// seed this exact database first.
	database.SeedStrategies()

	TruncateAll(t, db)
	t.Cleanup(func() { TruncateAll(t, db) })

	return db
}

// marketBarHistoryDays comfortably clears risk.minVolatilityHistory (30) --
// a manual buy runs the same volatility-ceiling check an automated signal
// does (see risk.CheckVolatility), which refuses to size a position without
// enough daily bars to measure risk from.
const marketBarHistoryDays = 40

// SeedMarketBar ensures a real-looking run of daily bars exists for symbol,
// so the "real prices only" guards (CLAUDE.md's non-negotiable -- see
// handlers.executionPrice / engine.tradeablePrice) don't refuse a test's
// fill for lack of a stored price, AND so the volatility-ceiling risk check
// has enough history to run at all rather than refusing for lack of data.
// close is the most recent close; earlier bars oscillate slightly around it
// so the computed volatility is realistic (small, not zero, not extreme).
// Idempotent and safe to call from many tests for the same symbol:
// market_bars is deliberately not in tablesInDependencyOrder (shared
// fixture data, not truncated between tests, same reasoning as the
// strategy seed above).
func SeedMarketBar(t *testing.T, db *gorm.DB, symbol string, close float64) {
	t.Helper()
	now := time.Now()
	bars := make([]models.MarketBar, marketBarHistoryDays)
	for i := range bars {
		// Oldest first, most recent last, walking back one day per bar.
		daysAgo := marketBarHistoryDays - i
		// Small deterministic oscillation (+-1.5%) so trailing volatility is
		// realistic rather than exactly zero -- a sign flip every other bar.
		wobble := 1.0
		if daysAgo%2 == 0 {
			wobble = 0.985
		} else {
			wobble = 1.015
		}
		price := close * wobble
		bars[i] = models.MarketBar{
			ID: uuid.New(), Symbol: symbol, Interval: "1day",
			TS:   now.AddDate(0, 0, -daysAgo),
			Open: price, High: price, Low: price, Close: price,
			Volume: 100000, Source: "test-fixture",
		}
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&bars).Error; err != nil {
		t.Fatalf("failed to seed market bars for %s: %v", symbol, err)
	}
}

// RequireCredentialEncryptionKey sets a valid (test-only) 32-byte base64
// CREDENTIAL_ENCRYPTION_KEY so tests can exercise MFA enrollment / broker
// credential storage, which both refuse to run with the key unset -- see
// internal/crypto.ErrKeyNotConfigured. Restored to its prior value on
// cleanup so this test can't leak state into another.
func RequireCredentialEncryptionKey(t *testing.T) {
	t.Helper()
	prev := config.AppConfig.CredentialEncryptionKey
	config.AppConfig.CredentialEncryptionKey = "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=" // 32 raw bytes, base64
	t.Cleanup(func() { config.AppConfig.CredentialEncryptionKey = prev })
}

// EnableEarlyAccess turns on config.AppConfig.EarlyAccessMode with the given
// owner email for the duration of one test, restoring both to their prior
// values on cleanup so this can't leak into an unrelated test that expects
// arbitrary emails to register/login freely.
func EnableEarlyAccess(t *testing.T, ownerEmail string) {
	t.Helper()
	prevMode := config.AppConfig.EarlyAccessMode
	prevEmail := config.AppConfig.EarlyAccessOwnerEmail
	config.AppConfig.EarlyAccessMode = true
	config.AppConfig.EarlyAccessOwnerEmail = ownerEmail
	t.Cleanup(func() {
		config.AppConfig.EarlyAccessMode = prevMode
		config.AppConfig.EarlyAccessOwnerEmail = prevEmail
	})
}

// EnableBetaMode turns on config.AppConfig.BetaMode for the duration of one
// test, restoring it on cleanup. Nothing in the test suite calls
// config.LoadConfig (RequireDB above sets only the handful of AppConfig
// fields tests actually need), so AppConfig.BetaMode starts at Go's zero
// value (false) here regardless of the "on by default" LoadConfig sets in
// production -- a test exercising handlers.betaModeBlocked needs this to
// see it actually engage.
func EnableBetaMode(t *testing.T) {
	t.Helper()
	prev := config.AppConfig.BetaMode
	config.AppConfig.BetaMode = true
	t.Cleanup(func() { config.AppConfig.BetaMode = prev })
}

// CurrentTOTPCode computes the current 6-digit TOTP code for a base32
// secret, for tests that need to complete an MFA challenge without a real
// authenticator app.
func CurrentTOTPCode(t *testing.T, secretBase32 string) string {
	t.Helper()
	code, err := crypto.TOTPCode(secretBase32, time.Now())
	if err != nil {
		t.Fatalf("failed to compute TOTP code: %v", err)
	}
	return code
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
	"strategy_ratings",
	"strategy_reports",
	"agreement_acceptances",
	"audit_logs",
	"risk_settings",
	"user_roles",
	"profiles",
	"users",
	"waitlist_signups",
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
