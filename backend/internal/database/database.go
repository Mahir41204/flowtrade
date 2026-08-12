package database

import (
	"flowtrade/internal/config"
	"time"

	"go.uber.org/zap"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var DB *gorm.DB

func Connect() {
	dsn := config.AppConfig.DatabaseURL

	var err error
	DB, err = gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Info),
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
	// planning concern raised earlier that same day. 12 leaves a few
	// connections of headroom below the hard ceiling for anything else
	// that shares the same project (the Supabase SQL editor, a one-off
	// admin/reporting script run by hand) rather than claiming the full
	// budget for this one process alone. If this app ever runs more than
	// one replica, this number needs to be reconsidered as a PER-REPLICA
	// budget against that same shared 15, not raised back toward 100.
	sqlDB.SetMaxIdleConns(8)
	sqlDB.SetMaxOpenConns(12)
	sqlDB.SetConnMaxLifetime(time.Hour)

	zap.L().Info("Connected to PostgreSQL database")
}
