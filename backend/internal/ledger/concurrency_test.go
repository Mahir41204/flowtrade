package ledger

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// These are the concurrency tests ledger.go's own package doc comment
// describes the whole package as existing to make safe: "the engine held
// its copy across an entire tick's order loop while a manual trade could be
// doing the same thing concurrently, so whichever wrote last silently
// discarded the other's cash movement." engine.SimulationRuntime's tick
// loop and api/handlers/manual_trade.go both call ApplyFill directly
// against the same entry point this package exposes, so exercising
// ApplyFill itself under real concurrent goroutines -- rather than trying
// to spin up the engine and the HTTP handler together -- is what actually
// proves the FOR UPDATE row lock serializes them, without depending on
// either caller's own unrelated logic.

// TestApplyFillSerializesConcurrentBuysAgainstTheSamePortfolio fires many
// goroutines at ApplyFill for the SAME portfolio and symbol at once --
// exactly the shape of a manual buy racing an engine-tick buy for the same
// automation, or two automations sharing a portfolio racing each other.
// Round numbers throughout (qty/price both whole numbers) so the final
// assertions can compare for exact equality rather than tolerate float
// drift -- a real lost update would show up as a wrong total, not a
// rounding difference, so there is no reason to blur the comparison.
func TestApplyFillSerializesConcurrentBuysAgainstTheSamePortfolio(t *testing.T) {
	db := requireTestDB(t)
	const workers = 25
	const qty = 2.0
	const price = 100.0
	startingCash := float64(workers)*qty*price + 5000 // headroom so every buy is affordable

	userID, portfolioID := seedPortfolio(t, db, "paper", startingCash)

	var wg sync.WaitGroup
	var succeeded int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := ApplyFill(Fill{
				UserID: userID, Mode: "paper", Symbol: "TCS", Side: "buy",
				Qty: qty, Price: price, PriceOf: fixedPrice(price),
			})
			if err != nil {
				t.Errorf("concurrent buy failed unexpectedly: %v", err)
				return
			}
			atomic.AddInt64(&succeeded, 1)
		}()
	}
	wg.Wait()

	if succeeded != workers {
		t.Fatalf("succeeded = %d, want all %d buys to succeed (enough cash was seeded for every one)", succeeded, workers)
	}

	finalPortfolio := loadPortfolio(t, db, portfolioID)
	wantCash := startingCash - float64(workers)*qty*price
	if finalPortfolio.Cash != wantCash {
		t.Errorf("final Cash = %v, want %v -- a lost update would leave this higher than expected (a concurrent write silently discarded)", finalPortfolio.Cash, wantCash)
	}
	// One increment per successful commit -- if two goroutines' writes ever
	// interleaved instead of serializing, this would undercount relative to
	// `succeeded` even though every individual ApplyFill call reported success.
	if int64(finalPortfolio.Version) != succeeded {
		t.Errorf("final Version = %d, want %d (one per successful commit)", finalPortfolio.Version, succeeded)
	}

	pos, held := loadPosition(t, db, portfolioID, "TCS")
	if !held {
		t.Fatal("position not found after concurrent buys")
	}
	wantQty := float64(workers) * qty
	if pos.Qty != wantQty {
		t.Errorf("final position Qty = %v, want %v -- a lost update would leave this lower than expected", pos.Qty, wantQty)
	}
}

// TestApplyFillNeverOverdrawsUnderConcurrentBuys is the sharpest version of
// the race ledger.go's doc comment warns about: seed EXACTLY enough cash
// for some, but not all, of a burst of concurrent buys, and confirm the
// portfolio never goes into overdraft. A naive read-modify-write (read
// Cash, check it in Go, write Cash - notional) would let every goroutine's
// check pass against the SAME stale cash figure, together spending money
// that was never really there -- exactly "money created ... by a race".
// The FOR UPDATE lock instead makes each goroutine's check see the
// PREVIOUS goroutine's already-committed cash, so only as many buys as
// cash actually allows can ever succeed.
func TestApplyFillNeverOverdrawsUnderConcurrentBuys(t *testing.T) {
	db := requireTestDB(t)
	const workers = 25
	const affordable = 10 // exactly this many of the `workers` buys can be afforded
	const qty = 1.0
	const price = 100.0
	startingCash := float64(affordable) * qty * price

	userID, portfolioID := seedPortfolio(t, db, "paper", startingCash)

	var wg sync.WaitGroup
	var succeeded, rejected int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := ApplyFill(Fill{
				UserID: userID, Mode: "paper", Symbol: "INFY", Side: "buy",
				Qty: qty, Price: price, PriceOf: fixedPrice(price),
			})
			switch {
			case err == nil:
				atomic.AddInt64(&succeeded, 1)
			case errors.Is(err, ErrInsufficientCash):
				atomic.AddInt64(&rejected, 1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if succeeded != affordable {
		t.Errorf("succeeded = %d, want exactly %d -- more than that means the lock let concurrent buys overdraw the account", succeeded, affordable)
	}
	if succeeded+rejected != workers {
		t.Errorf("succeeded(%d) + rejected(%d) = %d, want %d -- every call must resolve to one or the other, no silent drops", succeeded, rejected, succeeded+rejected, workers)
	}

	finalPortfolio := loadPortfolio(t, db, portfolioID)
	if finalPortfolio.Cash < 0 {
		t.Fatalf("final Cash = %v -- the account went into overdraft, the exact race this package's row lock exists to prevent", finalPortfolio.Cash)
	}
	if finalPortfolio.Cash != 0 {
		t.Errorf("final Cash = %v, want exactly 0 (every affordable buy should have consumed all seeded cash)", finalPortfolio.Cash)
	}
}

// TestApplyFillAndDepositRaceTheSamePortfolioWithoutLosingEither races a
// deposit (the user's own "add cash" action) against concurrent buys on the
// SAME portfolio -- Deposit takes the identical FOR UPDATE lock ApplyFill
// does (see Deposit's own doc comment), so this proves the two different
// call sites serialize against EACH OTHER, not just against themselves.
func TestApplyFillAndDepositRaceTheSamePortfolioWithoutLosingEither(t *testing.T) {
	db := requireTestDB(t)
	const buys = 15
	const qty = 1.0
	const price = 50.0
	const depositAmount = 200.0
	startingCash := float64(buys)*qty*price + 1000

	userID, portfolioID := seedPortfolio(t, db, "paper", startingCash)

	var wg sync.WaitGroup
	for i := 0; i < buys; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ApplyFill(Fill{
				UserID: userID, Mode: "paper", Symbol: "RELIANCE", Side: "buy",
				Qty: qty, Price: price, PriceOf: fixedPrice(price),
			}); err != nil {
				t.Errorf("concurrent buy failed: %v", err)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := Deposit(userID, "paper", depositAmount); err != nil {
			t.Errorf("concurrent deposit failed: %v", err)
		}
	}()
	wg.Wait()

	finalPortfolio := loadPortfolio(t, db, portfolioID)
	wantCash := startingCash - float64(buys)*qty*price + depositAmount
	if finalPortfolio.Cash != wantCash {
		t.Errorf("final Cash = %v, want %v -- the deposit or a buy was lost to a race between the two call sites", finalPortfolio.Cash, wantCash)
	}
}
