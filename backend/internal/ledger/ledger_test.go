package ledger

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"flowtrade/internal/audit"
	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireTestDB connects to TEST_DATABASE_URL and points database.DB at it,
// skipping the test when that env var is unset -- same contract as
// test/testutil.RequireDB, deliberately NOT imported from here: that
// package's router.go pulls in internal/api, which imports internal/ledger
// (see api/handlers/portfolio.go's Deposit) -- an internal test file
// (package ledger, not ledger_test) importing anything that imports ledger
// back is a real import cycle, not just a style question.
func requireTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.RequireDB(t, "ledger")
	database.DB = db
	return db
}

// seedPortfolio creates a fresh (user, mode) portfolio with the given
// starting cash and registers cleanup for it and anything under it.
func seedPortfolio(t *testing.T, db *gorm.DB, mode string, cash float64) (userID, portfolioID uuid.UUID) {
	t.Helper()
	userID = uuid.New()
	p := models.Portfolio{ID: uuid.New(), UserID: userID, Mode: mode, Cash: cash}
	if err := db.Create(&p).Error; err != nil {
		t.Fatalf("failed to seed portfolio: %v", err)
	}
	t.Cleanup(func() {
		db.Unscoped().Delete(&models.Position{}, "portfolio_id = ?", p.ID)
		db.Unscoped().Delete(&models.Portfolio{}, "id = ?", p.ID)
	})
	return userID, p.ID
}

func loadPortfolio(t *testing.T, db *gorm.DB, id uuid.UUID) models.Portfolio {
	t.Helper()
	var p models.Portfolio
	if err := db.First(&p, "id = ?", id).Error; err != nil {
		t.Fatalf("failed to reload portfolio: %v", err)
	}
	return p
}

func loadPosition(t *testing.T, db *gorm.DB, portfolioID uuid.UUID, symbol string) (models.Position, bool) {
	t.Helper()
	var pos models.Position
	err := db.Where("portfolio_id = ? AND symbol = ?", portfolioID, symbol).First(&pos).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.Position{}, false
	}
	if err != nil {
		t.Fatalf("failed to query position: %v", err)
	}
	return pos, true
}

// fixedPrice returns a priceOf function that reports the same price for
// every symbol -- enough for these tests, which only ever hold one symbol
// at a time.
func fixedPrice(price float64) func(string) float64 {
	return func(string) float64 { return price }
}

func TestApplyFillBuyCreatesPosition(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 100000)

	result, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE",
		Side: "buy", Qty: 10, Price: 2500, PriceOf: fixedPrice(2500),
	})
	if err != nil {
		t.Fatalf("ApplyFill: %v", err)
	}
	if result.PositionClosed {
		t.Error("PositionClosed = true on a buy that opened a new position")
	}
	if result.RealizedPnL != 0 {
		t.Errorf("RealizedPnL = %v on a buy, want 0", result.RealizedPnL)
	}

	pos, held := loadPosition(t, db, portfolioID, "RELIANCE")
	if !held {
		t.Fatal("no position row exists after a buy")
	}
	if pos.Qty != 10 || pos.AvgCost != 2500 {
		t.Errorf("position = {qty:%v avgCost:%v}, want {qty:10 avgCost:2500}", pos.Qty, pos.AvgCost)
	}

	p := loadPortfolio(t, db, portfolioID)
	wantCash := 100000.0 - 10*2500
	if p.Cash != wantCash {
		t.Errorf("portfolio cash = %v, want %v", p.Cash, wantCash)
	}
	if p.EquityValue != 10*2500 {
		t.Errorf("portfolio equity = %v, want %v (marked to the fixed price)", p.EquityValue, 10*2500.0)
	}
	if p.Version != 1 {
		t.Errorf("portfolio version = %d, want 1 after one fill", p.Version)
	}
}

