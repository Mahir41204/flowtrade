package handlers

import (
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/risk"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

type TradeHandler struct{}

func (h *TradeHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	query := database.DB.Where("user_id = ?", userID)
	if mode := c.Query("mode"); mode != "" {
		query = query.Where("mode = ?", mode)
	}

	limit := 200
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 500 {
			limit = parsed
		}
	}

	var trades []models.Trade
	if err := query.Order("executed_at desc").Limit(limit).Find(&trades).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch trades"})
		return
	}

	c.JSON(http.StatusOK, trades)
}

// MonthlyPnL is one calendar month's realized P/L, keyed "2006-01" so it
// sorts correctly as a plain string without a separate date parse.
type MonthlyPnL struct {
	Month string  `json:"month"`
	PnL   float64 `json:"pnl"`
}

// TradeStats aggregates realized-P/L performance over a user's FULL trade
// history for one mode, computed here rather than in the browser so it's
// never silently capped by GetAll's row limit -- win rate, profit factor,
// and the monthly chart cover every trade since the first automation of
// this mode was deployed, not just the most recent page. Trade.PnL is
// populated only on a position's closing (sell) leg (see
// engine.attributedRealizedPnL); an opening buy always carries PnL=0, so
// summing every row, win/loss-filtered, already excludes buys without an
// explicit Side check.
type TradeStats struct {
	TotalTrades  int          `json:"total_trades"`
	Wins         int          `json:"wins"`
	Losses       int          `json:"losses"`
	GrossProfit  float64      `json:"gross_profit"`
	GrossLoss    float64      `json:"gross_loss"`
	NetPnL       float64      `json:"net_pnl"`
	WinRatePct   float64      `json:"win_rate_pct"`
	ProfitFactor *float64     `json:"profit_factor"`
	AvgWin       float64      `json:"avg_win"`
	AvgLoss      float64      `json:"avg_loss"`
	Since        *time.Time   `json:"since"`
	Monthly      []MonthlyPnL `json:"monthly"`
}

func (h *TradeHandler) GetStats(c *gin.Context) {
	userID, _ := c.Get("user_id")

	mode := c.Query("mode")
	if !validAutomationModes[mode] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be \"paper\" or \"live\""})
		return
	}

	var trades []models.Trade
	if err := database.DB.
		Where("user_id = ? AND mode = ?", userID, mode).
		Order("executed_at asc").
		Find(&trades).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to compute trade stats"})
		return
	}

	stats := TradeStats{TotalTrades: len(trades), Monthly: []MonthlyPnL{}}
	monthlyPnl := map[string]float64{}
	var monthOrder []string
	seenMonth := map[string]bool{}
	for _, t := range trades {
		if stats.Since == nil {
			executedAt := t.ExecutedAt
			stats.Since = &executedAt
		}
		stats.NetPnL += t.PnL
		switch {
		case t.PnL > 0:
			stats.Wins++
			stats.GrossProfit += t.PnL
		case t.PnL < 0:
			stats.Losses++
			stats.GrossLoss += t.PnL
		}
		// Only sells realize P/L (see doc comment above) -- bucketing every
		// trade meant a month with nothing but opening buys still produced a
		// {month, pnl: 0} entry, which passed the frontend's "any months at
		// all?" check and rendered a bar chart full of invisible zero-height
		// bars instead of the "no realized trades yet" empty state.
		if t.Side == "sell" {
			// ExecutedAt is stored UTC; bucketed by IST calendar month, not
			// UTC, or a sell between 18:30-23:59 UTC (00:00-05:29 IST) gets
			// filed under the wrong month whenever that crosses an IST month
			// boundary. Same rule risk.StartOfTradingDay exists to give every
			// caller that needs "today"/"this month" the way the risk engine
			// already does -- see that function's own doc comment.
			key := risk.StartOfTradingDay(t.ExecutedAt).Format("2006-01")
			monthlyPnl[key] += t.PnL
			if !seenMonth[key] {
				seenMonth[key] = true
				monthOrder = append(monthOrder, key)
			}
		}
	}
	if stats.Wins+stats.Losses > 0 {
		stats.WinRatePct = float64(stats.Wins) / float64(stats.Wins+stats.Losses) * 100
	}
	if stats.Wins > 0 {
		stats.AvgWin = stats.GrossProfit / float64(stats.Wins)
	}
	if stats.Losses > 0 {
		stats.AvgLoss = stats.GrossLoss / float64(stats.Losses)
	}
	if stats.GrossLoss < 0 {
		pf := stats.GrossProfit / math.Abs(stats.GrossLoss)
		stats.ProfitFactor = &pf
	}
	for _, key := range monthOrder {
		stats.Monthly = append(stats.Monthly, MonthlyPnL{Month: key, PnL: monthlyPnl[key]})
	}

	c.JSON(http.StatusOK, stats)
}
