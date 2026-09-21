package handlers

import (
	"bytes"
	"encoding/csv"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/backtest"
	"flowtrade/internal/billing/razorpay"
	"flowtrade/internal/broker"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/kyc/cashfree"
	"flowtrade/internal/kyc/persona"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type AdminHandler struct{}

// processStartedAt is set once, at package init, so GetSystemStats can
// report real backend uptime rather than a fabricated number.
var processStartedAt = time.Now()

func (h *AdminHandler) GetDashboard(c *gin.Context) {
	var totalUsers int64
	var activeAutomations int64
	var totalTrades int64

	database.DB.Model(&models.Profile{}).Count(&totalUsers)
	// "Active" means still evaluated by the engine -- running OR suspended
	// (see models.Automation.IsEvaluated's own doc comment: a suspended
	// automation is halted from new entries but still ticked so it can
	// exit). Counting "running" alone understated this whenever any
	// automation was Risk-Engine-suspended, which is exactly the state an
	// admin dashboard should not be blind to. Found 2026-09-21.
	database.DB.Model(&models.Automation{}).
		Where("status IN ?", []string{models.AutomationRunning, models.AutomationSuspended}).
		Count(&activeAutomations)
	database.DB.Model(&models.Trade{}).Count(&totalTrades)

	c.JSON(http.StatusOK, gin.H{
		"users":       totalUsers,
		"automations": activeAutomations,
		"trades":      totalTrades,
	})
}

// GetAutomations returns the most recent automations across every user --
// admin-only (see routes.go's RequireRole("admin") on this group), unlike
// AutomationHandler.GetAll which scopes to the caller. Optional ?user_id=
// scopes to one user -- see SearchUsers, the customer-lookup screen this
// feeds.
func (h *AdminHandler) GetAutomations(c *gin.Context) {
	query := database.DB.Preload("Strategy").Order("started_at desc")
	scopedToOneUser := c.Query("user_id") != ""
	if scopedToOneUser {
		query = query.Where("user_id = ?", c.Query("user_id")).Limit(200)
	} else {
		query = query.Limit(100)
	}
	var automations []models.Automation
	if err := query.Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch automations"})
		return
	}
	// Unscoped (no ?user_id=) is the platform-wide Automations tab -- a
	// browse-all-users surface, the same kind GetStrategyPnL's comment
	// above explains. Scoped TO one user_id is the Customers tab's
	// drill-down into an already-identified account (e.g. deciding whether
	// to restrict it) -- a real strategy name is exactly what that review
	// needs, so it's left alone there.
	if !scopedToOneUser {
		for i := range automations {
			if automations[i].Strategy.ID != uuid.Nil && !automations[i].Strategy.IsPublic {
				automations[i].Strategy.Name = "Private blend"
			}
		}
	}
	c.JSON(http.StatusOK, automations)
}

// GetTrades returns the most recent trades across every user -- admin-only.
// Optional ?user_id= scopes to one user.
func (h *AdminHandler) GetTrades(c *gin.Context) {
	query := database.DB.Order("executed_at desc")
	if userID := c.Query("user_id"); userID != "" {
		query = query.Where("user_id = ?", userID).Limit(200)
	} else {
		query = query.Limit(100)
	}
	var trades []models.Trade
	if err := query.Find(&trades).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch trades"})
		return
	}
	c.JSON(http.StatusOK, trades)
}

// StrategyPnL is one marketplace strategy's aggregate performance across
// EVERY user who has ever deployed it -- the admin view of how a strategy
// actually performs in the hands of real users, as distinct from its own
// backtest numbers (Strategy.Stats).
type StrategyPnL struct {
	StrategyID      uuid.UUID `json:"strategy_id"`
	Name            string    `json:"name"`
	NumUsers        int       `json:"num_users"`
	NumAutomations  int       `json:"num_automations"`
	NumRunning      int       `json:"num_running"`
	TotalCapital    float64   `json:"total_capital"`
	DeployedCapital float64   `json:"deployed_capital"`
	RealizedPnL     float64   `json:"realized_pnl"`
	UnrealizedPnL   float64   `json:"unrealized_pnl"`
	TotalPnL        float64   `json:"total_pnl"`
}

