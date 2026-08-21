package report

import (
	"testing"
	"time"

	"flowtrade/internal/audit"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it.
// Deliberately not test/testutil (see ledger_test.go's identical helper for
// why an internal test file -- package report, not report_test -- has to
// stay clear of anything that could import report back).
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "report")
	database.DB = db
	return db
}

func seedUser(t *testing.T, db *gorm.DB) uuid.UUID {
	t.Helper()
	u := models.User{ID: uuid.New(), Email: "report-test-" + uuid.NewString() + "@example.com", PasswordHash: "x"}
	if err := db.Create(&u).Error; err != nil {
		t.Fatalf("failed to seed user: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.User{}, "id = ?", u.ID) })
	return u.ID
}

// TestGenerateExcludesDepositFromNetPnL is the regression test for the
// "adding funds shows up as profit" bug: a deposit made mid-period raises
// EndEquity with no trade to explain it, so NetPnL as a plain
// EndEquity-StartEquity delta used to count the whole deposit as trading
// profit. It must net to zero here -- nothing was actually won or lost.
func TestGenerateExcludesDepositFromNetPnL(t *testing.T) {
	db := requireTestDB(t)
	userID := seedUser(t, db)

	from := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	portfolio := models.Portfolio{ID: uuid.New(), UserID: userID, Mode: "paper", Cash: 100000}
	if err := db.Create(&portfolio).Error; err != nil {
		t.Fatalf("failed to seed portfolio: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Portfolio{}, "id = ?", portfolio.ID) })

	// StartEquity: the account had Rs.50,000 before this period began.
	startHist := models.PortfolioHistory{
		ID: uuid.New(), UserID: userID, Mode: "paper", Equity: 50000,
		TS: from.Add(-1 * time.Hour),
	}
	if err := db.Create(&startHist).Error; err != nil {
		t.Fatalf("failed to seed start portfolio history: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.PortfolioHistory{}, "id = ?", startHist.ID) })

	// A Rs.50,000 deposit mid-period, recorded the same way
	// handlers.PortfolioHandler.Deposit records it -- an audit_logs row,
	// not a PortfolioHistory one. Ends the portfolio at exactly the
	// Cash: 100000 seeded above (50000 start + 50000 deposit, no trading).
	entry := models.AuditLog{
		ID: uuid.New(), Action: audit.ActionPortfolioDeposit,
		TargetType: "portfolio", TargetID: portfolio.ID.String(),
		After:     `{"amount":50000,"mode":"paper"}`,
		CreatedAt: from.Add(12 * time.Hour),
	}
	if err := db.Create(&entry).Error; err != nil {
		t.Fatalf("failed to seed audit log: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.AuditLog{}, "id = ?", entry.ID) })

	// EndEquity: a snapshot taken AFTER the deposit, still within the
	// period -- latestEquityBefore(to) would otherwise fall back to
	// startHist above (also "before to"), never exercising the bug this
	// test exists to catch.
	endHist := models.PortfolioHistory{
		ID: uuid.New(), UserID: userID, Mode: "paper", Equity: 100000,
		TS: from.Add(13 * time.Hour),
	}
	if err := db.Create(&endHist).Error; err != nil {
		t.Fatalf("failed to seed end portfolio history: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.PortfolioHistory{}, "id = ?", endHist.ID) })

	data := Generate(userID, "daily", from, to)

	if len(data.Modes) != 1 {
		t.Fatalf("len(data.Modes) = %d, want 1", len(data.Modes))
	}
	m := data.Modes[0]
	if m.StartEquity != 50000 {
		t.Errorf("StartEquity = %v, want 50000", m.StartEquity)
	}
	if m.EndEquity != 100000 {
		t.Errorf("EndEquity = %v, want 100000", m.EndEquity)
	}
	// The bug: NetPnL used to be EndEquity-StartEquity = 50000, reading a
	// pure deposit as a 100% gain. Correct answer is 0 -- no trade happened.
	if m.NetPnL != 0 {
		t.Errorf("NetPnL = %v, want 0 (a deposit is not trading profit)", m.NetPnL)
	}
	if m.NetPnLPct != 0 {
		t.Errorf("NetPnLPct = %v, want 0", m.NetPnLPct)
	}
}

// TestGenerateIgnoresDepositOutsidePeriod confirms the deposit subtraction
// is scoped to [from, to) -- a deposit from a PRIOR period must not also
// get subtracted from this one, which would manufacture a phantom loss.
func TestGenerateIgnoresDepositOutsidePeriod(t *testing.T) {
	db := requireTestDB(t)
	userID := seedUser(t, db)

	from := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	portfolio := models.Portfolio{ID: uuid.New(), UserID: userID, Mode: "paper", Cash: 100000}
	if err := db.Create(&portfolio).Error; err != nil {
		t.Fatalf("failed to seed portfolio: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Portfolio{}, "id = ?", portfolio.ID) })

	hist := models.PortfolioHistory{
		ID: uuid.New(), UserID: userID, Mode: "paper", Equity: 100000,
		TS: from.Add(-1 * time.Hour),
	}
	if err := db.Create(&hist).Error; err != nil {
		t.Fatalf("failed to seed portfolio history: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.PortfolioHistory{}, "id = ?", hist.ID) })

	// This deposit happened well BEFORE the report window -- already
	// reflected in StartEquity, and must not be subtracted again.
	entry := models.AuditLog{
		ID: uuid.New(), Action: audit.ActionPortfolioDeposit,
		TargetType: "portfolio", TargetID: portfolio.ID.String(),
		After:     `{"amount":100000,"mode":"paper"}`,
		CreatedAt: from.Add(-48 * time.Hour),
	}
	if err := db.Create(&entry).Error; err != nil {
		t.Fatalf("failed to seed audit log: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.AuditLog{}, "id = ?", entry.ID) })

	data := Generate(userID, "daily", from, to)
	if len(data.Modes) != 1 {
		t.Fatalf("len(data.Modes) = %d, want 1", len(data.Modes))
	}
	if got := data.Modes[0].NetPnL; got != 0 {
		t.Errorf("NetPnL = %v, want 0 (equity didn't move this period, and the old deposit is out of range)", got)
	}
}

// TestGenerateExcludesLiveSimPortfolio is the regression test for stale
// "live_sim" data leaking into reports. live_sim was removed as a mode (see
// automation.go's validAutomationModes doc comment) but existing
// Portfolio/Trade rows from accounts that used it before the removal were
// never deleted -- Generate's portfolios query used to have no mode filter
// at all, so any such account would still get a "live_sim account" section,
// forever, in every report it generates. Only "paper" and "live" (see
// reportableModes) should ever appear.
func TestGenerateExcludesLiveSimPortfolio(t *testing.T) {
	db := requireTestDB(t)
	userID := seedUser(t, db)

	from := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	paper := models.Portfolio{ID: uuid.New(), UserID: userID, Mode: "paper", Cash: 100000}
	if err := db.Create(&paper).Error; err != nil {
		t.Fatalf("failed to seed paper portfolio: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Portfolio{}, "id = ?", paper.ID) })

	// A leftover live_sim portfolio + trade, exactly the shape an account
	// that used the mode before its removal would still have sitting in
	// the DB -- nothing ever deleted these rows, only the code paths that
	// created new ones.
	liveSim := models.Portfolio{ID: uuid.New(), UserID: userID, Mode: "live_sim", Cash: 50000}
	if err := db.Create(&liveSim).Error; err != nil {
		t.Fatalf("failed to seed live_sim portfolio: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Portfolio{}, "id = ?", liveSim.ID) })

	liveSimTrade := models.Trade{
		ID: uuid.New(), UserID: userID, Mode: "live_sim", Symbol: "RELIANCE", Side: "sell",
		Qty: 10, Price: 1300, PnL: 500, ExecutedAt: from.Add(2 * time.Hour),
	}
	if err := db.Create(&liveSimTrade).Error; err != nil {
		t.Fatalf("failed to seed live_sim trade: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Trade{}, "id = ?", liveSimTrade.ID) })

	data := Generate(userID, "daily", from, to)

	if len(data.Modes) != 1 {
		t.Fatalf("len(data.Modes) = %d, want 1 (live_sim must not appear)", len(data.Modes))
	}
	if data.Modes[0].Mode != "paper" {
		t.Errorf("data.Modes[0].Mode = %q, want %q", data.Modes[0].Mode, "paper")
	}
	if data.TotalTrades != 0 {
		t.Errorf("TotalTrades = %d, want 0 -- the live_sim trade must not be counted", data.TotalTrades)
	}
	if data.TotalPnL != 0 {
		t.Errorf("TotalPnL = %v, want 0 -- the live_sim trade's PnL must not be counted", data.TotalPnL)
	}
}
