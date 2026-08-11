// One-off maintenance command: safely removes every existing broker
// connection (and its credential) across every user, ahead of opening
// FlowTrade to real beta testers -- run once, by hand, against a specific
// DATABASE_URL, not wired into any deploy or boot path.
//
// Reuses the same safety check handlers.BrokerHandler.Delete applies to a
// single connection: refuses (and reports, not silently skips) any
// connection a running/suspended/paused automation still depends on,
// rather than orphaning it the way a raw `DELETE FROM broker_connections`
// would. Does NOT attempt the best-effort logout on the broker's own
// server that Delete also does -- that step needs a gin.Context this
// script has no request to take one from, and it's explicitly non-essential
// (Delete's own comment: "Never blocks or fails the actual disconnect").
// Writes one audit.RecordSystem entry per connection actually removed, so
// this shows up in the audit trail like any other disconnect.
//
// Usage:
//
//	DATABASE_URL=postgres://... go run ./cmd/cleanup-broker-connections [-dry-run]
package main

import (
	"flag"
	"fmt"
	"log"

	"flowtrade/internal/audit"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"go.uber.org/zap"
)

func main() {
	dryRun := flag.Bool("dry-run", false, "report what would happen without changing anything")
	flag.Parse()

	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)

	config.LoadConfig()
	database.Connect()

	var conns []models.BrokerConnection
	if err := database.DB.Find(&conns).Error; err != nil {
		log.Fatalf("failed to list broker connections: %v", err)
	}
	fmt.Printf("Found %d broker connection(s)\n", len(conns))

	removed, skipped := 0, 0
	for _, conn := range conns {
		var blocking []models.Automation
		database.DB.Where("broker_connection_id = ? AND status IN ?", conn.ID,
			[]string{models.AutomationRunning, models.AutomationSuspended, models.AutomationPaused}).
			Find(&blocking)
		if len(blocking) > 0 {
			names := make([]string, 0, len(blocking))
			for _, a := range blocking {
				names = append(names, a.ID.String())
			}
			fmt.Printf("SKIP  %s (%s, user %s): %d automation(s) still depend on it: %v\n",
				conn.ID, conn.Broker, conn.UserID, len(blocking), names)
			skipped++
			continue
		}

		if *dryRun {
			fmt.Printf("WOULD REMOVE %s (%s, user %s, status %s)\n", conn.ID, conn.Broker, conn.UserID, conn.Status)
			removed++
			continue
		}

		if err := database.DB.Where("id = ?", conn.ID).Delete(&models.BrokerConnection{}).Error; err != nil {
			fmt.Printf("ERROR removing connection %s: %v\n", conn.ID, err)
			continue
		}
		database.DB.Where("broker_connection_id = ?", conn.ID).Delete(&models.BrokerCredential{})

		audit.RecordSystem(audit.Entry{
			Action: audit.ActionBrokerDisconnect, TargetType: "broker_connection", TargetID: conn.ID.String(),
			Summary: "bulk beta cleanup: disconnected " + conn.Broker,
			Before:  map[string]any{"broker": conn.Broker, "user_id": conn.UserID.String(), "status": conn.Status},
		})
		fmt.Printf("REMOVED %s (%s, user %s)\n", conn.ID, conn.Broker, conn.UserID)
		removed++
	}
	fmt.Printf("Done: %d removed, %d skipped\n", removed, skipped)
}