// GetStrategyPnL aggregates realized + unrealized P&L, deployed capital, and
// adoption stats for every marketplace strategy, combined across every user
// who has ever deployed it -- admin-only. Same building blocks
// AutomationHandler.GetPnL uses per-user (Trade.PnL grouped by
// automation_id for the realized leg, risk.HeldLots marked to market for the
// unrealized one), just aggregated across every automation on the platform
// and grouped by strategy_id instead of scoped to one caller.
func (h *AdminHandler) GetStrategyPnL(c *gin.Context) {
	var strategies []models.Strategy
	if err := database.DB.Order("name asc").Find(&strategies).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch strategies"})
		return
	}

	var automations []models.Automation
	if err := database.DB.Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch automations"})
		return
	}
	automationsByStrategy := map[uuid.UUID][]models.Automation{}
	for _, a := range automations {
		automationsByStrategy[a.StrategyID] = append(automationsByStrategy[a.StrategyID], a)
	}

	type realizedRow struct {
		AutomationID uuid.UUID
		Sum          float64
	}
	var realizedRows []realizedRow
	database.DB.Model(&models.Trade{}).
		Select("automation_id, SUM(pn_l) AS sum").
		Where("automation_id IS NOT NULL").
		Group("automation_id").
		Scan(&realizedRows)
	realizedByAutomation := make(map[uuid.UUID]float64, len(realizedRows))
	for _, r := range realizedRows {
		realizedByAutomation[r.AutomationID] = r.Sum
	}

	// One HeldLots reconstruction per automation across the whole platform,
	// then a single batched quote fetch across every symbol any of them
	// hold, rather than a price lookup per symbol per automation.
	lotsByAutomation := make(map[uuid.UUID]map[string]risk.HeldLot, len(automations))
	symbolSet := map[string]bool{}
	for _, a := range automations {
		lots := risk.HeldLots(a.ID)
		lotsByAutomation[a.ID] = lots
		for symbol := range lots {
			symbolSet[symbol] = true
		}
	}
	symbols := make([]string, 0, len(symbolSet))
	for s := range symbolSet {
		symbols = append(symbols, s)
	}
	// See automation.go's GetPnL for why this resolves through FeedSymbol --
	// same bug, same fix, this is just the platform-wide aggregation of it.
	feedSymbols := make([]string, len(symbols))
	for i, s := range symbols {
		feedSymbols[i] = marketdata.ResolveFeedSymbol(s)
	}
	quotes := map[string]livemarket.Quote{}
	if len(symbols) > 0 {
		if q, err := livemarket.Svc.Quotes(c.Request.Context(), feedSymbols); err == nil {
			for i, s := range symbols {
				quotes[s] = q[feedSymbols[i]]
			}
		}
	}

	out := make([]StrategyPnL, 0, len(strategies))
	for _, s := range strategies {
		autos := automationsByStrategy[s.ID]
		userSet := map[uuid.UUID]bool{}
		var totalCapital, deployedCapital, realized, unrealized float64
		numRunning := 0
		for _, a := range autos {
			userSet[a.UserID] = true
			totalCapital += a.Capital
			// "Active" (still evaluated by the engine) is running OR
			// suspended -- see models.Automation.IsEvaluated's own doc
			// comment. Counting "running" alone understated how many of a
			// strategy's deployments were actually live whenever any were
			// Risk-Engine-suspended (still ticking, exit-only). Found
			// 2026-09-21; NumRunning kept as the JSON field name (frontend
			// already reads it), but the value now matches IsEvaluated.
			if a.IsEvaluated() {
				numRunning++
			}
			realized += realizedByAutomation[a.ID]
			for symbol, lot := range lotsByAutomation[a.ID] {
				price := lot.AvgBuyPrice
				// Held at cost rather than trusting a synthetic (no real
				// upstream price available) quote -- see GetPnL's identical
				// comment.
				if q, ok := quotes[symbol]; ok && q.Price > 0 && q.Source != "synthetic" {
					price = q.Price
				}
				unrealized += (price - lot.AvgBuyPrice) * lot.Qty
				deployedCapital += lot.CostBasis()
			}
		}
		// This table is platform-wide by design -- there's no user_id scope
		// to narrow it the way GetAutomations below has -- so it's a browse/
		// discovery surface, not a targeted investigation of one already-
		// identified user. A private blend's owner-chosen name is exactly
		// the kind of thing strategyVisibleTo already keeps from every other
		// user on the marketplace; this leaderboard bypassed that (it reads
		// straight from the strategies table with no is_public filter) and
		// was how another user's private blend name first surfaced here.
		// The numbers stay real regardless -- P&L/capital/adoption across
		// the whole platform is exactly what this table exists to show, and
		// hiding those wouldn't protect the same thing masking the name
		// does.
		name := s.Name
		if !s.IsPublic {
			name = "Private blend"
		}
		out = append(out, StrategyPnL{
			StrategyID: s.ID, Name: name,
			NumUsers: len(userSet), NumAutomations: len(autos), NumRunning: numRunning,
			TotalCapital: totalCapital, DeployedCapital: deployedCapital,
			RealizedPnL: realized, UnrealizedPnL: unrealized, TotalPnL: realized + unrealized,
		})
	}

	c.JSON(http.StatusOK, out)
}

// GetBrokerConnections returns every broker connection across every user --
// admin-only, for operational visibility into broker connectivity health.
// Optional ?user_id= scopes to one user -- this is also how the customer
// detail screen finds a userId to pass to FlattenHandler.FlattenAll, since
// that endpoint takes a userId directly and has no connection-picker of its
// own.
func (h *AdminHandler) GetBrokerConnections(c *gin.Context) {
	query := database.DB.Order("connected_at desc")
	if userID := c.Query("user_id"); userID != "" {
		query = query.Where("user_id = ?", userID)
	} else {
		query = query.Limit(200)
	}
	var brokers []models.BrokerConnection
	if err := query.Find(&brokers).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch broker connections"})
		return
	}
	c.JSON(http.StatusOK, brokers)
}

// GetRiskEvents returns the most recent risk events across every user --
// admin-only. Optional ?user_id= scopes to one user.
func (h *AdminHandler) GetRiskEvents(c *gin.Context) {
	query := database.DB.Order("created_at desc")
	if userID := c.Query("user_id"); userID != "" {
		query = query.Where("user_id = ?", userID).Limit(100)
	} else {
		query = query.Limit(50)
	}
	var events []models.RiskEvent
	if err := query.Find(&events).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch risk events"})
		return
	}
	c.JSON(http.StatusOK, events)
}

// AdminUserSummary is one row of a customer search result. Deliberately
// carries a masked PAN status only (Profile.KYCSubmitted/PANMask are already
// how PortfolioHandler and KYCHandler expose this to a user about their own
// data) -- never the underlying encrypted PAN/DOB, which no admin endpoint
// anywhere in this codebase decrypts and returns. Email is NOT masked: an
// operator doing support needs it to confirm they have the right person, and
// it's the only search key this endpoint offers.
type AdminUserSummary struct {
	ID         uuid.UUID `json:"id"`
	Email      string    `json:"email"`
	FullName   string    `json:"full_name"`
	KYCStatus  string    `json:"kyc_status"`
	Role       string    `json:"role"`
	MFAEnabled bool      `json:"mfa_enabled"`
	CreatedAt  time.Time `json:"created_at"`
	// AdminScopes is only ever populated when Role == "admin" -- see
	// SearchUsers. nil for a regular user, since the concept doesn't apply.
	AdminScopes []string `json:"admin_scopes,omitempty"`
}

// SearchUsers is the customer-lookup screen's backing endpoint (SPEC.md's
// SVC-AO-03 Customer Management -- "read-mostly lookup, sensitive fields
// masked"). Previously there was no way for an admin to find a user's ID at
// all short of querying the database directly, which made
// FlattenHandler.FlattenAll -- described in its own doc comment as "the
// single most consequential endpoint in this codebase" -- unreachable from
// the UI: it takes a userId directly and nothing anywhere let an operator
// obtain one.
//
// Matches on email substring only (case-insensitive) -- the one identifier a
// support conversation reliably starts with. Requires at least 3 characters
// so a single keystroke doesn't scan the whole users table on every request.
// An empty q skips the filter entirely and just returns the most recent
// signups -- the tab's default view (no query typed yet) used to show
// nothing at all, so there was no way to browse new signups without already
// knowing an email to search for.
func (h *AdminHandler) SearchUsers(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q != "" && len(q) < 3 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "q must be at least 3 characters"})
		return
	}

	query := database.DB.Table("users").
		Select(`users.id, users.email,
		        COALESCE(profiles.full_name, '') AS full_name,
		        COALESCE(profiles.kyc_status, 'pending') AS kyc_status,
		        users.mfa_enabled, users.created_at,
		        COALESCE(user_roles.role, 'user') AS role`).
		Joins("LEFT JOIN profiles ON profiles.id = users.id").
		// Filtered to the coarse role rows only ('user'/'admin', mutually
		// exclusive per account -- promotion UPDATEs this row rather than
		// inserting a second one). Without the filter, an admin who also
		// holds one or more granular scope rows (models.AdminScopes) would
		// join once per row and come back as duplicate entries here.
		Joins("LEFT JOIN user_roles ON user_roles.user_id = users.id AND user_roles.role IN ('user', 'admin')")
	if q != "" {
		query = query.Where("users.email ILIKE ?", "%"+q+"%")
	}

	var rows []AdminUserSummary
	err := query.
		Order("users.created_at DESC").
		Limit(25).
		Scan(&rows).Error
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to search users"})
		return
	}

	for i := range rows {
		if rows[i].Role != "admin" {
			continue
		}
		var scopeRows []models.UserRole
		database.DB.Where("user_id = ? AND role IN ?", rows[i].ID, models.AdminScopes).Find(&scopeRows)
		scopes := make([]string, 0, len(scopeRows))
		for _, r := range scopeRows {
			scopes = append(scopes, r.Role)
		}
		rows[i].AdminScopes = scopes
	}

	c.JSON(http.StatusOK, rows)
}

