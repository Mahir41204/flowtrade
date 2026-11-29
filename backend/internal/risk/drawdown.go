package risk

import (
	"errors"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// PERIOD P&L
// ---------------------------------------------------------------------------
// Two changes from the original implementation, both about the circuit
// breakers actually firing when they should:
//
//  1. Period boundaries are IST calendar boundaries, not UTC ones. UTC
//     midnight is 05:30 IST, so a "monthly" window used to roll over at
//     05:30 IST on the 1st.
//
//  2. P&L includes UNREALIZED movement. It was previously SUM(Trade.PnL),
//     and Trade.PnL is only populated on a closing sell -- so a portfolio
//     down 40% on open positions computed a daily loss of exactly 0.00% and
//     every drawdown circuit breaker stayed green. A risk control that can
//     only see losses you have already taken is blind to precisely the
//     situation it exists for. The preferred measure is now the change in
//     total portfolio value (cash + marked-to-market book) against a
//     snapshot from the start of the period, which captures realized and
//     unrealized together; realized-only remains the fallback for a
//     portfolio with no snapshot yet.
// ---------------------------------------------------------------------------

// ist is India Standard Time as a fixed +5:30 offset, mirroring market.go's
// -- a fixed offset avoids depending on the host having tzdata installed.
var istZone = time.FixedZone("IST", 5*3600+30*60)

// startOfISTDay is midnight IST for the day containing t.
func startOfISTDay(t time.Time) time.Time {
	l := t.In(istZone)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, istZone)
}

// StartOfTradingDay is exported for the notification-dedupe and journal
// queries that need the same "today" the risk engine uses.
func StartOfTradingDay(t time.Time) time.Time { return startOfISTDay(t) }

func startOfISTWeek(t time.Time) time.Time {
	day := startOfISTDay(t)
	weekday := int(day.Weekday())
	if weekday == 0 {
		weekday = 7 // ISO-style: Sunday is day 7, so Monday always starts the week
	}
	return day.AddDate(0, 0, -(weekday - 1))
}

func startOfISTMonth(t time.Time) time.Time {
	l := t.In(istZone)
	return time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, istZone)
}

// ComputeDailyPnlPct, ComputeWeeklyPnlPct and ComputeMonthlyPnlPct implement
// Section 4.3 (Daily/Weekly/Monthly Drawdown), as a percentage of current
// portfolio value. Drawdown tracking is a Risk Engine responsibility
// (Section 9), not something the orchestrator computes inline.
func ComputeDailyPnlPct(userID uuid.UUID, mode string, portfolioValue float64) float64 {
	return pnlSincePct(userID, mode, portfolioValue, startOfISTDay(time.Now()))
}

func ComputeWeeklyPnlPct(userID uuid.UUID, mode string, portfolioValue float64) float64 {
	return pnlSincePct(userID, mode, portfolioValue, startOfISTWeek(time.Now()))
}

func ComputeMonthlyPnlPct(userID uuid.UUID, mode string, portfolioValue float64) float64 {
	return pnlSincePct(userID, mode, portfolioValue, startOfISTMonth(time.Now()))
}

// pnlSincePct measures total (realized + unrealized) P&L over the period as a
// percentage of current portfolio value.
//
// Preferred path: compare the CURRENT portfolio value against the last
// equity snapshot taken before the period began (see
// models.PortfolioHistory, written every tick by the engine). That difference
// is by definition everything that happened to the book -- fills, mark-to-
// market moves, and deposits alike.
//
// Fallback path: a portfolio with no snapshot before `since` is either brand
// new or predates snapshotting, and there is nothing honest to compare
// against. Realized P&L is then used, which is what this function used to do
// unconditionally -- strictly worse, but better than reporting 0% and
// disarming the breaker entirely.
func pnlSincePct(userID uuid.UUID, mode string, portfolioValue float64, since time.Time) float64 {
	pct, err := pnlSincePctChecked(userID, mode, portfolioValue, since)
	if err != nil {
		zap.L().Error("risk: portfolio drawdown query failed", zap.Error(err))
		return 0
	}
	return pct
}

