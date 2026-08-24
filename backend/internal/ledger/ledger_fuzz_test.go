package ledger

import (
	"errors"
	"math"
	"testing"

	"flowtrade/internal/database"
	"flowtrade/internal/models"
	"flowtrade/internal/testdb"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// requireFuzzTestDB is requireTestDB's *testing.F counterpart --
// requireTestDB (ledger_test.go) is typed to the concrete *testing.T, which
// *testing.F is not (despite satisfying the same Helper/Skip/Fatalf method
// set testdb.RequireDB actually needs), so it can't be reused directly from
// a Fuzz function's outer scope.
func requireFuzzTestDB(f *testing.F) *gorm.DB {
	f.Helper()
	db := testdb.RequireDB(f, "ledger")
	database.DB = db
	return db
}

// FuzzApplyFillBuyNeverOverdraws is the property test for the single
// invariant this whole package exists to guarantee on the buy side:
// whatever qty/price ApplyFill is asked to buy at, against a fixed
// starting cash balance, it must NEVER leave the portfolio's cash
// negative. Either the fill is affordable and both cash and the resulting
// position stay non-negative, or it's refused with ErrInsufficientCash and
// nothing changes -- there is no third outcome. Leverage is 0x by policy
// (see risk.CheckExposure's own doc comment), so this is a hard invariant,
// not a soft one.
//
// Run the seed corpus only (fast, deterministic -- what `go test ./...`
// and CI do): go test ./internal/ledger/ -run=FuzzApplyFillBuyNeverOverdraws
// Actually fuzz for new edge cases (slower, opt-in, needs
// TEST_DATABASE_URL): go test ./internal/ledger/
// -fuzz=FuzzApplyFillBuyNeverOverdraws -fuzztime=30s
func FuzzApplyFillBuyNeverOverdraws(f *testing.F) {
	db := requireFuzzTestDB(f)

	// Seed corpus: the boundary values a hand-written table test would
	// pick, so the default (non-fuzzing) `go test` run already exercises
	// them without needing an active fuzzing session.
	f.Add(1.0, 100.0)             // ordinary affordable buy
	f.Add(1000.0, 100.0)          // exactly at the 100,000 starting cash boundary
	f.Add(1000.01, 100.0)         // just over the boundary -- must be refused
	f.Add(0.1, 999999.0)          // fractional qty, huge price
	f.Add(1e9, 1e9)               // wildly unaffordable
	f.Add(1.0, math.MaxFloat64/2) // near float64 overflow in qty*price

	const startingCash = 100_000.0

	f.Fuzz(func(t *testing.T, qty, price float64) {
		// ApplyFill's own precondition -- fuzzing values it already
		// rejects up front tells us nothing new about the invariant below.
		if !(qty > 0) || !(price > 0) {
			return
		}
		// NaN/Inf are not real market inputs (referencePrice/tradeablePrice
		// in internal/engine already refuse anything that isn't a real
		// stored bar before a qty/price ever reaches this package) -- skip
		// rather than assert behavior for values that can't occur on any
		// real call path.
		if math.IsNaN(qty) || math.IsInf(qty, 0) || math.IsNaN(price) || math.IsInf(price, 0) {
			return
		}
		notional := qty * price
		if math.IsInf(notional, 0) {
			return // qty*price itself overflowed float64 -- not a real scenario
		}

		userID, portfolioID := seedPortfolio(t, db, "paper", startingCash)

		fill, err := ApplyFill(Fill{
			UserID: userID, Mode: "paper", Symbol: "FUZZTEST", Side: "buy",
			Qty: qty, Price: price, PriceOf: fixedPrice(price),
		})

		portfolio := loadPortfolio(t, db, portfolioID)

		if err != nil {
			if !errors.Is(err, ErrInsufficientCash) {
				t.Fatalf("ApplyFill(qty=%v, price=%v) failed with an unexpected error: %v", qty, price, err)
			}
			if portfolio.Cash != startingCash {
				t.Fatalf("ApplyFill(qty=%v, price=%v) was refused (ErrInsufficientCash) but cash changed anyway: %v -> %v",
					qty, price, startingCash, portfolio.Cash)
			}
			return
		}

		if portfolio.Cash < 0 {
			t.Fatalf("ApplyFill(qty=%v, price=%v) left cash negative: %v (notional was %v against starting cash %v)",
				qty, price, portfolio.Cash, notional, startingCash)
		}
		if fill.Position.Qty < 0 {
			t.Fatalf("ApplyFill(qty=%v, price=%v) left a negative position: %v", qty, price, fill.Position.Qty)
		}
	})
}

// seedPosition creates a held position directly (bypassing ApplyFill,
// which is the thing under test) for the sell-side fuzz target below.
func seedPosition(t *testing.T, db *gorm.DB, portfolioID, userID uuid.UUID, symbol string, qty, avgCost float64) {
	t.Helper()
	pos := models.Position{
		ID: uuid.New(), PortfolioID: portfolioID, UserID: userID, Mode: "paper",
		Symbol: symbol, Qty: qty, AvgCost: avgCost,
	}
	if err := db.Create(&pos).Error; err != nil {
		t.Fatalf("failed to seed position: %v", err)
	}
}

// FuzzApplyFillSellNeverOverdraftsPosition is the sell-side mirror: given a
// fixed held quantity, no fuzzed sell qty may ever leave the position
// negative (this platform is long-only -- see CLAUDE.md's whole-shares/no-
// short-selling posture throughout risk/*). Either the sell is covered by
// what's held and the remaining position is non-negative, or it's refused
// with ErrInsufficientPosition and nothing changes.
func FuzzApplyFillSellNeverOverdraftsPosition(f *testing.F) {
	db := requireFuzzTestDB(f)

	f.Add(1.0)    // ordinary partial sell
	f.Add(100.0)  // exactly the held quantity
	f.Add(100.01) // just over -- must be refused
	f.Add(0.001)  // tiny fractional sell
	f.Add(1e9)    // wildly oversized sell

	const heldQty = 100.0
	const avgCost = 100.0
	const sellPrice = 100.0

	f.Fuzz(func(t *testing.T, sellQty float64) {
		if !(sellQty > 0) || math.IsNaN(sellQty) || math.IsInf(sellQty, 0) {
			return
		}

		userID, portfolioID := seedPortfolio(t, db, "paper", 0)
		seedPosition(t, db, portfolioID, userID, "FUZZTEST", heldQty, avgCost)

		_, err := ApplyFill(Fill{
			UserID: userID, Mode: "paper", Symbol: "FUZZTEST", Side: "sell",
			Qty: sellQty, Price: sellPrice, PriceOf: fixedPrice(sellPrice),
		})

		pos, held := loadPosition(t, db, portfolioID, "FUZZTEST")

		if err != nil {
			if !errors.Is(err, ErrInsufficientPosition) {
				t.Fatalf("ApplyFill(sell qty=%v) failed with an unexpected error: %v", sellQty, err)
			}
			if !held || pos.Qty != heldQty {
				t.Fatalf("ApplyFill(sell qty=%v) was refused (ErrInsufficientPosition) but the position changed anyway", sellQty)
			}
			return
		}

		if held && pos.Qty < 0 {
			t.Fatalf("ApplyFill(sell qty=%v) left a negative position: %v", sellQty, pos.Qty)
		}
	})
}