// GetSystemStats backs the admin System tab. Every value here is read from
// either this process's own runtime (Go's runtime/database.sql stats) or a
// real DB query -- the tab used to render six hardcoded numbers
// ("CPU (simulated)": "23%", "Feature flags": "6 active", ...) that were
// never wired to anything. There's no CPU-usage API available from within
// the Go process itself without a platform-specific syscall, and this app
// has no feature-flag system at all, so both of those tiles are replaced
// rather than faked; every field below is genuinely measured.
func (h *AdminHandler) GetSystemStats(c *gin.Context) {
	var pendingOrders int64
	var rejected24h int64
	since := time.Now().Add(-24 * time.Hour)
	database.DB.Model(&models.Order{}).Where("status = ?", "pending").Count(&pendingOrders)
	database.DB.Model(&models.Order{}).Where("status = ? AND created_at >= ?", "rejected", since).Count(&rejected24h)

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	var dbOpen, dbIdle int
	if sqlDB, err := database.DB.DB(); err == nil && sqlDB != nil {
		stats := sqlDB.Stats()
		dbOpen, dbIdle = stats.OpenConnections, stats.Idle
	}

	marketOpen, marketReason := risk.IsMarketOpen(time.Now())
	if marketOpen {
		// Matches risk.IsMarketOpen's own closed-market string: 9:15 AM open,
		// 3:35 PM close (the 2026-08-03 Closing Auction Session change).
		marketReason = "NSE session open (9:15 AM-3:35 PM IST, Mon-Fri)"
	}

	c.JSON(http.StatusOK, gin.H{
		"uptime_seconds":      int(time.Since(processStartedAt).Seconds()),
		"memory_alloc_mb":     float64(mem.Alloc) / 1024 / 1024,
		"goroutines":          runtime.NumGoroutine(),
		"db_open_connections": dbOpen,
		"db_idle_connections": dbIdle,
		"orders_pending":      pendingOrders,
		"orders_rejected_24h": rejected24h,
		"market_open":         marketOpen,
		"market_status":       marketReason,
		"engine_tick_seconds": 8,
		"static_ip_confirmed": config.AppConfig.StaticIPConfirmed,
		"integrations":        integrationStatus(),
	})
}

// configuredChecker is every "ready but not activated" integration
// client's own Configured() method (motilaloswal.Client, upstox.Client,
// razorpay.Client, cashfree.Client, persona.Client -- see each one's own
// doc comment), asserted against here rather than duplicated: FT-01's
// whole failure mode was config-reading logic drifting out of sync with
// what these clients actually check, and re-deriving "is Motilal
// configured" from raw config fields here would risk the exact same
// drift the second either side changes.
type configuredChecker interface{ Configured() bool }

// brokerConfigured reports whether the registered broker.Broker for code
// also implements configuredChecker and reports itself configured. False
// for a broker that isn't registered at all, or whose adapter (a
// simulated stub, see broker.RegisterStubs) has no real Configured()
// notion in the first place -- both cases correctly read as "not a real,
// vendor-configured integration."
func brokerConfigured(code string) bool {
	b, ok := broker.Get(code)
	if !ok {
		return false
	}
	cc, ok := b.(configuredChecker)
	return ok && cc.Configured()
}

// integrationStatus answers the question W2-03/FT-01 exists for: which of
// this app's "ready but not activated" third-party integrations actually
// have real credentials set, right now, in THIS running process -- so a
// silently-broken env var binding (see config.bindAllConfigEnvVars' own
// history) or a simply-forgotten setup step shows up on the admin System
// tab instead of only being discoverable by an integration failing at the
// exact moment a customer needed it.
func integrationStatus() gin.H {
	return gin.H{
		"motilal_oswal": brokerConfigured("motilal_oswal"),
		"upstox":        brokerConfigured("upstox"),
		"persona":       persona.Svc != nil && persona.Svc.Configured(),
		"cashfree":      cashfree.Svc != nil && cashfree.Svc.Configured(),
		"razorpay":      razorpay.Svc != nil && razorpay.Svc.Configured(),
		// Email has no Configured() client of its own (see
		// handlers.sendAuthLink) -- either path being set is what
		// alerts.SendEmail itself checks before no-op'ing.
		"email": config.AppConfig.SMTPHost != "" || config.AppConfig.BrevoAPIKey != "",
	}
}

// HaltAutomations pauses every running automation across every user -- the
// platform-wide emergency stop.
//
// Now audited. This is the single most consequential button in the admin
// panel (it stops trading for every customer at once) and it previously left
// no record whatsoever of who pressed it or when.
func (h *AdminHandler) HaltAutomations(c *gin.Context) {
	var affected []models.Automation
	database.DB.Select("id", "user_id").
		Where("status IN ?", []string{models.AutomationRunning, models.AutomationSuspended}).
		Find(&affected)

	now := time.Now()
	// Deliberately does NOT touch suspended_reason. An automation swept in
	// here from "suspended" (a real drawdown breach the Risk Engine
	// recorded) used to have that reason blanked as part of this update --
	// losing the record of WHY it was suspended for as long as the platform
	// halt lasted, and ResumeAutomations below returns it straight to
	// "running" with no way to tell it apart from one that was simply
	// running normally when the halt hit. Leaving the column alone preserves
	// that explanation through the halt/resume cycle; an automation that was
	// never suspended already has it empty, so this changes nothing for that
	// case.
	res := database.DB.Model(&models.Automation{}).
		Where("status IN ?", []string{models.AutomationRunning, models.AutomationSuspended}).
		Updates(map[string]any{
			"status":             models.AutomationPaused,
			"halted_by_admin_at": now,
		})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to halt automations"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminHaltAutomations, TargetType: "automation", TargetID: "all",
		Summary: fmt.Sprintf("platform-wide halt: %d automation(s) paused", res.RowsAffected),
		After:   map[string]any{"paused_count": res.RowsAffected},
	})

	// Tell the affected users. A platform-wide halt stops their strategies
	// through no action of their own; discovering that from a silently grey
	// status badge is not acceptable.
	notified := map[uuid.UUID]bool{}
	for _, a := range affected {
		if notified[a.UserID] {
			continue
		}
		notified[a.UserID] = true
		notify.Create(a.UserID, "automation_paused",
			"Your automations have been paused by FlowTrade",
			"A platform-wide pause was applied by an administrator. Your positions are untouched. You can resume your automations from the Automations page once the notice is lifted.", "")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "paused": res.RowsAffected})
}