func pnlSincePctChecked(userID uuid.UUID, mode string, portfolioValue float64, since time.Time) (float64, error) {
	if portfolioValue <= 0 {
		return 0, nil
	}
	if database.DB == nil {
		return 0, fmt.Errorf("risk: database unavailable while calculating account drawdown")
	}

	start, err := equityAtPeriodStart(userID, mode, since)
	if err != nil {
		return 0, err
	}
	if start > 0 {
		return ((portfolioValue - start) / start) * 100, nil
	}

	var totalPnl float64
	// Column is "pn_l", not "pnl" -- GORM's naming strategy splits Trade.PnL
	// on the P/n/L case boundary (confirmed against
	// handlers.AutomationHandler.GetPnL's own raw SQL, which already gets
	// this right). Getting it wrong here previously errored on every call
	// through this path -- silently: nothing checked res.Error, so totalPnl
	// stayed at its zero value and this returned exactly the 0% the
	// function's own doc comment says the fallback exists to avoid,
	// defeating the drawdown circuit breaker for any portfolio with no
	// prior equity snapshot. Logged now so a future regression here is
	// loud instead of a silently-disarmed risk control.
	res := database.DB.Model(&models.Trade{}).
		Where("user_id = ? AND mode = ? AND executed_at >= ?", userID, mode, since).
		Select("COALESCE(SUM(pn_l), 0)").Scan(&totalPnl)
	if res.Error != nil {
		return 0, fmt.Errorf("risk: load realized P&L for user %s mode %s: %w", userID, mode, res.Error)
	}
	return (totalPnl / portfolioValue) * 100, nil
}

// equityAtPeriodStart returns the most recent equity snapshot at or before
// `since`, or 0 when none exists.
func equityAtPeriodStart(userID uuid.UUID, mode string, since time.Time) (float64, error) {
	if database.DB == nil {
		return 0, fmt.Errorf("risk: database unavailable while loading portfolio snapshot")
	}
	var h models.PortfolioHistory
	err := database.DB.
		Where("user_id = ? AND mode = ? AND ts <= ?", userID, mode, since).
		Order("ts desc").First(&h).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("risk: load portfolio snapshot for user %s mode %s: %w", userID, mode, err)
	}
	return h.Equity, nil
}

// CheckAccountCircuitBreaker implements Section 4.6: an account-level
// circuit breaker analogous in spirit to NSE's own market-wide mechanism --
// if daily, weekly, OR monthly realized loss has breached its configured
// threshold, no NEW entries are permitted for the rest of that period
// (existing positions are not force-liquidated; see Section 4.11's "Portfolio
// Freeze" framing, the milder response this implements rather than a full
// emergency stop).
func CheckAccountCircuitBreaker(userID uuid.UUID, mode string, portfolioValue float64, rs models.RiskSetting) (halt bool, reason string) {
	periods := []struct {
		name      string
		start     time.Time
		threshold float64
		message   string
	}{
		{"daily", startOfISTDay(time.Now()), rs.MaxDailyLossPct, "session"},
		{"weekly", startOfISTWeek(time.Now()), rs.MaxWeeklyLossPct, "week"},
		{"monthly", startOfISTMonth(time.Now()), rs.MaxMonthlyLossPct, "month"},
	}
	for _, period := range periods {
		pct, err := pnlSincePctChecked(userID, mode, portfolioValue, period.start)
		if err != nil {
			zap.L().Error("risk: account circuit breaker could not verify drawdown; blocking new exposure",
				zap.String("period", period.name), zap.String("user_id", userID.String()), zap.Error(err))
			return true, "Unable to verify account drawdown limits because portfolio history is unavailable; new positions are blocked until risk checks recover"
		}
		if pct < 0 && -pct >= period.threshold {
			return true, fmt.Sprintf("%s loss of %.1f%% has reached the %.1f%% circuit breaker -- no new positions for the rest of the %s", titleCase(period.name), -pct, period.threshold, period.message)
		}
	}
	return false, ""
}

func titleCase(s string) string {
	if len(s) == 0 {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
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
