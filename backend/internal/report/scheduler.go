package report

import (
	"flowtrade/internal/alerts"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/ratelimit"
	"flowtrade/internal/risk"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// checkInterval mirrors backtest.Scheduler's own reasoning: the actual
// triggers below only change once a day, but now that they're pinned to a
// specific time of day (not just "at some point today"), checking needs to
// be frequent enough to notice that time has passed without a long lag.
// 15 minutes means a report goes out within 15 minutes of its target time,
// not up to an hour late the way the old hourly check could run.
const checkInterval = 15 * time.Minute

// Target send times, IST. Anchored to NSE's 15:35 close (moved from 15:30
// on 2026-08-03, see risk.IsMarketOpen's doc comment): daily gets a
// 5-minute settling buffer for the day's last fills to land; weekly/monthly
// get a slightly longer one since they also wait on the daily report's own
// run finishing first.
const (
	dailyReportHour, dailyReportMinute     = 15, 40
	weeklyReportHour, weeklyReportMinute   = 15, 50
	monthlyReportHour, monthlyReportMinute = 15, 50
)

// brevoDailyReportBudget caps how many report emails one sweep day will
// send, leaving headroom under Brevo's real 200/day account limit for
// verification/password-reset mail and anything else that isn't a report --
// those go through alerts.SendEmail directly (handlers.AuthHandler), not
// through this budget, and must never be starved by a large report fan-out.
// Deliberately not "200 minus a guess" -- 150 leaves a wide, simple margin
// rather than a number tuned to exactly how much other traffic there
// "usually" is, which is the kind of assumption that quietly stops being
// true as the user base grows.
const brevoDailyReportBudget = 150

// brevoBudgetKey namespaces the shared Postgres counter (internal/ratelimit)
// this budget is tracked in -- see FixedWindowAllow's doc comment for why a
// shared counter matters at all (so a second replica doesn't each think it
// has its own 150-email allowance).
const brevoBudgetKey = "brevo-report-emails-daily"

type Scheduler struct {
	ticker *time.Ticker
	quit   chan struct{}
	logger *zap.Logger
}

func NewScheduler(logger *zap.Logger) *Scheduler {
	return &Scheduler{logger: logger}
}

func (s *Scheduler) Start() {
	s.ticker = time.NewTicker(checkInterval)
	s.quit = make(chan struct{})

	go func() {
		s.safeSweep()
		for {
			select {
			case <-s.ticker.C:
				s.safeSweep()
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	s.logger.Info("Report scheduler started", zap.Duration("check_interval", checkInterval))
}

// safeSweep recovers a panic from one sweep rather than crashing the whole
// process -- an unhandled panic in ANY goroutine terminates the entire Go
// program, not just this scheduler.
func (s *Scheduler) safeSweep() {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("report sweep panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
		}
	}()
	s.sweep()
}

func (s *Scheduler) Stop() {
	if s.quit != nil {
		close(s.quit)
		s.quit = nil
	}
}

// sweep evaluates every user who has ever had a portfolio (nothing to
// report for someone who's never deployed a strategy or placed a trade) --
// not just users with a report_preferences row, since the product default
// (weekly + monthly on) has to apply automatically, not only after someone
// visits Settings. loadPreference below is what makes that default real.
//
// Ordered oldest-last-sent-first (nulls -- never emailed -- first of all):
// the report itself (stored file + in-app/bell notification) always goes
// out regardless of the Brevo budget below, but WHICH users still get an
// actual email once that budget is tight for the day is decided by this
// order, so it isn't always the same users at the back of the list losing
// the email specifically.
func (s *Scheduler) sweep() {
	// GROUP BY, not DISTINCT: portfolios.user_id isn't unique (a user can
	// have both a paper and a live row, see models.Portfolio's
	// idx_user_mode), so DISTINCT is what's needed semantically -- but
	// Postgres rejects a DISTINCT query's ORDER BY referencing a column
	// outside the DISTINCT list, which the joined report_preferences
	// columns are (SQLSTATE 42P10, confirmed against the running instance).
	// GROUP BY doesn't have that restriction, and MIN() is a no-op here
	// since report_preferences.user_id is a primary key -- the LEFT JOIN
	// only ever produces one matching row per user_id, if any.
	var userIDs []uuid.UUID
	if err := database.DB.Table("portfolios").
		Joins("LEFT JOIN report_preferences ON report_preferences.user_id = portfolios.user_id").
		Group("portfolios.user_id").
		Order("LEAST("+
			"COALESCE(MIN(report_preferences.last_daily_report_at), 'epoch'), "+
			"COALESCE(MIN(report_preferences.last_weekly_report_at), 'epoch'), "+
			"COALESCE(MIN(report_preferences.last_monthly_report_at), 'epoch')"+
			") ASC").
		Pluck("portfolios.user_id", &userIDs).Error; err != nil {
		s.logger.Error("report: failed to list users with a portfolio", zap.Error(err))
		return
	}

	now := time.Now()
	emailsSkippedForBudget := 0
	for _, userID := range userIDs {
		pref := loadPreference(userID)
		changed := false

		if pref.DailyEnabled && dueDaily(pref.LastDailyReportAt, now) {
			from := periodStart(pref.LastDailyReportAt, now, 24*time.Hour)
			if !s.deliver(userID, "daily", from, now) {
				emailsSkippedForBudget++
			}
			pref.LastDailyReportAt = &now
			changed = true
		}
		if pref.WeeklyEnabled && dueWeekly(pref.LastWeeklyReportAt, now) {
			from := periodStart(pref.LastWeeklyReportAt, now, 7*24*time.Hour)
			if !s.deliver(userID, "weekly", from, now) {
				emailsSkippedForBudget++
			}
			pref.LastWeeklyReportAt = &now
			changed = true
		}
		if pref.MonthlyEnabled && dueMonthly(pref.LastMonthlyReportAt, now) {
			from := periodStart(pref.LastMonthlyReportAt, now, 30*24*time.Hour)
			if !s.deliver(userID, "monthly", from, now) {
				emailsSkippedForBudget++
			}
			pref.LastMonthlyReportAt = &now
			changed = true
		}

		if changed {
			if err := database.DB.Save(&pref).Error; err != nil {
				s.logger.Error("report: failed to persist last-sent timestamps",
					zap.String("user_id", userID.String()), zap.Error(err))
			}
		}
	}

	if emailsSkippedForBudget > 0 {
		s.logger.Warn("report: skipped emailing report(s) -- today's Brevo send budget is exhausted; the report itself still generated and shows in-app",
			zap.Int("skipped", emailsSkippedForBudget), zap.Int("daily_budget", brevoDailyReportBudget))
	}
}

// deliver generates and stores one report, always, then attempts to email
// it, gated on both the user's own EmailEnabled preference and the shared
// Brevo daily budget below. Best-effort throughout: a failure for one user
// must not stop the rest of the sweep, and there's no request to report an
// error back to.
//
// Returns false when the report was generated normally but its email was
// specifically skipped for lack of remaining Brevo budget -- everything
// else (stored file, in-app notification) still happened; see sweep's own
// doc comment for why that distinction matters to the caller.
func (s *Scheduler) deliver(userID uuid.UUID, cadence string, from, to time.Time) bool {
	data := Generate(userID, cadence, from, to)
	html, err := RenderHTML(data)
	if err != nil {
		s.logger.Error("report: failed to render", zap.String("user_id", userID.String()), zap.String("cadence", cadence), zap.Error(err))
		return true
	}
	pdf, err := RenderPDF(data)
	if err != nil {
		// Missing a PDF is not a reason to lose the report entirely -- the
		// HTML the in-app Reports section reads is already safely stored by
		// the time this can fail (see the Create call below), so this only
		// affects the emailed attachment, logged and otherwise ignored.
		s.logger.Warn("report: failed to render PDF, email will carry no attachment",
			zap.String("user_id", userID.String()), zap.String("cadence", cadence), zap.Error(err))
	}

	reportDateStr := to.In(ist).Format("2006-01-02")
	file := models.ReportFile{
		ID: uuid.New(), UserID: userID,
		Filename:    fmt.Sprintf("flowtrade-%s-report-%s.html", cadence, reportDateStr),
		ContentType: "text/html; charset=utf-8",
		Data:        html,
	}
	if err := database.DB.Create(&file).Error; err != nil {
		s.logger.Error("report: failed to store report file", zap.String("user_id", userID.String()), zap.Error(err))
		return true
	}

	title := data.PeriodLabel
	body := fmt.Sprintf("%d trade(s), net P&L Rs.%.0f, win rate %.0f%%. Open the Reports section (or Notifications) to download the full detail.",
		data.TotalTrades, data.TotalPnL, data.WinRatePct)
	meta := fmt.Sprintf(`{"report_id":%q,"cadence":%q}`, file.ID.String(), cadence)
	notify.Create(userID, "trade_report", title, body, meta)

	// Email delivery is separate from notify.Create's own Dispatch fan-out:
	// Dispatch only ever sends the notification's plain title/body (see
	// internal/alerts.SendEmail), it has no attachment concept. A report is
	// the one notification kind that needs one, so it's sent directly here
	// instead, still gated on the same EmailEnabled preference Dispatch
	// itself checks.
	var alertPref models.UserAlertPreference
	if database.DB.Where("user_id = ?", userID).First(&alertPref).Error == nil && alertPref.EmailEnabled {
		to := alertPref.EmailAddress
		if to == "" {
			var user models.User
			if database.DB.Select("email").First(&user, "id = ?", userID).Error == nil {
				to = user.Email
			}
		}
		if to != "" {
			// Brevo's real account-wide limit is 200 emails/day; this budget
			// (150) leaves headroom for verification/password-reset traffic,
			// which never goes through this counter -- see
			// brevoDailyReportBudget's own doc comment. Checked here, not
			// earlier, so a user with EmailEnabled=false or no address never
			// spends any of the budget for a report nobody would have
			// emailed anyway.
			if allowed, _ := ratelimit.FixedWindowAllow(database.DB, brevoBudgetKey, brevoDailyReportBudget, 24*time.Hour); !allowed {
				return false
			}
			pdfName := fmt.Sprintf("flowtrade-%s-report-%s.pdf", cadence, reportDateStr)
			htmlBody, textBody := alerts.RenderEmail(title, []string{body}, "Open FlowTrade", config.AppConfig.PublicAppURL+"/app")
			if pdf != nil {
				if err := alerts.SendEmailWithAttachment(to, title, htmlBody, textBody, pdfName, "application/pdf", pdf); err != nil {
					s.logger.Warn("report: failed to email report", zap.String("user_id", userID.String()), zap.Error(err))
				}
			} else if err := alerts.SendEmailWithAttachment(to, title, htmlBody, textBody, file.Filename, file.ContentType, html); err != nil {
				s.logger.Warn("report: failed to email report", zap.String("user_id", userID.String()), zap.Error(err))
			}
		}
	}
	return true
}

// loadPreference returns the stored preference row, or -- if the user has
// never saved one -- the documented product default (weekly + monthly on,
// daily off) without requiring a row to exist. Passing a pre-populated
// struct into First() is deliberate: GORM only overwrites it on a
// successful scan, so ErrRecordNotFound leaves these defaults in place.
func loadPreference(userID uuid.UUID) models.ReportPreference {
	pref := models.ReportPreference{UserID: userID, WeeklyEnabled: true, MonthlyEnabled: true}
	database.DB.Where("user_id = ?", userID).First(&pref)
	return pref
}

// isTradingDay is the same Mon-Fri-minus-holidays check risk.IsMarketOpen
// itself uses for the session-state gate, applied here to a whole calendar
// day rather than an instant -- a report anchored to "after today's close"
// only means something on a day the market actually opened.
func isTradingDay(t time.Time) bool {
	local := t.In(ist)
	return local.Weekday() != time.Saturday && local.Weekday() != time.Sunday && !risk.IsMarketHoliday(local)
}

// pastTimeOfDay reports whether t (already in IST) has reached or passed
// hour:minute. Deliberately "at or after," not "exactly at": checkInterval
// polls every 15 minutes, so exact-minute equality would miss the target
// whenever a tick doesn't land precisely on it.
func pastTimeOfDay(t time.Time, hour, minute int) bool {
	return t.Hour() > hour || (t.Hour() == hour && t.Minute() >= minute)
}

// isLastTradingDayOfMonth reports whether t is the last trading day within
// its own calendar month -- not literally the last calendar date, which may
// itself be a weekend or holiday. Walks forward from t rather than back from
// month-end: cheap (at most 30 iterations, no DB call, pure in-memory
// holiday lookup) and reads directly as its own definition ("nothing left
// this month is a trading day").
func isLastTradingDayOfMonth(t time.Time) bool {
	local := t.In(ist)
	for d := local.AddDate(0, 0, 1); d.Month() == local.Month(); d = d.AddDate(0, 0, 1) {
		if isTradingDay(d) {
			return false
		}
	}
	return true
}

// dueDaily fires once per NSE trading day, at or after dailyReportHour:Minute
// IST -- by then the day's session has closed and its final fills are
// settled.
func dueDaily(last *time.Time, now time.Time) bool {
	nowIST := now.In(ist)
	if !isTradingDay(nowIST) || !pastTimeOfDay(nowIST, dailyReportHour, dailyReportMinute) {
		return false
	}
	if last == nil {
		return true
	}
	ly, lm, ld := last.In(ist).Date()
	ny, nm, nd := nowIST.Date()
	return ly != ny || lm != nm || ld != nd
}

// dueWeekly fires once per ISO week, on Friday IST at or after
// weeklyReportHour:Minute -- Friday specifically, since that's the last
// trading day of a Mon-Fri NSE week (the old Sunday trigger reported a week
// that had already been over for two days).
func dueWeekly(last *time.Time, now time.Time) bool {
	nowIST := now.In(ist)
	if nowIST.Weekday() != time.Friday || !pastTimeOfDay(nowIST, weeklyReportHour, weeklyReportMinute) {
		return false
	}
	if last == nil {
		return true
	}
	ly, lw := last.In(ist).ISOWeek()
	ny, nw := nowIST.ISOWeek()
	return ly != ny || lw != nw
}

// dueMonthly fires on the last TRADING day of the month IST (not
// necessarily the last calendar date -- see isLastTradingDayOfMonth), at or
// after monthlyReportHour:Minute.
func dueMonthly(last *time.Time, now time.Time) bool {
	nowIST := now.In(ist)
	if !isTradingDay(nowIST) || !isLastTradingDayOfMonth(nowIST) || !pastTimeOfDay(nowIST, monthlyReportHour, monthlyReportMinute) {
		return false
	}
	if last == nil {
		return true
	}
	lastIST := last.In(ist)
	return lastIST.Year() != nowIST.Year() || lastIST.Month() != nowIST.Month()
}

// periodStart picks the report's `from` boundary: the last time this
// cadence actually sent (so consecutive reports tile with no gap or
// overlap), or -- for a user's very first report on this cadence -- now
// minus a sensible lookback window.
func periodStart(last *time.Time, now time.Time, fallbackLookback time.Duration) time.Time {
	if last != nil {
		return *last
	}
	return now.Add(-fallbackLookback)
}