// ResumeAutomations reverses a platform-wide halt: every automation this
// admin group's own HaltAutomations paused (marked via HaltedByAdminAt), and
// only those -- an automation a user paused themselves is left exactly as
// they left it. Before this there was no bulk undo at all: halting 500
// automations meant resuming them one at a time, on each affected user's own
// Automations page, with no admin-side way to lift the halt in bulk.
func (h *AdminHandler) ResumeAutomations(c *gin.Context) {
	var affected []models.Automation
	database.DB.Select("id", "user_id").
		Where("status = ? AND halted_by_admin_at IS NOT NULL", models.AutomationPaused).
		Find(&affected)

	// Clears suspended_reason on the way back to "running", same as a user's
	// own UpdateStatus resume does -- see this function's own doc comment on
	// why HaltAutomations no longer blanks it going IN: the field is meant to
	// explain a CURRENT "suspended" status, and now that it survives the
	// halt, it needs clearing here instead, once the automation is actually
	// back to running, or it would linger as stale text nothing point to
	// anymore.
	res := database.DB.Model(&models.Automation{}).
		Where("status = ? AND halted_by_admin_at IS NOT NULL", models.AutomationPaused).
		Updates(map[string]any{
			"status":             models.AutomationRunning,
			"halted_by_admin_at": nil,
			"suspended_reason":   "",
		})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resume automations"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminResumeAutomations, TargetType: "automation", TargetID: "all",
		Summary: fmt.Sprintf("platform-wide halt lifted: %d automation(s) resumed", res.RowsAffected),
		After:   map[string]any{"resumed_count": res.RowsAffected},
	})

	notified := map[uuid.UUID]bool{}
	for _, a := range affected {
		if notified[a.UserID] {
			continue
		}
		notified[a.UserID] = true
		notify.Create(a.UserID, "automation_resumed",
			"Your automations have been resumed",
			"The platform-wide pause has been lifted by an administrator. Your automations are evaluating again.", "")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "resumed": res.RowsAffected})
}

// HaltUserAutomations is HaltAutomations scoped to one user -- an operator
// tool for a single account under review, rather than the platform-wide
// emergency stop. Same HaltedByAdminAt marker and the same
// suspended_reason-preserving behavior, just filtered to one user_id.
func (h *AdminHandler) HaltUserAutomations(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	res := database.DB.Model(&models.Automation{}).
		Where("user_id = ? AND status IN ?", userID, []string{models.AutomationRunning, models.AutomationSuspended}).
		Updates(map[string]any{
			"status":             models.AutomationPaused,
			"halted_by_admin_at": time.Now(),
		})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to halt this user's automations"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminHaltUser, TargetType: "user", TargetID: userID.String(),
		Summary: fmt.Sprintf("automations halted for user %s: %d paused", userID, res.RowsAffected),
		After:   map[string]any{"paused_count": res.RowsAffected},
	})

	if res.RowsAffected > 0 {
		notify.Create(userID, "automation_paused",
			"Your automations have been paused by FlowTrade",
			"An administrator paused your automations. Your positions are untouched. You can resume from the Automations page once the notice is lifted.", "")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "paused": res.RowsAffected})
}

// ResumeUserAutomations reverses HaltUserAutomations: every automation this
// admin group's own halt paused for this user (marked via HaltedByAdminAt),
// and only those.
func (h *AdminHandler) ResumeUserAutomations(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	res := database.DB.Model(&models.Automation{}).
		Where("user_id = ? AND status = ? AND halted_by_admin_at IS NOT NULL", userID, models.AutomationPaused).
		Updates(map[string]any{
			"status":             models.AutomationRunning,
			"halted_by_admin_at": nil,
			"suspended_reason":   "",
		})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resume this user's automations"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminResumeUser, TargetType: "user", TargetID: userID.String(),
		Summary: fmt.Sprintf("automations resumed for user %s: %d resumed", userID, res.RowsAffected),
		After:   map[string]any{"resumed_count": res.RowsAffected},
	})

	if res.RowsAffected > 0 {
		notify.Create(userID, "automation_resumed",
			"Your automations have been resumed",
			"An administrator lifted the pause on your automations. They're evaluating again.", "")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "resumed": res.RowsAffected})
}

var validRestrictionKinds = map[string]bool{
	models.RestrictionManualTradingBlocked: true,
	models.RestrictionDeploymentsBlocked:   true,
}

type ImposeRestrictionRequest struct {
	Kind   string `json:"kind" binding:"required"`
	Reason string `json:"reason" binding:"required"`
}

// ListUserRestrictions returns every restriction ever imposed on one user,
// most recent first -- active ones (LiftedAt nil) and lifted ones alike, so
// the customer detail screen can show the full history, not just the
// current state.
func (h *AdminHandler) ListUserRestrictions(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	var rows []models.UserRestriction
	if err := database.DB.Where("user_id = ?", userID).Order("imposed_at desc").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch restrictions"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

// ImposeRestriction creates a new active restriction on a user's account.
// Refuses a duplicate active restriction of the same kind rather than
// creating a second one that a single lift-action couldn't tell apart from
// the first -- lift the existing one first if the reason has changed.
func (h *AdminHandler) ImposeRestriction(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	var req ImposeRestrictionRequest
	if !bindJSON(c, &req) {
		return
	}
	if !validRestrictionKinds[req.Kind] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "kind must be \"manual_trading_blocked\" or \"deployments_blocked\""})
		return
	}
	if blocked, _ := activeRestriction(userID, req.Kind); blocked {
		c.JSON(http.StatusConflict, gin.H{"error": "this user already has an active restriction of this kind -- lift it first to change the reason"})
		return
	}

	var actorID uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		actorID, _ = v.(uuid.UUID)
	}

	restriction := models.UserRestriction{
		ID: uuid.New(), UserID: userID, Kind: req.Kind, Reason: req.Reason,
		ImposedBy: actorID,
	}
	if err := database.DB.Create(&restriction).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to impose restriction"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminRestrictionImpose, TargetType: "user", TargetID: userID.String(),
		Summary: fmt.Sprintf("restriction imposed on user %s: %s", userID, req.Kind),
		After:   map[string]any{"kind": req.Kind, "reason": req.Reason},
	})
	notify.Create(userID, "account_restricted",
		"An account restriction was applied",
		fmt.Sprintf("%s. Contact support if you believe this is a mistake.", req.Reason), "")

	c.JSON(http.StatusCreated, restriction)
}