func TestApplyFillBuyAveragesCostOnAdd(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 100000)

	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "TCS",
		Side: "buy", Qty: 10, Price: 3000, PriceOf: fixedPrice(3000),
	}); err != nil {
		t.Fatalf("first buy: %v", err)
	}
	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "TCS",
		Side: "buy", Qty: 10, Price: 4000, PriceOf: fixedPrice(4000),
	}); err != nil {
		t.Fatalf("second buy: %v", err)
	}

	pos, held := loadPosition(t, db, portfolioID, "TCS")
	if !held {
		t.Fatal("no position row after two buys")
	}
	// (10*3000 + 10*4000) / 20 = 3500
	if pos.Qty != 20 {
		t.Errorf("qty = %v, want 20", pos.Qty)
	}
	if pos.AvgCost != 3500 {
		t.Errorf("avg cost = %v, want 3500", pos.AvgCost)
	}
}

func TestApplyFillSellPartialKeepsAvgCost(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 100000)

	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "INFY",
		Side: "buy", Qty: 10, Price: 1500, PriceOf: fixedPrice(1500),
	}); err != nil {
		t.Fatalf("buy: %v", err)
	}

	result, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "INFY",
		Side: "sell", Qty: 4, Price: 1600, PriceOf: fixedPrice(1600),
	})
	if err != nil {
		t.Fatalf("partial sell: %v", err)
	}
	if result.PositionClosed {
		t.Error("PositionClosed = true on a partial sell")
	}
	wantPnL := (1600.0 - 1500.0) * 4
	if result.RealizedPnL != wantPnL {
		t.Errorf("RealizedPnL = %v, want %v", result.RealizedPnL, wantPnL)
	}

	pos, held := loadPosition(t, db, portfolioID, "INFY")
	if !held {
		t.Fatal("position row deleted on a partial sell")
	}
	if pos.Qty != 6 {
		t.Errorf("remaining qty = %v, want 6", pos.Qty)
	}
	if pos.AvgCost != 1500 {
		t.Errorf("avg cost after partial sell = %v, want unchanged 1500", pos.AvgCost)
	}

	p := loadPortfolio(t, db, portfolioID)
	wantCash := 100000.0 - 10*1500 + 4*1600
	if p.Cash != wantCash {
		t.Errorf("cash after partial sell = %v, want %v", p.Cash, wantCash)
	}
}

func TestApplyFillSellAllClosesPosition(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 100000)

	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "WIPRO",
		Side: "buy", Qty: 5, Price: 500, PriceOf: fixedPrice(500),
	}); err != nil {
		t.Fatalf("buy: %v", err)
	}

	result, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "WIPRO",
		Side: "sell", Qty: 5, Price: 550, PriceOf: fixedPrice(550),
	})
	if err != nil {
		t.Fatalf("full sell: %v", err)
	}
	if !result.PositionClosed {
		t.Error("PositionClosed = false selling the entire holding")
	}
	wantPnL := (550.0 - 500.0) * 5
	if result.RealizedPnL != wantPnL {
		t.Errorf("RealizedPnL = %v, want %v", result.RealizedPnL, wantPnL)
	}

	if _, held := loadPosition(t, db, portfolioID, "WIPRO"); held {
		t.Error("position row still exists after selling the entire holding")
	}

	p := loadPortfolio(t, db, portfolioID)
	if p.EquityValue != 0 {
		t.Errorf("equity after closing the only position = %v, want 0", p.EquityValue)
	}
}

func TestApplyFillRejectsInsufficientCash(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 1000)

	_, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE",
		Side: "buy", Qty: 10, Price: 2500, PriceOf: fixedPrice(2500),
	})
	if !errors.Is(err, ErrInsufficientCash) {
		t.Fatalf("err = %v, want ErrInsufficientCash", err)
	}

	// Nothing moved: no position, cash untouched.
	if _, held := loadPosition(t, db, portfolioID, "RELIANCE"); held {
		t.Error("a rejected buy created a position row")
	}
	p := loadPortfolio(t, db, portfolioID)
	if p.Cash != 1000 {
		t.Errorf("cash after a rejected buy = %v, want unchanged 1000", p.Cash)
	}
}

