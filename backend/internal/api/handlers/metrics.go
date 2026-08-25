package handlers

import (
	"crypto/subtle"
	"database/sql"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"flowtrade/internal/broker"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/models"
	"flowtrade/internal/risk"

	"github.com/gin-gonic/gin"
)

// Metrics exposes a Prometheus text-exposition-format scrape endpoint over
// the same operational data GetSystemStats already computes for the admin
// System tab (see that handler's doc comment in admin.go for why every
// field here is a real measurement, not a placeholder) -- this just adds a
// scrapeable format alongside the existing JSON one, it doesn't add new
// data collection.
//
// Gated on a static bearer token (config.AppConfig.MetricsToken), not this
// app's own JWTs: Prometheus scrape configs carry a static bearer token
// natively, not an interactively-obtained session token, and admin-role
// auth would make this endpoint unreachable by any real scraper. A request
// with no or the wrong token gets 404, not 401/403, so an unauthenticated
// prober can't even learn the route exists -- this endpoint reveals order
// volume and DB pool occupancy, see the earlier (now superseded) version of
// this comment and the security audit that flagged it as publicly
// reachable. If MetricsToken is unset, the endpoint is unreachable, not
// open -- see config.go's doc comment on MetricsToken.
func Metrics(c *gin.Context) {
	token := config.AppConfig.MetricsToken
	presented := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
	if token == "" || subtle.ConstantTimeCompare([]byte(presented), []byte(token)) != 1 {
		c.Status(http.StatusNotFound)
		return
	}
	var pendingOrders int64
	var rejected24h int64
	since := time.Now().Add(-24 * time.Hour)
	database.DB.Model(&models.Order{}).Where("status = ?", "pending").Count(&pendingOrders)
	database.DB.Model(&models.Order{}).Where("status = ? AND created_at >= ?", "rejected", since).Count(&rejected24h)

	// How long since the market-data feed last wrote ANY bar, of any
	// symbol or interval -- the single number that would have caught
	// FT-05 (the engine trading on a feed that had silently stopped
	// updating) from outside the process, before checkDataGate/
	// tradeablePrice's in-process guards (internal/engine) existed to
	// refuse the trade itself. A healthy feed keeps this small and
	// oscillating with the collector's own poll cadence; a dead one makes
	// it grow without bound, which is exactly what an alert rule
	// (flowtrade_market_data_freshest_bar_age_seconds > N) should catch
	// long before anyone notices missing trades. A single aggregate query
	// against the whole table, not a per-symbol loop -- this endpoint can
	// be scraped every 15-30s and must stay cheap.
	var freshestBarTS sql.NullTime
	// Falls back to database.DB when MarketDB is nil -- see
	// marketfeed.marketDB's identical fallback for why (some test setup
	// sets database.DB directly without knowing about the market-data
	// split); this is production code reachable from a test harness too.
	marketBarsDB := database.MarketDB
	if marketBarsDB == nil {
		marketBarsDB = database.DB
	}
	marketBarsDB.Model(&models.MarketBar{}).Select("MAX(ts)").Row().Scan(&freshestBarTS)
	marketDataAgeSeconds := 999999.0 // no bar has ever been written -- report as maximally stale, not absent
	if freshestBarTS.Valid {
		marketDataAgeSeconds = time.Since(freshestBarTS.Time).Seconds()
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	var dbOpen, dbIdle int
	if sqlDB, err := database.DB.DB(); err == nil && sqlDB != nil {
		stats := sqlDB.Stats()
		dbOpen, dbIdle = stats.OpenConnections, stats.Idle
	}

	marketOpenBool, _ := risk.IsMarketOpen(time.Now())
	marketOpen := 0
	if marketOpenBool {
		marketOpen = 1
	}

	var b strings.Builder
	metric := func(name, help, typ string, value float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, typ, name, value)
	}

	metric("flowtrade_uptime_seconds", "Seconds since this process started.", "counter",
		time.Since(processStartedAt).Seconds())
	metric("flowtrade_memory_alloc_bytes", "Currently allocated heap memory.", "gauge",
		float64(mem.Alloc))
	metric("flowtrade_goroutines", "Current number of goroutines.", "gauge",
		float64(runtime.NumGoroutine()))
	metric("flowtrade_db_open_connections", "Open DB pool connections.", "gauge",
		float64(dbOpen))
	metric("flowtrade_db_idle_connections", "Idle DB pool connections.", "gauge",
		float64(dbIdle))
	metric("flowtrade_orders_pending", "Orders currently in pending status.", "gauge",
		float64(pendingOrders))
	metric("flowtrade_orders_rejected_24h", "Orders rejected in the last 24 hours.", "gauge",
		float64(rejected24h))
	metric("flowtrade_market_open", "Whether the NSE cash session is open right now (1) or not (0).", "gauge",
		float64(marketOpen))
	metric("flowtrade_market_data_freshest_bar_age_seconds",
		"Seconds since the market-data feed last wrote any bar, any symbol or interval. A healthy feed keeps this small; a dead collector makes it grow without bound.",
		"gauge", marketDataAgeSeconds)

	// Engine tick observability -- see engine.tickMetrics' own doc comment
	// for why these are the most recent tick's numbers, not a histogram,
	// and why LastCompletedUnix (not just duration) matters: 0 there means
	// "no tick has ever completed", which duration alone can't distinguish
	// from "the last tick was instantaneous".
	simSnap := engine.SimulationTickMetrics.Snapshot()
	metric("flowtrade_engine_simulation_last_tick_duration_seconds",
		"Wall-clock duration of the most recently completed simulated-engine tick.", "gauge", simSnap.LastDurationSeconds)
	metric("flowtrade_engine_simulation_last_tick_unix_seconds",
		"Unix timestamp the most recent simulated-engine tick completed at. 0 means no tick has completed yet.", "gauge", float64(simSnap.LastCompletedUnix))
	metric("flowtrade_engine_simulation_last_tick_automations",
		"Number of paper/live-mode-excluded automations in scope on the most recent simulated-engine tick.", "gauge", float64(simSnap.LastAutomations))
	metric("flowtrade_engine_simulation_lock_misses_total",
		"How many times this replica found another replica already holding the simulated-engine tick lock and skipped its own tick. Nonzero and climbing means more than one replica is running.", "counter", float64(simSnap.LockMisses))

	liveSnap := engine.LiveTickMetrics.Snapshot()
	metric("flowtrade_engine_live_last_tick_duration_seconds",
		"Wall-clock duration of the most recently completed live-trading-engine tick.", "gauge", liveSnap.LastDurationSeconds)
	metric("flowtrade_engine_live_last_tick_unix_seconds",
		"Unix timestamp the most recent live-trading-engine tick completed at. 0 means no tick has completed yet.", "gauge", float64(liveSnap.LastCompletedUnix))
	metric("flowtrade_engine_live_last_tick_automations",
		"Number of live-mode automations in scope on the most recent live-trading-engine tick.", "gauge", float64(liveSnap.LastAutomations))
	metric("flowtrade_engine_live_lock_misses_total",
		"How many times this replica found another replica already holding the live-trading-engine tick lock and skipped its own tick. Nonzero and climbing means more than one replica is running.", "counter", float64(liveSnap.LockMisses))

	// Per-broker call outcomes (internal/broker's own doc comment) -- the
	// one place in this scrape that uses a Prometheus LABEL rather than a
	// distinct metric name per dimension, since the broker set is dynamic
	// (whichever codes this process has actually placed an order or
	// resolved a session against since boot), unlike the two fixed engine
	// runtimes above.
	if brokerSnap := broker.Snapshot(); len(brokerSnap) > 0 {
		fmt.Fprint(&b, "# HELP flowtrade_broker_orders_placed_total Broker order-placement attempts that succeeded, by broker.\n# TYPE flowtrade_broker_orders_placed_total counter\n")
		for code, c := range brokerSnap {
			fmt.Fprintf(&b, "flowtrade_broker_orders_placed_total{broker=%q} %d\n", code, c.OrdersPlaced)
		}
		fmt.Fprint(&b, "# HELP flowtrade_broker_orders_failed_total Broker order-placement attempts that failed, by broker.\n# TYPE flowtrade_broker_orders_failed_total counter\n")
		for code, c := range brokerSnap {
			fmt.Fprintf(&b, "flowtrade_broker_orders_failed_total{broker=%q} %d\n", code, c.OrdersFailed)
		}
		fmt.Fprint(&b, "# HELP flowtrade_broker_session_resolve_ok_total Successful session resolutions (a still-valid cached session or a fresh login), by broker.\n# TYPE flowtrade_broker_session_resolve_ok_total counter\n")
		for code, c := range brokerSnap {
			fmt.Fprintf(&b, "flowtrade_broker_session_resolve_ok_total{broker=%q} %d\n", code, c.SessionOK)
		}
		fmt.Fprint(&b, "# HELP flowtrade_broker_session_resolve_failed_total Failed session resolutions, by broker. A climbing count here alongside healthy order metrics points at a credential/session problem specifically.\n# TYPE flowtrade_broker_session_resolve_failed_total counter\n")
		for code, c := range brokerSnap {
			fmt.Fprintf(&b, "flowtrade_broker_session_resolve_failed_total{broker=%q} %d\n", code, c.SessionFailed)
		}
	}

	c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(b.String()))
}