// LiftRestriction reverses one restriction by ID. Idempotent-ish: lifting an
// already-lifted restriction 404s rather than silently succeeding a second
// time, since a second lift would overwrite who/when the FIRST lift happened.
func (h *AdminHandler) LiftRestriction(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid restriction id"})
		return
	}
	var restriction models.UserRestriction
	if err := database.DB.Where("id = ? AND lifted_at IS NULL", id).First(&restriction).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no active restriction with this id"})
		return
	}

	var actorID uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		actorID, _ = v.(uuid.UUID)
	}
	now := time.Now()
	restriction.LiftedBy = &actorID
	restriction.LiftedAt = &now
	if err := database.DB.Save(&restriction).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to lift restriction"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminRestrictionLift, TargetType: "user", TargetID: restriction.UserID.String(),
		Summary: fmt.Sprintf("restriction lifted for user %s: %s", restriction.UserID, restriction.Kind),
		Before:  map[string]any{"kind": restriction.Kind, "reason": restriction.Reason},
	})
	notify.Create(restriction.UserID, "account_restriction_lifted",
		"An account restriction was lifted",
		fmt.Sprintf("The restriction imposed on %s has been lifted.", restriction.ImposedAt.Format("2 Jan 2006")), "")

	c.JSON(http.StatusOK, restriction)
}

// ListAlerts backs the admin Alerts tab -- SPEC.md's Phase 1 "basic
// incident/alert flow". ?unacknowledged=true scopes to alerts still needing
// action; omitted, returns everything (acknowledged included) so history is
// still reviewable. Optional ?user_id= scopes to one customer, same
// convention as every other admin list endpoint.
func (h *AdminHandler) ListAlerts(c *gin.Context) {
	query := database.DB.Order("created_at desc").Limit(200)
	if c.Query("unacknowledged") == "true" {
		query = query.Where("acknowledged_at IS NULL")
	}
	if userID := c.Query("user_id"); userID != "" {
		query = query.Where("user_id = ?", userID)
	}
	var alerts []models.OpsAlert
	if err := query.Find(&alerts).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch alerts"})
		return
	}
	c.JSON(http.StatusOK, alerts)
}

type AcknowledgeAlertRequest struct {
	Note string `json:"note"`
}

// AcknowledgeAlert records that an admin has seen and dealt with one alert.
// Refuses a re-acknowledge of an already-acknowledged alert for the same
// reason LiftRestriction refuses a double-lift: a second write would
// overwrite who/when it was FIRST handled.
func (h *AdminHandler) AcknowledgeAlert(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid alert id"})
		return
	}
	var req AcknowledgeAlertRequest
	// Note is optional -- ShouldBindJSON on an empty body is fine, only a
	// malformed one should reject.
	_ = c.ShouldBindJSON(&req)

	var alert models.OpsAlert
	if err := database.DB.Where("id = ? AND acknowledged_at IS NULL", id).First(&alert).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no unacknowledged alert with this id"})
		return
	}

	var actorID uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		actorID, _ = v.(uuid.UUID)
	}
	now := time.Now()
	alert.AcknowledgedBy = &actorID
	alert.AcknowledgedAt = &now
	alert.AcknowledgedNote = req.Note
	if err := database.DB.Save(&alert).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to acknowledge alert"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminAlertAcknowledge, TargetType: "ops_alert", TargetID: alert.ID.String(),
		Summary: fmt.Sprintf("alert acknowledged: %s", alert.Title),
		After:   map[string]any{"note": req.Note},
	})

	c.JSON(http.StatusOK, alert)
}

// RaiseTestAlert creates a synthetic, platform-wide (UserID nil) alert with
// no real operational meaning -- the deliberate way to verify the alert +
// acknowledgment flow actually works end to end, without waiting for a real
// drawdown breach to test it against.
func (h *AdminHandler) RaiseTestAlert(c *gin.Context) {
	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityInfo, Source: models.AlertSourceManualTest,
		Title: "Test alert",
		Body:  fmt.Sprintf("Manually raised at %s to verify the alert flow. Safe to acknowledge.", time.Now().Format("15:04:05 MST on 2 Jan 2006")),
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to raise test alert"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminAlertTestRaised, TargetType: "ops_alert", TargetID: alert.ID.String(),
		Summary: "test alert raised",
	})

	c.JSON(http.StatusCreated, alert)
}

// RecomputeBacktests triggers the canonical backtest sweep (see
// backtest.Scheduler) immediately, in the background, rather than waiting
// for the next scheduled run -- useful right after the tracked universe
// changes, or to backfill the marketplace the first time this ships.
//
// Runs async and returns 202 immediately: 22 strategies backtested over the
// full ~500-symbol universe with walk-forward windowing is real CPU, easily
// past a typical HTTP proxy timeout if run synchronously. The sweep raises
// an OpsAlert on completion (see backtest.Scheduler.sweep) so the admin who
// triggered it hears back without polling.
func (h *AdminHandler) RecomputeBacktests(c *gin.Context) {
	backtest.TriggerNow()

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminBacktestRecompute, TargetType: "strategy", TargetID: "all",
		Summary: "admin triggered an immediate canonical backtest sweep",
	})

	c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "Backtest sweep started -- an alert will appear on the Alerts tab when it finishes."})
}

type FileSEBIRegistrationRequest struct {
	Status             string `json:"status" binding:"required,oneof=pending registered"`
	RegistrationNumber string `json:"registration_number"`
	DocumentReference  string `json:"document_reference"`
	Notes              string `json:"notes"`
}

