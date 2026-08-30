package ledger

import (
	"errors"
	"testing"
)

// A futures fill ties up FULL contract value in cash (Qty is in units, so
// notional = Qty*Price is already the contract value) and stamps the Position
// row with instrument type + lot size.
func TestApplyFillFuturesUsesFullContractValue(t *testing.T) {
	db := requireTestDB(t)
	userID, portfolioID := seedPortfolio(t, db, "paper", 5_000_000)

	// One lot of RELIANCE-FUT: lot size 250, price 2900 -> 250 units, Rs.7.25L.
	res, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE-FUT",
		Side: "buy", Qty: 250, Price: 2900,
		InstrumentType: "futures", LotSize: 250,
		PriceOf: fixedPrice(2900),
	})
	if err != nil {
		t.Fatalf("ApplyFill: %v", err)
	}
	if res.RealizedPnL != 0 {
		t.Errorf("RealizedPnL = %v on a buy", res.RealizedPnL)
	}

	pos, held := loadPosition(t, db, portfolioID, "RELIANCE-FUT")
	if !held {
		t.Fatal("no futures position row after a buy")
	}
	if pos.Qty != 250 || pos.AvgCost != 2900 {
		t.Errorf("position = {qty:%v avg:%v}, want {250 2900}", pos.Qty, pos.AvgCost)
	}
	if pos.InstrumentType != "futures" || pos.LotSize != 250 {
		t.Errorf("position instrument/lot = {%q %v}, want {futures 250}", pos.InstrumentType, pos.LotSize)
	}
	if pos.UnderlyingSymbol != "RELIANCE" {
		t.Errorf("position underlying = %q, want RELIANCE", pos.UnderlyingSymbol)
	}

	p := loadPortfolio(t, db, portfolioID)
	if p.Cash != 5_000_000-250*2900 {
		t.Errorf("cash = %v, want %v (full contract value out)", p.Cash, 5_000_000-250*2900.0)
	}
	if p.EquityValue != 250*2900 {
		t.Errorf("equity = %v, want %v", p.EquityValue, 250*2900.0)
	}

	// Add a second lot at a higher price -> blended avg cost.
	if _, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE-FUT",
		Side: "buy", Qty: 250, Price: 3100,
		InstrumentType: "futures", LotSize: 250,
		PriceOf: fixedPrice(3100),
	}); err != nil {
		t.Fatalf("second ApplyFill: %v", err)
	}
	pos, _ = loadPosition(t, db, portfolioID, "RELIANCE-FUT")
	if pos.Qty != 500 || pos.AvgCost != 3000 {
		t.Errorf("after add: {qty:%v avg:%v}, want {500 3000}", pos.Qty, pos.AvgCost)
	}

	// Partial sell of one lot realises (price - avg) * qty.
	res, err = ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE-FUT",
		Side: "sell", Qty: 250, Price: 3200,
		InstrumentType: "futures", LotSize: 250,
		PriceOf: fixedPrice(3200),
	})
	if err != nil {
		t.Fatalf("sell ApplyFill: %v", err)
	}
	if res.RealizedPnL != (3200-3000)*250 {
		t.Errorf("realised P&L = %v, want %v", res.RealizedPnL, (3200-3000)*250.0)
	}
}

func TestApplyFillRejectsNonLotFuturesQty(t *testing.T) {
	db := requireTestDB(t)
	userID, _ := seedPortfolio(t, db, "paper", 5_000_000)

	_, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE-FUT",
		Side: "buy", Qty: 300, Price: 2900, // 300 is not a multiple of 250
		InstrumentType: "futures", LotSize: 250,
		PriceOf: fixedPrice(2900),
	})
	if err == nil {
		t.Fatal("expected a rejection for a non-lot-multiple futures quantity")
	}
}

func TestApplyFillFuturesStillRejectsInsufficientCash(t *testing.T) {
	db := requireTestDB(t)
	userID, _ := seedPortfolio(t, db, "paper", 500_000) // can't afford one lot

	_, err := ApplyFill(Fill{
		UserID: userID, Mode: "paper", Symbol: "RELIANCE-FUT",
		Side: "buy", Qty: 250, Price: 2900,
		InstrumentType: "futures", LotSize: 250,
		PriceOf: fixedPrice(2900),
	})
	if !errors.Is(err, ErrInsufficientCash) {
		t.Fatalf("err = %v, want ErrInsufficientCash", err)
	}
}
