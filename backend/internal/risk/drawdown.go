package risk

import (
	"fmt"
	"math"
	"ruleforge/internal/database"
	"ruleforge/internal/models"
	"time"

	"github.com/google/uuid"
)

// ComputeDailyPnlPct, ComputeWeeklyPnlPct and ComputeMonthlyPnlPct implement
// Section 4.3 (Daily/Weekly/Monthly Drawdown): realized Trade PnL for this
// user+mode since the start of the relevant calendar period, as a
// percentage of current portfolio value. Moved here from engine.go's tick
// loop -- drawdown tracking is a Risk Engine responsibility (Section 9),
// not something the orchestrator should compute inline.
func ComputeDailyPnlPct(userID uuid.UUID, mode string, portfolioValue float64) float64 {
	return pnlSincePct(userID, mode, portfolioValue, time.Now().UTC().Truncate(24*time.Hour))
}

func ComputeWeeklyPnlPct(userID uuid.UUID, mode string, portfolioValue float64) float64 {
	now := time.Now().UTC()
	weekday := int(now.Weekday())
	if weekday == 0 {
		weekday = 7 // ISO-style: treat Sunday as day 7 so Monday is always the start of the week
	}
	start := now.Truncate(24*time.Hour).AddDate(0, 0, -(weekday - 1))
	return pnlSincePct(userID, mode, portfolioValue, start)
}

func ComputeMonthlyPnlPct(userID uuid.UUID, mode string, portfolioValue float64) float64 {
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return pnlSincePct(userID, mode, portfolioValue, start)
}

func pnlSincePct(userID uuid.UUID, mode string, portfolioValue float64, since time.Time) float64 {
	if portfolioValue <= 0 {
		return 0
	}
	var totalPnl float64
	database.DB.Model(&models.Trade{}).
		Where("user_id = ? AND mode = ? AND executed_at >= ?", userID, mode, since).
		Select("COALESCE(SUM(pnl), 0)").Scan(&totalPnl)
	return (totalPnl / portfolioValue) * 100
}

// CheckAccountCircuitBreaker implements Section 4.6: an account-level
// circuit breaker analogous in spirit to NSE's own market-wide mechanism --
// if daily, weekly, OR monthly realized loss has breached its configured
// threshold, no NEW entries are permitted for the rest of that period
// (existing positions are not force-liquidated; see Section 4.11's "Portfolio
// Freeze" framing, the milder response this implements rather than a full
// emergency stop).
func CheckAccountCircuitBreaker(userID uuid.UUID, mode string, portfolioValue float64, rs models.RiskSetting) (halt bool, reason string) {
	if dailyPct := ComputeDailyPnlPct(userID, mode, portfolioValue); dailyPct < 0 && -dailyPct >= rs.MaxDailyLossPct {
		return true, fmt.Sprintf("Daily loss of %.1f%% has reached the %.1f%% circuit breaker -- no new positions for the rest of the session", -dailyPct, rs.MaxDailyLossPct)
	}
	if weeklyPct := ComputeWeeklyPnlPct(userID, mode, portfolioValue); weeklyPct < 0 && -weeklyPct >= rs.MaxWeeklyLossPct {
		return true, fmt.Sprintf("Weekly loss of %.1f%% has reached the %.1f%% circuit breaker -- no new positions for the rest of the week", -weeklyPct, rs.MaxWeeklyLossPct)
	}
	if monthlyPct := ComputeMonthlyPnlPct(userID, mode, portfolioValue); monthlyPct < 0 && -monthlyPct >= rs.MaxMonthlyLossPct {
		return true, fmt.Sprintf("Monthly loss of %.1f%% has reached the %.1f%% circuit breaker -- no new positions for the rest of the month", -monthlyPct, rs.MaxMonthlyLossPct)
	}
	return false, ""
}

// ---------------------------------------------------------------------------
// Section 9 MVP reporting metrics. Exposed as plain functions over a
// PortfolioHistory/Trade sample -- not wired to a new API endpoint in this
// pass (see the integration summary); the calculations themselves are the
// deliverable, ready for a handler or scheduled job to call.
// ---------------------------------------------------------------------------

// MaxDrawdownPct implements Section 9.5: the largest peak-to-trough decline
// across an equity curve, as a percentage.
func MaxDrawdownPct(equityCurve []float64) float64 {
	if len(equityCurve) == 0 {
		return 0
	}
	peak := equityCurve[0]
	maxDD := 0.0
	for _, e := range equityCurve {
		if e > peak {
			peak = e
		}
		if peak > 0 {
			dd := (peak - e) / peak * 100
			if dd > maxDD {
				maxDD = dd
			}
		}
	}
	return maxDD
}

// CAGR implements Section 9.3's numerator: compound annual growth rate
// between a start and end equity value over a given number of elapsed days.
func CAGR(startEquity, endEquity float64, days int) float64 {
	if startEquity <= 0 || endEquity <= 0 || days <= 0 {
		return 0
	}
	years := float64(days) / 365.25
	if years <= 0 {
		return 0
	}
	return (math.Pow(endEquity/startEquity, 1/years) - 1) * 100
}

// SharpeRatio implements Section 9.1: excess return per unit of total
// volatility, computed from a series of period (e.g. daily) returns already
// expressed as fractions (0.01 = 1%), annualized by periodsPerYear.
func SharpeRatio(periodReturns []float64, riskFreeAnnualPct float64, periodsPerYear float64) float64 {
	if len(periodReturns) < 2 {
		return 0
	}
	var mean float64
	for _, r := range periodReturns {
		mean += r
	}
	mean /= float64(len(periodReturns))

	var variance float64
	for _, r := range periodReturns {
		variance += (r - mean) * (r - mean)
	}
	variance /= float64(len(periodReturns) - 1)
	stdDev := math.Sqrt(variance)
	if stdDev == 0 {
		return 0
	}

	annualizedReturn := mean * periodsPerYear
	annualizedStdDev := stdDev * math.Sqrt(periodsPerYear)
	riskFree := riskFreeAnnualPct / 100
	return (annualizedReturn - riskFree) / annualizedStdDev
}

// WinRatePct implements Section 9.12.
func WinRatePct(trades []models.Trade) float64 {
	closed := closedTrades(trades)
	if len(closed) == 0 {
		return 0
	}
	wins := 0
	for _, t := range closed {
		if t.PnL > 0 {
			wins++
		}
	}
	return float64(wins) / float64(len(closed)) * 100
}

// ProfitFactor implements Section 9.9.
func ProfitFactor(trades []models.Trade) float64 {
	var grossProfit, grossLoss float64
	for _, t := range closedTrades(trades) {
		if t.PnL > 0 {
			grossProfit += t.PnL
		} else {
			grossLoss += -t.PnL
		}
	}
	if grossLoss == 0 {
		if grossProfit == 0 {
			return 0
		}
		return math.Inf(1)
	}
	return grossProfit / grossLoss
}

// closedTrades filters to sell-side trades, since PnL is only meaningful on
// the closing leg of a position in this codebase's trade-recording model.
func closedTrades(trades []models.Trade) []models.Trade {
	var out []models.Trade
	for _, t := range trades {
		if t.Side == "sell" {
			out = append(out, t)
		}
	}
	return out
}