func TestApplyFillRejectsInsufficientPosition(t *testing.T) {
	db := requireTestDB(t)
	userID, _ := seedPortfolio(t, db, "paper", 100000)

	_, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "TCS",
		Side: "sell", Qty: 1, Price: 3000, PriceOf: fixedPrice(3000),
	})
	if !errors.Is(err, ErrInsufficientPosition) {
		t.Fatalf("err = %v, want ErrInsufficientPosition (selling something never held)", err)
	}
}

func TestApplyFillRejectsNonPositiveQtyOrPrice(t *testing.T) {
	db := requireTestDB(t)
	userID, _ := seedPortfolio(t, db, "paper", 100000)

	cases := []struct {
		name  string
		qty   float64
		price float64
	}{
		{"zero qty", 0, 100},
		{"negative qty", -5, 100},
		{"zero price", 5, 0},
		{"negative price", 5, -100},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ApplyFill(Fill{
				UserID: userID, Mode: "paper", Symbol: "TCS",
				Side: "buy", Qty: c.qty, Price: c.price, PriceOf: fixedPrice(100),
			})
			if err == nil {
				t.Error("expected an error, got nil")
			}
		})
	}
}

func TestApplyFillUnknownSideRejected(t *testing.T) {
	db := requireTestDB(t)
	userID, _ := seedPortfolio(t, db, "paper", 100000)

	_, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "TCS",
		Side: "short", Qty: 1, Price: 100, PriceOf: fixedPrice(100),
	})
	if err == nil {
		t.Error("expected an error for an unrecognized side, got nil")
	}
}

func TestApplyFillMissingPortfolioRejected(t *testing.T) {
	requireTestDB(t)
	_, err := ApplyFill(Fill{
		UserID: uuid.New(), Mode: "paper", Symbol: "TCS",
		Side: "buy", Qty: 1, Price: 100, PriceOf: fixedPrice(100),
	})
	if !errors.Is(err, ErrPortfolioMissing) {
		t.Fatalf("err = %v, want ErrPortfolioMissing", err)
	}
}

// A symbol priceOf can't price is held at cost, not marked to zero -- a
// data gap must not manufacture a phantom total loss.
func TestApplyFillHoldsUnpriceableSymbolAtCost(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 100000)

	noPrice := func(string) float64 { return 0 }
	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "TCS",
		Side: "buy", Qty: 10, Price: 3000, PriceOf: noPrice,
	}); err != nil {
		t.Fatalf("buy: %v", err)
	}

	p := loadPortfolio(t, db, portfolioID)
	if p.EquityValue != 30000 {
		t.Errorf("equity with no priceOf answer = %v, want cost basis 30000, not 0", p.EquityValue)
	}
}

func TestRevalueMarksToMarketWithoutTrading(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 100000)

	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "TCS",
		Side: "buy", Qty: 10, Price: 3000, PriceOf: fixedPrice(3000),
	}); err != nil {
		t.Fatalf("buy: %v", err)
	}

	// Market moved; nothing traded.
	if err := Revalue(portfolioID, fixedPrice(3300)); err != nil {
		t.Fatalf("Revalue: %v", err)
	}

	p := loadPortfolio(t, db, portfolioID)
	if p.EquityValue != 33000 {
		t.Errorf("equity after Revalue = %v, want 33000 (10 @ 3300)", p.EquityValue)
	}
	if p.CostBasis != 30000 {
		t.Errorf("cost basis after Revalue = %v, want unchanged 30000", p.CostBasis)
	}
	pos, _ := loadPosition(t, db, portfolioID, "TCS")
	if pos.Qty != 10 || pos.AvgCost != 3000 {
		t.Errorf("Revalue must not touch the position itself -- got {qty:%v avgCost:%v}", pos.Qty, pos.AvgCost)
	}
}