// FileSEBIRegistration records a new filing for a strategy's SEBI
// algo-registration -- an operator attestation, not a verified fact (see
// models.SEBIRegistration's own doc comment), but a real enforcement gate:
// automation.go's Create refuses to deploy mode "live" for any strategy
// whose Strategy.SEBIRegistrationStatus isn't exactly "registered". Unlike
// the bare status string this replaces, every filing is its own row --
// who, when, under what registration number -- rather than an overwritable
// snapshot.
//
// Refuses a second filing while one is already active (registered or
// pending, not yet revoked) for the same reason ImposeRestriction refuses a
// duplicate: revoke the existing one first if the facts have changed,
// rather than creating a second row nothing can tell apart from the first.
func (h *AdminHandler) FileSEBIRegistration(c *gin.Context) {
	id := c.Param("id")

	var req FileSEBIRegistrationRequest
	if !bindJSON(c, &req) {
		return
	}

	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	var activeCount int64
	database.DB.Model(&models.SEBIRegistration{}).
		Where("strategy_id = ? AND revoked_at IS NULL", strategy.ID).Count(&activeCount)
	if activeCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "this strategy already has an active (non-revoked) SEBI filing -- revoke it first to file a new one"})
		return
	}

	var actorID uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		actorID, _ = v.(uuid.UUID)
	}

	registration := models.SEBIRegistration{
		ID: uuid.New(), StrategyID: strategy.ID, Status: req.Status,
		RegistrationNumber: req.RegistrationNumber, DocumentReference: req.DocumentReference,
		Notes: req.Notes, FiledBy: actorID,
	}
	previous := strategy.SEBIRegistrationStatus
	// One transaction, not two independent writes: automation.go's live
	// gate reads ONLY Strategy.SEBIRegistrationStatus (a deliberate
	// denormalized cache, see models.SEBIRegistration's own doc comment,
	// kept for a cheap read with no join on every live deployment) -- if
	// the filing row committed but this update didn't (a crash, a dropped
	// connection, anything between the two calls this replaced), the cache
	// would say "registered" for a strategy with no actual active filing,
	// and the live gate would trust it. Wrapping both in one transaction
	// makes that drift impossible: either the filing exists AND the cache
	// reflects it, or neither write happened at all.
	if err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&registration).Error; err != nil {
			return err
		}
		return tx.Model(&strategy).Update("sebi_registration_status", req.Status).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to file SEBI registration"})
		return
	}

	// Marking a strategy "registered" is one of the gates that lets it trade
	// real money (see automation.go's Create). Who filed it, and when, has
	// to be on the record.
	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminSEBIFile, TargetType: "strategy", TargetID: strategy.ID.String(),
		Summary: fmt.Sprintf("%s: SEBI registration filed, status %s -> %s (reg# %s)", strategy.Name, previous, req.Status, req.RegistrationNumber),
		Before:  map[string]any{"sebi_registration_status": previous},
		After:   map[string]any{"sebi_registration_status": req.Status, "registration_number": req.RegistrationNumber},
	})

	c.JSON(http.StatusCreated, registration)
}

type RevokeSEBIRegistrationRequest struct {
	Reason string `json:"reason" binding:"required"`
}

// RevokeSEBIRegistration ends the active filing for one strategy (id in the
// URL is the SEBIRegistration row's own ID, not the strategy's -- a
// strategy can have more than one over its lifetime). Strategy.
// SEBIRegistrationStatus goes to "revoked", not back to "unregistered" --
// deliberately distinct in the UI: a revoked registration means something
// happened, never-registered means nobody's gotten to it yet.
func (h *AdminHandler) RevokeSEBIRegistration(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid registration id"})
		return
	}
	var req RevokeSEBIRegistrationRequest
	if !bindJSON(c, &req) {
		return
	}

	var registration models.SEBIRegistration
	if err := database.DB.Where("id = ? AND revoked_at IS NULL", id).First(&registration).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no active SEBI registration with this id"})
		return
	}

	var actorID uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		actorID, _ = v.(uuid.UUID)
	}
	now := time.Now()
	registration.RevokedBy = &actorID
	registration.RevokedAt = &now
	registration.RevokedReason = req.Reason
	// One transaction, not two independent writes -- see
	// FileSEBIRegistration's identical reasoning, doubly important on this
	// path: a drift where the filing row shows revoked but the cache
	// automation.go's live gate actually reads still says "registered"
	// would let a strategy that should be BLOCKED from live trading keep
	// trading, the worse of the two possible drift directions.
	if err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&registration).Error; err != nil {
			return err
		}
		return tx.Model(&models.Strategy{}).Where("id = ?", registration.StrategyID).
			Update("sebi_registration_status", models.SEBIStrategyStatusRevoked).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to revoke SEBI registration"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminSEBIRevoke, TargetType: "strategy", TargetID: registration.StrategyID.String(),
		Summary: fmt.Sprintf("SEBI registration revoked: %s", req.Reason),
		Before:  map[string]any{"sebi_registration_status": registration.Status},
		After:   map[string]any{"sebi_registration_status": models.SEBIStrategyStatusRevoked},
	})

	c.JSON(http.StatusOK, registration)
}

// ListSEBIRegistrations returns every filing ever made for one strategy,
// most recent first -- active and revoked alike, so the admin console shows
// the full compliance history, not just the current state.
func (h *AdminHandler) ListSEBIRegistrations(c *gin.Context) {
	strategyID := c.Param("id")
	var rows []models.SEBIRegistration
	if err := database.DB.Where("strategy_id = ?", strategyID).Order("filed_at desc").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch SEBI registration history"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

type UpdateMinCapitalRequest struct {
	MinCapital float64 `json:"min_capital" binding:"required,gt=0"`
}

// UpdateMinCapital is a product default, not a regulatory or exchange floor
// (see the doc comment on models.Strategy.MinCapital's seed values) -- an
// admin lowering it doesn't reduce the strategy's percentage risk, only the
// absolute rupee minimum a user must commit to deploy it. Existing
// automations already running below the new value are unaffected: this only
// gates NEW deployments (see automation.go's Create, the only place
// MinCapital is read).
func (h *AdminHandler) UpdateMinCapital(c *gin.Context) {
	id := c.Param("id")

	var req UpdateMinCapitalRequest
	if !bindJSON(c, &req) {
		return
	}

	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	previous := strategy.MinCapital
	strategy.MinCapital = req.MinCapital
	if err := database.DB.Save(&strategy).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update minimum capital"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminMinCapital, TargetType: "strategy", TargetID: strategy.ID.String(),
		Summary: fmt.Sprintf("%s: minimum capital Rs.%.0f -> Rs.%.0f", strategy.Name, previous, req.MinCapital),
		Before:  map[string]any{"min_capital": previous},
		After:   map[string]any{"min_capital": req.MinCapital},
	})

	c.JSON(http.StatusOK, strategy)
}

// UpdateFuturesCapableRequest toggles Strategy.SupportsFutures.
type UpdateFuturesCapableRequest struct {
	Enabled bool `json:"enabled"`
}

