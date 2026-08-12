// One-off, strictly READ-ONLY reporting command: summarizes platform
// activity over a time window for a manual security/correctness review --
// no row is ever written or modified. Run once, by hand, against a
// specific DATABASE_URL, not wired into any deploy or boot path.
//
// Pulls from the same tables CLAUDE.md's explainability rule already
// requires every rejection/halt/alert to be queryable from (audit_logs,
// risk_events, models.OpsAlert -- see internal/surveillance's own doc
// comment), plus users/trades/orders/broker_connections for a functional
// correctness pass ("did login/trade/everything actually work").
//
// Usage:
//
//	DATABASE_URL=postgres://... go run ./cmd/activity-report [-since=2026-08-10T00:00:00+05:30]
package main

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"

	"go.uber.org/zap"
)

var ist = time.FixedZone("IST", 5*3600+30*60)

func main() {
	sinceFlag := flag.String("since", "", "RFC3339 timestamp; defaults to the start of yesterday, IST")
	flag.Parse()

	logger, _ := zap.NewProduction()
	zap.ReplaceGlobals(logger)

	config.LoadConfig()
	database.Connect()

	var since time.Time
	if *sinceFlag != "" {
		var err error
		since, err = time.Parse(time.RFC3339, *sinceFlag)
		if err != nil {
			fmt.Println("bad -since:", err)
			return
		}
	} else {
		now := time.Now().In(ist)
		since = time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, ist)
	}
	now := time.Now()

	fmt.Printf("=== Activity report: %s to %s (IST) ===\n\n",
		since.In(ist).Format("2006-01-02 15:04"), now.In(ist).Format("2006-01-02 15:04"))

	section("OpsAlert (the platform's own automated suspicious-activity findings)")
	var alerts []models.OpsAlert
	database.DB.Where("created_at >= ?", since).Order("created_at asc").Find(&alerts)
	if len(alerts) == 0 {
		fmt.Println("  none")
	}
	for _, a := range alerts {
		fmt.Printf("  [%s] %s severity=%s source=%s user=%v\n    %s\n",
			a.CreatedAt.In(ist).Format("01-02 15:04"), a.Title, a.Severity, a.Source, a.UserID, a.Body)
	}

	section("New user registrations")
	var users []models.User
	database.DB.Where("created_at >= ?", since).Order("created_at asc").Find(&users)
	fmt.Printf("  %d registration(s)\n", len(users))
	for _, u := range users {
		verified := "NOT verified"
		if u.EmailVerifiedAt != nil {
			verified = "verified " + u.EmailVerifiedAt.In(ist).Format("01-02 15:04")
		}
		fmt.Printf("  [%s] %s -- %s\n", u.CreatedAt.In(ist).Format("01-02 15:04"), u.Email, verified)
	}

	section("Auth-related audit log entries (MFA, password reset, logout-all)")
	var authLogs []models.AuditLog
	database.DB.Where("created_at >= ? AND action LIKE ?", since, "auth.%").Order("created_at asc").Find(&authLogs)
	fmt.Printf("  %d entrie(s)\n", len(authLogs))
	for _, l := range authLogs {
		fmt.Printf("  [%s] %s actor=%v ip=%s summary=%s\n",
			l.CreatedAt.In(ist).Format("01-02 15:04"), l.Action, l.ActorUserID, l.IPAddress, l.Summary)
	}

	section("Admin actions")
	var adminLogs []models.AuditLog
	database.DB.Where("created_at >= ? AND actor_role = ?", since, "admin").Order("created_at asc").Find(&adminLogs)
	fmt.Printf("  %d entrie(s)\n", len(adminLogs))
	for _, l := range adminLogs {
		fmt.Printf("  [%s] %s actor=%v ip=%s summary=%s\n",
			l.CreatedAt.In(ist).Format("01-02 15:04"), l.Action, l.ActorUserID, l.IPAddress, l.Summary)
	}

	section("Deposits")
	var depositLogs []models.AuditLog
	database.DB.Where("created_at >= ? AND action = ?", since, "portfolio.deposit").Order("created_at asc").Find(&depositLogs)
	fmt.Printf("  %d deposit(s)\n", len(depositLogs))
	for _, l := range depositLogs {
		fmt.Printf("  [%s] actor=%v ip=%s summary=%s\n", l.CreatedAt.In(ist).Format("01-02 15:04"), l.ActorUserID, l.IPAddress, l.Summary)
	}

	section("Broker connection activity")
	var connectLogs []models.AuditLog
	database.DB.Where("created_at >= ? AND action = ?", since, "broker.disconnect").Order("created_at asc").Find(&connectLogs)
	fmt.Printf("  %d disconnect(s) logged\n", len(connectLogs))
	var connCount int64
	database.DB.Model(&models.BrokerConnection{}).Count(&connCount)
	fmt.Printf("  %d broker_connections row(s) exist right now (platform-wide, all time)\n", connCount)

	section("Trades")
	var trades []models.Trade
	database.DB.Where("executed_at >= ?", since).Order("executed_at asc").Find(&trades)
	fmt.Printf("  %d trade(s)\n", len(trades))
	byMode := map[string]int{}
	bySide := map[string]int{}
	var maxNotional float64
	var maxNotionalDesc string
	for _, t := range trades {
		byMode[t.Mode]++
		bySide[t.Side]++
		notional := t.Qty * t.Price
		if notional > maxNotional {
			maxNotional = notional
			maxNotionalDesc = fmt.Sprintf("%s %s %.0f@%.2f = Rs.%.2f (user %s, %s)",
				t.Side, t.Symbol, t.Qty, t.Price, notional, t.UserID, t.ExecutedAt.In(ist).Format("01-02 15:04"))
		}
	}
	fmt.Printf("  by mode: %v\n", byMode)
	fmt.Printf("  by side: %v\n", bySide)
	if len(trades) > 0 {
		fmt.Printf("  largest single fill by notional: %s\n", maxNotionalDesc)
	}

	section("Orders -- rejected/errored")
	var badOrders []models.Order
	database.DB.Where("created_at >= ? AND status IN ?", since, []string{"rejected", "error"}).
		Order("created_at asc").Find(&badOrders)
	fmt.Printf("  %d rejected/errored order(s)\n", len(badOrders))
	reasonCounts := map[string]int{}
	for _, o := range badOrders {
		reasonCounts[o.Reason]++
	}
	for reason, count := range reasonCounts {
		short := reason
		if len(short) > 100 {
			short = short[:100] + "..."
		}
		fmt.Printf("  x%d: %s\n", count, short)
	}

	section("Risk events -- warning/critical severity only")
	var riskEvents []models.RiskEvent
	database.DB.Where("created_at >= ? AND severity IN ?", since, []string{"warning", "critical"}).
		Order("created_at asc").Find(&riskEvents)
	fmt.Printf("  %d warning/critical risk event(s)\n", len(riskEvents))
	kindCounts := map[string]int{}
	for _, r := range riskEvents {
		kindCounts[r.Kind+"/"+r.Decision]++
	}
	for k, c := range kindCounts {
		fmt.Printf("  x%d: %s\n", c, k)
	}

	section("Funding-halt transitions (engine.applyEntryHalt) -- verifies today's fix")
	var fundingEvents []models.RiskEvent
	database.DB.Where("created_at >= ? AND kind = ?", since, "FundingGate").
		Order("created_at asc").Find(&fundingEvents)
	fmt.Printf("  %d funding gate transition(s)\n", len(fundingEvents))
	haltCount, resumeCount := 0, 0
	for _, r := range fundingEvents {
		if r.Decision == "halted" {
			haltCount++
		}
		if r.Decision == "resumed" {
			resumeCount++
		}
	}
	fmt.Printf("  halted: %d, resumed: %d\n", haltCount, resumeCount)

	section("KYC submissions/reviews")
	var kycLogs []models.AuditLog
	database.DB.Where("created_at >= ? AND action LIKE ?", since, "admin.kyc%").Order("created_at asc").Find(&kycLogs)
	fmt.Printf("  %d admin KYC review(s)\n", len(kycLogs))
	var kycSubmitted int64
	database.DB.Model(&models.Profile{}).Where("kyc_submitted_at >= ?", since).Count(&kycSubmitted)
	fmt.Printf("  %d self-service KYC submission(s)\n", kycSubmitted)

	section("Waitlist signups (early-access gate, if it fired at all)")
	var waitlist []models.WaitlistSignup
	database.DB.Where("last_attempt_at >= ?", since).Order("last_attempt_at asc").Find(&waitlist)
	fmt.Printf("  %d signup/attempt row(s) touched in window\n", len(waitlist))
	for _, w := range waitlist {
		fmt.Printf("  %s source=%s attempts=%d last=%s\n", w.Email, w.Source, w.AttemptCount, w.LastAttemptAt.In(ist).Format("01-02 15:04"))
	}

	section("All other audit_log actions in window (catch-all)")
	var allLogs []models.AuditLog
	database.DB.Where("created_at >= ?", since).Find(&allLogs)
	actionCounts := map[string]int{}
	for _, l := range allLogs {
		actionCounts[l.Action]++
	}
	for action, count := range actionCounts {
		fmt.Printf("  x%d: %s\n", count, action)
	}

	fmt.Println("\n=== end of report ===")
}

func section(title string) {
	fmt.Println(strings.Repeat("-", 4) + " " + title)
}
