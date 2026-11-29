package main

// Temporary, not-committed one-off runner: calls the exact same
// backtest.RunAndPersist function the deployed server's daily scheduler
// (internal/backtest/scheduler.go's Scheduler.sweep) already runs, just
// invoked directly instead of waiting for 9AM IST or going through the
// admin HTTP endpoint. Deliberately imports nothing broker/engine/live-
// trading related -- only config+database+models+backtest -- so this
// process never opens a broker connection or a live/paper trading loop,
// only replays stored history and writes backtest results.
// Delete this file after use; never commit it.

import (
	"flowtrade/internal/backtest"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

func main() {
	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)

	config.LoadConfig()
	database.Connect()
	if err := models.Migrate(database.DB); err != nil {
		panic(err)
	}

	var strategies []models.Strategy
	if err := database.DB.Where("is_public = ?", true).Order("name asc").Find(&strategies).Error; err != nil {
		panic(err)
	}
	fmt.Printf("Found %d public strategies\n\n", len(strategies))

	ran, failed, skipped := 0, 0, 0
	for _, strat := range strategies {
		if why, unsupported := models.BacktestUnsupportedReason(strat.EngineKey); unsupported {
			skipped++
			fmt.Printf("SKIP  %-30s (%-28s) - %s\n", strat.Name, strat.EngineKey, why)
			continue
		}
		fmt.Printf("RUN   %-30s (%-28s) ...", strat.Name, strat.EngineKey)
		if _, _, err := backtest.RunAndPersist(strat, uuid.Nil, "admin", nil, true, "equity"); err != nil {
			failed++
			fmt.Printf(" FAILED: %v\n", err)
			continue
		}
		ran++
		fmt.Printf(" done\n")
	}

	fmt.Printf("\nSweep complete: %d ran, %d failed, %d skipped (unsupported)\n", ran, failed, skipped)

	database.DB.Create(&models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityInfo, Source: models.AlertSourceBacktest,
		Title: "Marketplace backtest sweep complete",
		Body: fmt.Sprintf("admin sweep: %d strategy backtest(s) refreshed, %d failed, %d skipped (unsupported by the daily-bar harness).", ran, failed, skipped),
	})
}