// UpdateFuturesCapable marks a strategy eligible (or not) to run on NSE
// single-stock futures. Refuses to enable a strategy that isn't
// engine.SymbolScoped -- a fixed-sleeve or reference-series strategy has no
// meaning on single-stock futures. platform_admin scope + audited, same tier
// as UpdateMinCapital.
func (h *AdminHandler) UpdateFuturesCapable(c *gin.Context) {
	id := c.Param("id")
	var req UpdateFuturesCapableRequest
	if !bindJSON(c, &req) {
		return
	}

	var strategy models.Strategy
	if err := database.DB.Where("id = ?", id).First(&strategy).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	if req.Enabled && !engine.SymbolScoped(strategy.EngineKey) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": strategy.Name + " does not rank over a stock pool, so it cannot be run on single-stock futures."})
		return
	}

	previous := strategy.SupportsFutures
	if previous == req.Enabled {
		c.JSON(http.StatusOK, strategy)
		return
	}
	if err := database.DB.Model(&strategy).Update("supports_futures", req.Enabled).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update futures capability"})
		return
	}
	strategy.SupportsFutures = req.Enabled

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminFuturesCapable, TargetType: "strategy", TargetID: strategy.ID.String(),
		Summary: fmt.Sprintf("%s: futures-capable %v -> %v", strategy.Name, previous, req.Enabled),
		Before:  map[string]any{"supports_futures": previous},
		After:   map[string]any{"supports_futures": req.Enabled},
	})

	c.JSON(http.StatusOK, strategy)
}

// ListStrategyReports returns models.StrategyReport rows, defaulting to
// open ones only -- ?status=resolved (or =all) widens it. Read-only, so any
// admin scope can see the moderation queue, matching ListUserRestrictions'
// own tier.
func (h *AdminHandler) ListStrategyReports(c *gin.Context) {
	status := c.DefaultQuery("status", models.StrategyReportStatusOpen)

	q := database.DB.Order("created_at desc")
	if status != "all" {
		q = q.Where("status = ?", status)
	}
	var reports []models.StrategyReport
	if err := q.Find(&reports).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch strategy reports"})
		return
	}
	c.JSON(http.StatusOK, reports)
}

type ResolveStrategyReportRequest struct {
	Note      string `json:"note"`
	Unpublish bool   `json:"unpublish"`
}

// ResolveStrategyReport closes one open report, optionally unpublishing the
// reported strategy in the same action -- tradingOrHigher, the same tier as
// ImposeRestriction/LiftRestriction: a moderation decision, not a platform-
// wide financial-parameter change like min-capital or a feature flag.
// Deliberately lighter than RetireStrategies (strategy_retirement.go): this
// only flips IsPublic so the strategy stops appearing for NEW deployments --
// it does not stop automations already running it or force-sell positions,
// since a single report is grounds for hiding a listing, not for the same
// platform-wide wind-down RetireStrategies performs for a strategy an admin
// has already decided to pull entirely. An admin wanting that stronger
// action still has RetireStrategies available separately.
func (h *AdminHandler) ResolveStrategyReport(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid report id"})
		return
	}
	var req ResolveStrategyReportRequest
	if !bindJSON(c, &req) {
		return
	}

	var report models.StrategyReport
	if err := database.DB.Where("id = ? AND status = ?", id, models.StrategyReportStatusOpen).First(&report).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no open report with this id"})
		return
	}

	var actorID uuid.UUID
	if v, ok := c.Get("user_id"); ok {
		actorID, _ = v.(uuid.UUID)
	}
	now := time.Now()
	report.Status = models.StrategyReportStatusResolved
	report.ResolvedBy = &actorID
	report.ResolvedAt = &now
	report.ResolutionNote = req.Note
	report.Unpublished = req.Unpublish

	if req.Unpublish {
		if err := database.DB.Model(&models.Strategy{}).Where("id = ?", report.StrategyID).
			Update("is_public", false).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to unpublish strategy"})
			return
		}
	}
	if err := database.DB.Save(&report).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resolve report"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminStrategyReportResolve, TargetType: "strategy", TargetID: report.StrategyID.String(),
		Summary: fmt.Sprintf("strategy report resolved (unpublish=%v): %s", req.Unpublish, req.Note),
		Before:  map[string]any{"reason": report.Reason},
		After:   map[string]any{"note": req.Note, "unpublish": req.Unpublish},
	})

	c.JSON(http.StatusOK, report)
}

// auditLogListLimit/auditLogExportLimit bound how many rows one request can
// pull -- ListAuditLog is a paginated screen (a real admin reads maybe a
// couple hundred rows at a time), ExportAuditLog is a bulk "hand this to a
// regulator" action that still shouldn't be able to run away against a
// table that only ever grows (see CLAUDE.md's append-only rule -- nothing
// ever prunes AuditLog).
const (
	auditLogListLimit   = 200
	auditLogExportLimit = 50000
)

// auditLogFilters applies the query params ListAuditLog/ExportAuditLog
// share -- kept in one place so the two can never drift on what "the same
// filter" means between the screen an admin reads and the file they
// download from it. since/until are RFC3339; an unparsable or empty value
// for any filter is simply not applied (not an error) -- an admin browsing
// with no filters yet is not a malformed request.
func auditLogFilters(c *gin.Context) *gorm.DB {
	q := database.DB.Model(&models.AuditLog{}).Order("created_at desc")
	if v := c.Query("actor_user_id"); v != "" {
		q = q.Where("actor_user_id = ?", v)
	}
	if v := c.Query("action"); v != "" {
		q = q.Where("action = ?", v)
	}
	if v := c.Query("target_type"); v != "" {
		q = q.Where("target_type = ?", v)
	}
	if v := c.Query("target_id"); v != "" {
		q = q.Where("target_id = ?", v)
	}
	if v := c.Query("since"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			q = q.Where("created_at >= ?", t)
		}
	}
	if v := c.Query("until"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			q = q.Where("created_at <= ?", t)
		}
	}
	return q
}

// ListAuditLog is the Audit Center's paginated admin view -- SPEC.md's own
// `SVC-AO-11 Audit Center` item, never actually built until now: before
// this, audit.Record's rows accumulated with no way for an admin to read
// any of them back through the app at all. anyAdminScope, matching
// ListKYCSubmissions/ListUserRestrictions' tier -- read-only history, no
// ability to change anything.
func (h *AdminHandler) ListAuditLog(c *gin.Context) {
	var rows []models.AuditLog
	if err := auditLogFilters(c).Limit(auditLogListLimit).Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch audit log"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

// ExportAuditLog streams the same filtered rows as a CSV download -- the
// "a regulator asked for our audit trail for this period" path
// ListAuditLog's paginated screen can't serve. platformAdminOnly, not
// anyAdminScope: a bulk extract of every actor's IP address and every
// action's before/after state is materially more sensitive than paging
// through 200 rows at a time on screen, the same reasoning that already
// splits KYC's masked list view from anything closer to a raw export. The
// export itself is audit-logged -- "who pulled the audit trail and when"
// matters for the same reason everything else in this table does.
func (h *AdminHandler) ExportAuditLog(c *gin.Context) {
	var rows []models.AuditLog
	if err := auditLogFilters(c).Limit(auditLogExportLimit).Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch audit log"})
		return
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"id", "created_at", "actor_user_id", "actor_role", "action", "target_type", "target_id", "summary", "ip_address", "user_agent", "before", "after"})
	for _, r := range rows {
		actorID := ""
		if r.ActorUserID != nil {
			actorID = r.ActorUserID.String()
		}
		_ = w.Write([]string{
			r.ID.String(), r.CreatedAt.Format(time.RFC3339), actorID, r.ActorRole, r.Action,
			r.TargetType, r.TargetID, r.Summary, r.IPAddress, r.UserAgent, r.Before, r.After,
		})
	}
	w.Flush()

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminAuditLogExport, TargetType: "audit_log", TargetID: "",
		Summary: fmt.Sprintf("audit log exported: %d rows", len(rows)),
	})

	filename := fmt.Sprintf("flowtrade-audit-log-%s.csv", time.Now().Format("2006-01-02"))
	c.Header("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.Data(http.StatusOK, "text/csv", buf.Bytes())
}

