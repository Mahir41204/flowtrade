package risk

import (
	"testing"
	"time"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it.
// Deliberately not test/testutil (see ledger_test.go's identical helper
// elsewhere in this codebase for why): that package's router.go pulls in
// internal/api, which imports internal/risk -- an internal test file
// (package risk, not risk_test) importing anything that imports risk back
// is a real import cycle, not just a style question.
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "risk")
	database.DB = db
	return db
}

func seedTrade(t *testing.T, db *gorm.DB, userID uuid.UUID, mode string, pnl float64, at time.Time) {
	t.Helper()
	tr := models.Trade{
		ID: uuid.New(), UserID: userID, Mode: mode, Symbol: "TEST",
		Side: "sell", Qty: 1, Price: 100, PnL: pnl, ExecutedAt: at,
	}
	if err := db.Create(&tr).Error; err != nil {
		t.Fatalf("failed to seed trade: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&models.Trade{}, "id = ?", tr.ID) })
}

// TestPnLSincePctFallbackUsesRealizedTrades is the regression test for the
// "column pnl does not exist" bug (SQLSTATE 42703): pnlSincePct's fallback
// path (no PortfolioHistory snapshot before `since`, the case for any
// portfolio the engine hasn't snapshotted yet) used the wrong raw-SQL
// column name, so the query errored on every call, the error was never
// checked, and the function always returned 0% regardless of real trading
// losses -- silently disarming the drawdown circuit breaker for exactly
// the portfolios it most needs to protect (ones without history yet).
func TestPnLSincePctFallbackUsesRealizedTrades(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()
	since := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)

	// No PortfolioHistory row exists for this user at all, so
	// equityAtPeriodStart returns 0 and pnlSincePct must take the fallback
	// path -- exactly the scenario that used to error silently.
	seedTrade(t, db, userID, "paper", -3000, since.Add(1*time.Hour))
	seedTrade(t, db, userID, "paper", -2000, since.Add(2*time.Hour))
	seedTrade(t, db, userID, "paper", 500, since.Add(3*time.Hour)) // net -4500

	portfolioValue := 100000.0
	got := pnlSincePct(userID, "paper", portfolioValue, since)
	want := (-4500.0 / portfolioValue) * 100 // -4.5%

	if got != want {
		t.Errorf("pnlSincePct with no prior snapshot = %v, want %v (a real -4500 realized loss must be visible, not silently reported as 0%%)", got, want)
	}
	if got == 0 {
		t.Error("pnlSincePct returned exactly 0 -- this is the bug's own failure mode (SQL error swallowed, zero-value totalPnl)")
	}
}

// TestPnLSincePctFallbackIgnoresTradesBeforeWindow confirms the fallback
// query's own WHERE clause (executed_at >= since) is still correct after
// the column-name fix -- a trade from before the window must not count.
func TestPnLSincePctFallbackIgnoresTradesBeforeWindow(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()
	since := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)

	seedTrade(t, db, userID, "paper", -99999, since.Add(-1*time.Hour)) // before the window
	seedTrade(t, db, userID, "paper", -100, since.Add(1*time.Hour))    // in the window

	got := pnlSincePct(userID, "paper", 100000, since)
	want := (-100.0 / 100000.0) * 100

	if got != want {
		t.Errorf("pnlSincePct = %v, want %v -- a trade from before `since` must not be counted", got, want)
	}
}

// TestPnLSincePctFallbackIgnoresOtherUsersAndModes confirms the query is
// still correctly scoped per (user, mode) after the fix.
func TestPnLSincePctFallbackIgnoresOtherUsersAndModes(t *testing.T) {
	db := requireTestDB(t)
	userID := uuid.New()
	otherUserID := uuid.New()
	since := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)

	seedTrade(t, db, userID, "paper", -100, since.Add(1*time.Hour))
	seedTrade(t, db, userID, "live", -99999, since.Add(1*time.Hour))       // wrong mode
	seedTrade(t, db, otherUserID, "paper", -88888, since.Add(1*time.Hour)) // wrong user

	got := pnlSincePct(userID, "paper", 100000, since)
	want := (-100.0 / 100000.0) * 100

	if got != want {
		t.Errorf("pnlSincePct = %v, want %v -- another user's or another mode's trades must not be counted", got, want)
	}
}
