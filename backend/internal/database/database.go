package database

import (
	"flowtrade/internal/config"
	"strings"
	"time"

	"go.uber.org/zap"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var DB *gorm.DB

// MarketDB is where market_bars actually lives -- see
// config.Config.MarketDataDatabaseURL's own doc comment for why this table
// specifically got split onto its own database (2026-08-26, after it alone
// grew to 1.26GB and quota-restricted the whole main project). ConnectMarketData
// sets this to a genuinely separate *gorm.DB when MarketDataDatabaseURL is
// configured, or to DB itself otherwise -- see that function's own doc
// comment. Every reader of MarketBar rows (internal/marketfeed's
// LoadBars/StoreBars/LoadBarsForSymbols, handlers.GetSystemStats' freshest-
// bar check) goes through THIS variable, never DB directly, so which
// physical database market_bars lives in is a config-time decision, not a
// call-site one.
var MarketDB *gorm.DB

func Connect() {
	DB = connectGorm(config.AppConfig.DatabaseURL, "PostgreSQL")
}

// ConnectMarketData points MarketDB at config.AppConfig.MarketDataDatabaseURL
// when set, opening a second, genuinely independent connection pool against
// a different Postgres instance -- market_bars' own growth then draws down
// THAT project's quota, never the main one's. Must be called after Connect()
// (DB must already be set for the fallback branch below).
//
// Falls back to reusing DB itself when MarketDataDatabaseURL is empty --
// every local-dev and test environment, and any production boot before this
// env var is configured -- so market_bars keeps living in the main database
// exactly as it always has until someone opts into the split. This is a
// silent, zero-config default on purpose: a missing env var here should
// degrade to "the old, working behavior", not fail to start.
func ConnectMarketData() {
	if config.AppConfig.MarketDataDatabaseURL == "" {
		MarketDB = DB
		return
	}
	MarketDB = connectGorm(config.AppConfig.MarketDataDatabaseURL, "market-data PostgreSQL")
}

func connectGorm(dsn string, label string) *gorm.DB {
	// logger.Info logs every single query this process makes -- the 8s
	// engine tick across every automation, the rate limiter's write on
	// every throttled request, six background schedulers, and all
	// ordinary API traffic. In production that's both a real cost (this
	// deployment has already been suspended once over log/bandwidth
	// volume, see gzip.Gzip's own doc comment in cmd/api/main.go) and a
	// real exposure: a logged query carries its PARAMETERS, which means
	// email addresses, token hashes, and other sensitive values end up in
	// plaintext logs on every single request. logger.Warn still surfaces
	// slow queries and genuine SQL errors -- the two things worth paging
	// on -- without logging routine query text at all. Development keeps
	// Info: seeing every query is exactly what's useful while writing one.
	gormLogLevel := logger.Info
	if strings.EqualFold(config.AppConfig.Environment, "production") {
		gormLogLevel = logger.Warn
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(gormLogLevel),
	})
	if err != nil {
		zap.L().Fatal("Failed to connect to database", zap.String("target", label), zap.Error(err))
	}

	sqlDB, err := db.DB()
	if err != nil {
		zap.L().Fatal("Failed to get generic database object", zap.String("target", label), zap.Error(err))
	}

	// MaxOpenConns used to be 100 -- far above what this database can
	// actually serve. Production runs against Supabase's Supavisor pooler
	// in SESSION mode (see DATABASE_URL / RUNBOOK.md's Database section),
	// whose pool_size on this project is 15: every connection attempt past
	// that gets a hard "FATAL: max clients reached in session mode"
	// (SQLSTATE XX000), not a queued wait. A 2026-08-11 log review found
	// this firing ~1,885 times over the prior 30 hours -- a continuous,
	// ongoing failure, not a one-off spike -- confirming a capacity-
	// planning concern raised earlier that same day. The default of 12
	// leaves a few connections of headroom below the hard ceiling for
	// anything else that shares the same project (the Supabase SQL
	// editor, a one-off admin/reporting script run by hand) rather than
	// claiming the full budget for this one process alone. Applied
	// identically to MarketDB's own pool -- a separate Supabase project has
	// its own separate pool_size ceiling to respect, same reasoning.
	//
	// Read from config, not hardcoded, specifically so this can be
	// lowered without a code change when this app ever runs more than one
	// replica -- see config.Config.DBMaxOpenConns' own doc comment: this
	// is a PER-REPLICA budget against that same shared ceiling, not a
	// whole-deployment one, and LoadConfig's own boot-time check refuses
	// to start in production if a single replica alone would exceed the
	// entire documented ceiling.
	sqlDB.SetMaxIdleConns(config.AppConfig.DBMaxIdleConns)
	sqlDB.SetMaxOpenConns(config.AppConfig.DBMaxOpenConns)
	sqlDB.SetConnMaxLifetime(time.Hour)

	zap.L().Info("Connected to " + label + " database")
	return db
}