// ListFeatureFlags returns every known flag (see internal/featureflags),
// alphabetical by key -- read-only, so any admin scope can see the current
// rollout state of every Phase 2 feature.
func (h *AdminHandler) ListFeatureFlags(c *gin.Context) {
	flags, err := featureflags.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch feature flags"})
		return
	}
	c.JSON(http.StatusOK, flags)
}

type SetFeatureFlagRequest struct {
	Enabled bool `json:"enabled"`
}

// SetFeatureFlag flips a flag on or off -- platform_admin only (matches
// UpdateMinCapital's tier just above: this changes what every ordinary
// customer can reach, the same blast radius as a min-capital change).
// Takes effect on the next request anywhere in this process (see
// featureflags.SetEnabled's cache invalidation) and is audit-logged like
// every other admin action that changes customer-facing behavior.
func (h *AdminHandler) SetFeatureFlag(c *gin.Context) {
	key := c.Param("key")
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req SetFeatureFlagRequest
	if !bindJSON(c, &req) {
		return
	}

	if err := featureflags.SetEnabled(key, req.Enabled, userID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown feature flag key"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update feature flag"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminFeatureFlagSet, TargetType: "feature_flag", TargetID: key,
		Summary: fmt.Sprintf("feature flag %q set to %v", key, req.Enabled),
		After:   map[string]any{"enabled": req.Enabled},
	})

	c.JSON(http.StatusOK, gin.H{"key": key, "enabled": req.Enabled})
}

// AdminScopeSummary is one row of ListAdminScopes -- a user holding the
// coarse "admin" role, alongside which granular scopes (models.AdminScopes)
// they currently hold. An entry with an empty Scopes list is an admin who
// can reach the panel's read-only views but nothing else -- see
// middleware.RequireScope.
type AdminScopeSummary struct {
	UserID uuid.UUID `json:"user_id"`
	Email  string    `json:"email"`
	Scopes []string  `json:"scopes"`
}

// ListAdminScopes returns every admin account and the granular scopes each
// currently holds -- the read side of the role-management screen.
// Platform-admin only (see routes.go): seeing who can act as trading ops or
// platform admin across the whole panel is itself sensitive.
func (h *AdminHandler) ListAdminScopes(c *gin.Context) {
	var admins []struct {
		UserID uuid.UUID `gorm:"column:user_id"`
		Email  string
	}
	if err := database.DB.Table("user_roles").
		Select("user_roles.user_id, users.email").
		Joins("JOIN users ON users.id = user_roles.user_id").
		Where("user_roles.role = ?", "admin").
		Order("users.email").
		Scan(&admins).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list admin accounts"})
		return
	}

	summaries := make([]AdminScopeSummary, 0, len(admins))
	for _, a := range admins {
		var scopeRows []models.UserRole
		database.DB.Where("user_id = ? AND role IN ?", a.UserID, models.AdminScopes).Find(&scopeRows)
		scopes := make([]string, 0, len(scopeRows))
		for _, r := range scopeRows {
			scopes = append(scopes, r.Role)
		}
		summaries = append(summaries, AdminScopeSummary{UserID: a.UserID, Email: a.Email, Scopes: scopes})
	}
	c.JSON(http.StatusOK, summaries)
}

type AdminScopeRequest struct {
	Scope string `json:"scope" binding:"required"`
}

// GrantAdminScope adds one granular scope to a user who must already hold
// the coarse "admin" role -- it can widen an existing admin account but
// can't create one from scratch (see routes.go's comment on why the coarse
// role itself stays a direct DB operation, not an API endpoint).
func (h *AdminHandler) GrantAdminScope(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	var req AdminScopeRequest
	if !bindJSON(c, &req) {
		return
	}
	if !validAdminScope(req.Scope) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scope must be one of customer_support, trading_ops, platform_admin"})
		return
	}

	var target models.UserRole
	if err := database.DB.Where("user_id = ? AND role = ?", userID, "admin").First(&target).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user does not hold the admin role -- grant that first (direct DB operation)"})
		return
	}

	res := database.DB.Exec(`
		INSERT INTO user_roles (user_id, role)
		SELECT ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM user_roles WHERE user_id = ? AND role = ?)`,
		userID, req.Scope, userID, req.Scope)
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to grant scope"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "user already holds this scope"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminScopeGrant, TargetType: "user", TargetID: userID.String(),
		Summary: fmt.Sprintf("granted admin scope %q to user %s", req.Scope, userID),
		After:   map[string]any{"scope": req.Scope},
	})

	c.JSON(http.StatusCreated, gin.H{"user_id": userID, "scope": req.Scope})
}

// RevokeAdminScope removes one granular scope. Deliberately leaves the
// coarse "admin" role alone -- revoking every scope one at a time (or
// leaving the account with none) is a lesser, more reversible action than a
// single "demote to regular user" endpoint would be, and matches
// database.backfillAdminScopes's guarantee that a scope an operator
// deliberately removes here is never silently re-granted on the next boot.
func (h *AdminHandler) RevokeAdminScope(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	scope := c.Param("scope")
	if !validAdminScope(scope) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scope must be one of customer_support, trading_ops, platform_admin"})
		return
	}

	res := database.DB.Where("user_id = ? AND role = ?", userID, scope).Delete(&models.UserRole{})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to revoke scope"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "user does not hold this scope"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminScopeRevoke, TargetType: "user", TargetID: userID.String(),
		Summary: fmt.Sprintf("revoked admin scope %q from user %s", scope, userID),
		Before:  map[string]any{"scope": scope},
	})

	c.JSON(http.StatusOK, gin.H{"user_id": userID, "scope": scope})
}

func validAdminScope(scope string) bool {
	for _, s := range models.AdminScopes {
		if s == scope {
			return true
		}
	}
	return false
}
