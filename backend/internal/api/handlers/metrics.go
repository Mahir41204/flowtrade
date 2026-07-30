package handlers

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"flowtrade/internal/config"
	"flowtrade/internal/database"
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

	c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(b.String()))
}
