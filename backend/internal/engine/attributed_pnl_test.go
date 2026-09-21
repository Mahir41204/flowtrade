package engine

import (
	"testing"
	"time"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// TestAttributedRealizedPnLUsesTrueCostBasisAfterPartialSellAndRebuy is the
// regression for the 2026-09-21 HeldLots fix: attributedRealizedPnL stamps
// this onto the Trade row for every attributed sell (manual or
// strategy-driven), and from there feeds CreditAutomationCapital and every
// drawdown/P&L figure derived from Trade.PnL -- so a wrong cost basis here
// silently corrupts real accounting, not just a display.
//
// Buy 100@100, sell 50@150 (realized +2500, cost basis of the other 50
// untouched), buy 50 more@200 (100 held @ true cost 150/share), then sell
// all 100@180: realized P&L must be (180-150)*100 = 3000, not the old
// buggy formula's (180-133.33)*100 ~= 4667.
func TestAttributedRealizedPnLUsesTrueCostBasisAfterPartialSellAndRebuy(t *testing.T) {
	db := requireTestDB(t)
	automationID, userID := uuid.New(), uuid.New()
	base := time.Now()

	seed := func(side string, qty, price float64, at time.Time) {
		trade := models.Trade{
			ID: uuid.New(), UserID: userID, AutomationID: &automationID, Mode: "paper",
			Symbol: "RELIANCE", Side: side, Qty: qty, Price: price, ExecutedAt: at,
		}
		if err := db.Create(&trade).Error; err != nil {
			t.Fatalf("failed to seed %s trade: %v", side, err)
		}
	}
	seed("buy", 100, 100, base)
	seed("sell", 50, 150, base.Add(time.Minute))
	seed("buy", 50, 200, base.Add(2*time.Minute))

	got := attributedRealizedPnL(automationID, "RELIANCE", 100, 180, -99999)
	if want := 3000.0; got < want-0.01 || got > want+0.01 {
		t.Errorf("attributedRealizedPnL = %.2f, want %.2f (the old buggy avg-cost formula would give ~4666.67)", got, want)
	}
}

// TestAttributedRealizedPnLFallsBackWithNoLot confirms the safety fallback
// still works: an automation with no lot on file for the symbol must not
// fabricate a P&L number from nothing.
func TestAttributedRealizedPnLFallsBackWithNoLot(t *testing.T) {
	requireTestDB(t)
	automationID := uuid.New()

	got := attributedRealizedPnL(automationID, "UNTRADED", 10, 100, -42)
	if got != -42 {
		t.Errorf("attributedRealizedPnL = %v, want the fallback -42 when no lot is on file", got)
	}
}
