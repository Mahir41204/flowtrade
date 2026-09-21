package risk

import (
	"testing"
	"time"

	"flowtrade/internal/models"

	"github.com/google/uuid"
)

// seedTradeAt seeds one trade at an explicit timestamp -- seedBuyTrade
// (pipeline_test.go) always uses time.Now(), which can't express an ordered
// buy/sell/buy sequence the way HeldLots' weighted-average replay needs to
// be tested against.
func seedTradeAt(t *testing.T, automationID, userID uuid.UUID, symbol, side string, qty, price float64, at time.Time) {
	t.Helper()
	db := requireTestDB(t)
	trade := models.Trade{
		ID: uuid.New(), UserID: userID, AutomationID: &automationID, Mode: "paper",
		Symbol: symbol, Side: side, Qty: qty, Price: price, ExecutedAt: at,
	}
	if err := db.Create(&trade).Error; err != nil {
		t.Fatalf("failed to seed %s trade: %v", side, err)
	}
}

// TestHeldLotsSimpleBuyIsItsOwnAverageCost is the base case: one buy, no
// sells, average cost is just that buy's price.
func TestHeldLotsSimpleBuyIsItsOwnAverageCost(t *testing.T) {
	automationID, userID := uuid.New(), uuid.New()
	base := time.Now()
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 10, 1000, base)

	lots := HeldLots(automationID)
	lot, ok := lots["RELIANCE"]
	if !ok {
		t.Fatal("expected a RELIANCE lot")
	}
	if lot.Qty != 10 || lot.AvgBuyPrice != 1000 {
		t.Errorf("lot = %+v, want {Qty:10 AvgBuyPrice:1000}", lot)
	}
}

// TestHeldLotsWeightedAverageSurvivesAPartialSellAndRebuy is the core
// regression test for the 2026-09-21 bug: buy 100@100, sell 50@150, buy 50
// more@200. 100 shares are actually held. The true cost basis is
// (50*100 + 50*200)/100 = 150/share -- NOT the old formula's
// lifetime-buy-notional/lifetime-buy-qty of (100*100+50*200)/150 = 133.33,
// which double-counts the 50 shares already sold.
func TestHeldLotsWeightedAverageSurvivesAPartialSellAndRebuy(t *testing.T) {
	automationID, userID := uuid.New(), uuid.New()
	base := time.Now()
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 100, 100, base)
	seedTradeAt(t, automationID, userID, "RELIANCE", "sell", 50, 150, base.Add(time.Minute))
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 50, 200, base.Add(2*time.Minute))

	lot, ok := HeldLots(automationID)["RELIANCE"]
	if !ok {
		t.Fatal("expected a RELIANCE lot")
	}
	if lot.Qty != 100 {
		t.Errorf("Qty = %v, want 100", lot.Qty)
	}
	if want := 150.0; lot.AvgBuyPrice < want-0.01 || lot.AvgBuyPrice > want+0.01 {
		t.Errorf("AvgBuyPrice = %.2f, want %.2f (the old buggy formula would give 133.33)", lot.AvgBuyPrice, want)
	}
}

// TestHeldLotsFullExitThenRebuyStartsAFreshLot confirms a full flat-out
// doesn't leave the old average cost lingering to blend into a later,
// unrelated buy.
func TestHeldLotsFullExitThenRebuyStartsAFreshLot(t *testing.T) {
	automationID, userID := uuid.New(), uuid.New()
	base := time.Now()
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 10, 1000, base)
	seedTradeAt(t, automationID, userID, "RELIANCE", "sell", 10, 1500, base.Add(time.Minute))
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 5, 2000, base.Add(2*time.Minute))

	lot, ok := HeldLots(automationID)["RELIANCE"]
	if !ok {
		t.Fatal("expected a RELIANCE lot")
	}
	if lot.Qty != 5 || lot.AvgBuyPrice != 2000 {
		t.Errorf("lot = %+v, want {Qty:5 AvgBuyPrice:2000} -- the closed-out first lot must not blend into the new one", lot)
	}
}

// TestHeldLotsOmitsFlatSymbols confirms a fully-exited symbol doesn't appear
// in the map at all (distinct from appearing with Qty 0).
func TestHeldLotsOmitsFlatSymbols(t *testing.T) {
	automationID, userID := uuid.New(), uuid.New()
	base := time.Now()
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 10, 1000, base)
	seedTradeAt(t, automationID, userID, "RELIANCE", "sell", 10, 1200, base.Add(time.Minute))

	if _, ok := HeldLots(automationID)["RELIANCE"]; ok {
		t.Error("expected no RELIANCE entry once the position is fully flat")
	}
}

// TestHeldLotsTracksSymbolsIndependently confirms one symbol's trade history
// never bleeds into another's average cost.
func TestHeldLotsTracksSymbolsIndependently(t *testing.T) {
	automationID, userID := uuid.New(), uuid.New()
	base := time.Now()
	seedTradeAt(t, automationID, userID, "RELIANCE", "buy", 10, 1000, base)
	seedTradeAt(t, automationID, userID, "TCS", "buy", 5, 3000, base.Add(time.Minute))

	lots := HeldLots(automationID)
	if lots["RELIANCE"].Qty != 10 || lots["RELIANCE"].AvgBuyPrice != 1000 {
		t.Errorf("RELIANCE lot = %+v, want {Qty:10 AvgBuyPrice:1000}", lots["RELIANCE"])
	}
	if lots["TCS"].Qty != 5 || lots["TCS"].AvgBuyPrice != 3000 {
		t.Errorf("TCS lot = %+v, want {Qty:5 AvgBuyPrice:3000}", lots["TCS"])
	}
}
