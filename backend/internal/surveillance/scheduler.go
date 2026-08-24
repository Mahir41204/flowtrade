package surveillance

import (
	"flowtrade/internal/alerts"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// checkInterval mirrors internal/reconcile's own reasoning: frequent enough
// that a real pattern surfaces within the hour, not so frequent that every
// sweep (one query per rule per active user) becomes real load for no
// benefit -- these are all rolling-window checks, so nothing is lost by
// checking every 15 minutes instead of continuously.
const checkInterval = 15 * time.Minute

// dedupeWindow is how long ONE (user, rule) finding stays "already
// reported" before it can fire again -- read back from OpsAlert itself
// (Source=suspicious_activity, Title=the rule's own title) rather than a
// separate marker table, the same pattern risk.rejectionAlreadyNotifiedToday
// uses. Without this, a user parked above a rolling-window threshold would
// get re-alerted (and re-emailed, alongside the admin) every single sweep
// for as long as the condition holds, which trains everyone to ignore it.
const dedupeWindow = 6 * time.Hour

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
	s.logger.Info("Suspicious activity scheduler started", zap.Duration("interval", checkInterval))
}

// safeSweep recovers a panic from one sweep rather than crashing the whole
// process -- an unhandled panic in ANY goroutine terminates the entire Go
// program, not just this scheduler.
func (s *Scheduler) safeSweep() {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("surveillance sweep panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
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

// sweep checks every user who has SOME recent activity to look at --
// pulled from the union of recent trades, risk events, and broker
// disconnects, rather than every registered user, since a dormant account
// with no activity in any of these windows cannot trip any rule below
// regardless. Best-effort per user: one user's DB hiccup must not stop the
// rest of the sweep.
func (s *Scheduler) sweep() {
	since := time.Now().Add(-tradeVelocityWindow) // the widest of the rolling windows that matters for "did anything happen recently"
	userIDs := activeUserIDsSince(since)

	flagged := 0
	for _, userID := range userIDs {
		for _, finding := range findingsFor(userID) {
			if s.alreadyReported(userID, finding.Title) {
				continue
			}
			s.report(userID, finding)
			flagged++
		}
	}
	if flagged > 0 {
		s.logger.Info("Suspicious activity sweep: findings reported", zap.Int("count", flagged))
	}
}

// activeUserIDsSince unions the distinct user_ids from every table a rule
// reads, so a user is checked if ANY of the underlying activity happened
// recently -- cheaper than iterating every registered account once the
// user base grows past a handful.
func activeUserIDsSince(since time.Time) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	collect := func(rows []uuid.UUID) {
		for _, id := range rows {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}

	var tradeUsers []uuid.UUID
	database.DB.Model(&models.Trade{}).Where("executed_at >= ?", since).Distinct("user_id").Pluck("user_id", &tradeUsers)
	collect(tradeUsers)

	var riskUsers []uuid.UUID
	database.DB.Model(&models.RiskEvent{}).Where("created_at >= ?", since).Distinct("user_id").Pluck("user_id", &riskUsers)
	collect(riskUsers)

	var auditUsers []uuid.UUID
	database.DB.Model(&models.AuditLog{}).
		Where("actor_user_id IS NOT NULL AND action = ? AND created_at >= ?", "broker.disconnect", since).
		Distinct("actor_user_id").Pluck("actor_user_id", &auditUsers)
	collect(auditUsers)

	return ids
}

// alreadyReported matches on Title rather than a separate rule-slug column
// or marker: every rule in rules.go returns one fixed, hardcoded Title, so
// (user_id, source, title) is already an exact stand-in for (user_id,
// rule) -- no need to smuggle the slug into Body just to dedupe on it (that
// would leak into the raw text the admin Alerts tab renders verbatim).
func (s *Scheduler) alreadyReported(userID uuid.UUID, title string) bool {
	var count int64
	database.DB.Model(&models.OpsAlert{}).
		Where("user_id = ? AND source = ? AND title = ? AND created_at >= ?",
			userID, models.AlertSourceSuspiciousActivity, title, time.Now().Add(-dedupeWindow)).
		Count(&count)
	return count > 0
}

// report raises the OpsAlert (admin-visible, needs acknowledgment) and
// emails BOTH the affected user and the admin -- the two audiences the
// request asked for, and deliberately different messages: the user gets
// something they can act on without exposing the platform's detection
// logic in detail, the admin gets the exact rule and numbers.
func (s *Scheduler) report(userID uuid.UUID, finding Finding) {
	var user models.User
	if err := database.DB.Select("email").Where("id = ?", userID).First(&user).Error; err != nil {
		s.logger.Warn("surveillance: could not load user for finding", zap.String("user_id", userID.String()), zap.Error(err))
		return
	}

	alert := models.OpsAlert{
		ID:       uuid.New(),
		Severity: finding.Severity,
		Source:   models.AlertSourceSuspiciousActivity,
		Title:    finding.Title,
		Body:     finding.Body,
		UserID:   &userID,
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		s.logger.Error("surveillance: failed to create ops alert", zap.Error(err))
		return
	}

	notify.Create(userID, "suspicious_activity",
		"Unusual activity detected on your account",
		finding.Body+" An administrator has been notified. If this doesn't look right to you, contact support from the Settings page.", "")

	userParagraphs := []string{
		finding.Body,
		"An administrator has been notified as well. If you don't recognize this activity, or believe it's a false alarm, reply to this email or reach out from the Settings page.",
	}
	htmlBody, textBody := alerts.RenderEmail("Unusual activity on your FlowTrade account", userParagraphs, "", "")
	if err := alerts.SendEmail(user.Email, "FlowTrade: unusual activity detected on your account", htmlBody, textBody); err != nil {
		s.logger.Warn("surveillance: failed to email user", zap.String("user_id", userID.String()), zap.Error(err))
	}

	if recipients, err := database.AdminEmails(); err != nil {
		s.logger.Warn("surveillance: failed to load admin emails", zap.Error(err))
	} else if len(recipients) > 0 {
		adminParagraphs := []string{
			"Rule: " + finding.Rule,
			"User: " + user.Email + " (" + userID.String() + ")",
			finding.Body,
		}
		htmlBody, textBody := alerts.RenderEmail("Suspicious activity flagged: "+finding.Title, adminParagraphs, "", "")
		for _, to := range recipients {
			if err := alerts.SendEmail(to, "FlowTrade admin: suspicious activity -- "+finding.Title, htmlBody, textBody); err != nil {
				s.logger.Warn("surveillance: failed to email admin", zap.String("to", to), zap.Error(err))
			}
		}
	}
}
