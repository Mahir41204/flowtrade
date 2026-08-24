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

func Connect() {
	dsn := config.AppConfig.DatabaseURL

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

	var err error
	DB, err = gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(gormLogLevel),
	})
	if err != nil {
		zap.L().Fatal("Failed to connect to database", zap.Error(err))
	}

	sqlDB, err := DB.DB()
	if err != nil {
		zap.L().Fatal("Failed to get generic database object", zap.Error(err))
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
	// claiming the full budget for this one process alone.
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

	zap.L().Info("Connected to PostgreSQL database")
}
