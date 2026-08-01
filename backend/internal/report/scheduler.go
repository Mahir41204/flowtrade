package report

import (
	"flowtrade/internal/alerts"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// checkInterval is coarser than a literal "check every minute" would need
// to be -- the actual triggers (a new IST calendar day, ISO week, or month)
// only change once a day at most, so hourly is frequent enough to fire
// within an hour of the boundary without re-querying every user's
// preferences 1440 times a day. Mirrors reconcile.Scheduler's shape (a
// ticker-driven background loop), the established pattern for this kind of
// job in this codebase.
const checkInterval = time.Hour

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
		s.sweep()
		for {
			select {
			case <-s.ticker.C:
				s.sweep()
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	s.logger.Info("Report scheduler started", zap.Duration("check_interval", checkInterval))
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
func (s *Scheduler) sweep() {
	var userIDs []uuid.UUID
	if err := database.DB.Model(&models.Portfolio{}).Distinct().Pluck("user_id", &userIDs).Error; err != nil {
		s.logger.Error("report: failed to list users with a portfolio", zap.Error(err))
		return
	}

	now := time.Now()
	for _, userID := range userIDs {
		pref := loadPreference(userID)
		changed := false

		if pref.DailyEnabled && dueDaily(pref.LastDailyReportAt, now) {
			from := periodStart(pref.LastDailyReportAt, now, 24*time.Hour)
			s.deliver(userID, "daily", from, now)
			pref.LastDailyReportAt = &now
			changed = true
		}
		if pref.WeeklyEnabled && dueWeekly(pref.LastWeeklyReportAt, now) {
			from := periodStart(pref.LastWeeklyReportAt, now, 7*24*time.Hour)
			s.deliver(userID, "weekly", from, now)
			pref.LastWeeklyReportAt = &now
			changed = true
		}
		if pref.MonthlyEnabled && dueMonthly(pref.LastMonthlyReportAt, now) {
			from := periodStart(pref.LastMonthlyReportAt, now, 30*24*time.Hour)
			s.deliver(userID, "monthly", from, now)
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
}

// deliver generates, stores, and sends one report. Best-effort: a failure
// for one user must not stop the rest of the sweep, and there's no request
// to report an error back to.
func (s *Scheduler) deliver(userID uuid.UUID, cadence string, from, to time.Time) {
	data := Generate(userID, cadence, from, to)
	html, err := RenderHTML(data)
	if err != nil {
		s.logger.Error("report: failed to render", zap.String("user_id", userID.String()), zap.String("cadence", cadence), zap.Error(err))
		return
	}

	file := models.ReportFile{
		ID: uuid.New(), UserID: userID,
		Filename:    fmt.Sprintf("flowtrade-%s-report-%s.html", cadence, to.In(ist).Format("2006-01-02")),
		ContentType: "text/html; charset=utf-8",
		Data:        html,
	}
	if err := database.DB.Create(&file).Error; err != nil {
		s.logger.Error("report: failed to store report file", zap.String("user_id", userID.String()), zap.Error(err))
		return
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
			htmlBody, textBody := alerts.RenderEmail(title, []string{body}, "Open FlowTrade", config.AppConfig.PublicAppURL+"/app")
			if err := alerts.SendEmailWithAttachment(to, title, htmlBody, textBody, file.Filename, file.ContentType, html); err != nil {
				s.logger.Warn("report: failed to email report", zap.String("user_id", userID.String()), zap.Error(err))
			}
		}
	}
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

func dueDaily(last *time.Time, now time.Time) bool {
	if last == nil {
		return true
	}
	ly, lm, ld := last.In(ist).Date()
	ny, nm, nd := now.In(ist).Date()
	return ly != ny || lm != nm || ld != nd
}

// dueWeekly fires once per ISO week, on Sunday IST -- "every Saturday or
// Sunday" from the spec, resolved to Sunday specifically since that's when
// a full Mon-Sun trading week has actually closed (Saturday would report a
// week still one trading day short, assuming NSE's Mon-Fri sessions).
func dueWeekly(last *time.Time, now time.Time) bool {
	nowIST := now.In(ist)
	if nowIST.Weekday() != time.Sunday {
		return false
	}
	if last == nil {
		return true
	}
	ly, lw := last.In(ist).ISOWeek()
	ny, nw := nowIST.ISOWeek()
	return ly != ny || lw != nw
}

// dueMonthly fires on the 1st of the month IST -- "1st of the next month"
// from the spec, i.e. the report for month M goes out on the 1st of M+1.
func dueMonthly(last *time.Time, now time.Time) bool {
	nowIST := now.In(ist)
	if nowIST.Day() != 1 {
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