func TestDepositAddsCashToPaperOrLiveSim(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 0)

	p, err := Deposit(userID, "paper", 250000)
	if err != nil {
		t.Fatalf("Deposit: %v", err)
	}
	if p.Cash != 250000 {
		t.Errorf("returned cash = %v, want 250000", p.Cash)
	}

	reloaded := loadPortfolio(t, db, portfolioID)
	if reloaded.Cash != 250000 {
		t.Errorf("persisted cash = %v, want 250000", reloaded.Cash)
	}
	if reloaded.Version != 1 {
		t.Errorf("version after one deposit = %d, want 1", reloaded.Version)
	}

	// A second deposit adds on top rather than replacing.
	if _, err := Deposit(userID, "paper", 50000); err != nil {
		t.Fatalf("second Deposit: %v", err)
	}
	reloaded = loadPortfolio(t, db, portfolioID)
	if reloaded.Cash != 300000 {
		t.Errorf("cash after a second deposit = %v, want 300000", reloaded.Cash)
	}
}

func TestDepositRejectsLiveMode(t *testing.T) {
	requireTestDB(t)
	userID := uuid.New()
	_, err := Deposit(userID, "live", 1000)
	if !errors.Is(err, ErrLiveDepositNotAllowed) {
		t.Fatalf("err = %v, want ErrLiveDepositNotAllowed -- live cash must come from the broker, never this endpoint", err)
	}
}

func TestDepositRejectsNonPositiveAmount(t *testing.T) {
	requireTestDB(t)
	userID := uuid.New()
	for _, amount := range []float64{0, -100} {
		if _, err := Deposit(userID, "paper", amount); err == nil {
			t.Errorf("Deposit(amount=%v): expected an error, got nil", amount)
		}
	}
}

func TestDepositRejectsWhenNoPortfolioExists(t *testing.T) {
	requireTestDB(t)
	_, err := Deposit(uuid.New(), "paper", 1000)
	if !errors.Is(err, ErrPortfolioMissing) {
		t.Fatalf("err = %v, want ErrPortfolioMissing", err)
	}
}

// TestDepositsBetween covers what report.Generate and
// handlers.PortfolioHandler both lean on to keep a deposit from being
// misread as trading profit: sums audit_logs entries within [from, to),
// ignoring ones outside that window and ones for a different portfolio.
func TestDepositsBetween(t *testing.T) {
	db := requireTestDB(t)
	_, portfolioID := seedPortfolio(t, db, "paper", 0)
	_, otherPortfolioID := seedPortfolio(t, db, "paper", 0)

	base := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	seedDepositLog := func(portfolioID uuid.UUID, amount float64, at time.Time) {
		t.Helper()
		entry := models.AuditLog{
			ID: uuid.New(), Action: audit.ActionPortfolioDeposit,
			TargetType: "portfolio", TargetID: portfolioID.String(),
			After:     fmt.Sprintf(`{"amount":%v,"mode":"paper"}`, amount),
			CreatedAt: at,
		}
		if err := db.Create(&entry).Error; err != nil {
			t.Fatalf("failed to seed audit log: %v", err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(&models.AuditLog{}, "id = ?", entry.ID) })
	}

	seedDepositLog(portfolioID, 10000, base.Add(1*time.Hour))      // in range
	seedDepositLog(portfolioID, 5000, base.Add(2*time.Hour))       // in range
	seedDepositLog(portfolioID, 99999, base.Add(-1*time.Hour))     // before the window
	seedDepositLog(portfolioID, 88888, base.Add(48*time.Hour))     // after the window
	seedDepositLog(otherPortfolioID, 77777, base.Add(1*time.Hour)) // different portfolio

	got := DepositsBetween(portfolioID, base, base.Add(24*time.Hour))
	if got != 15000 {
		t.Errorf("DepositsBetween = %v, want 15000 (only the two in-range, same-portfolio entries)", got)
	}
}
