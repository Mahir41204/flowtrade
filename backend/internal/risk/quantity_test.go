package risk

import "testing"

// NSE cash equity trades in whole shares. Every quantity leaving this package
// used to be a raw notional/price float, which produced unplaceable broker
// orders and paper positions of 13.7429 shares.
func TestRoundBuyQtyFloorsToWholeShares(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		want float64
	}{
		{"floors down, never up", 13.9999, 13},
		{"exact stays exact", 13, 13},
		{"absorbs float noise below an integer", 2.9999999996, 3},
		{"below one share is nothing", 0.87, 0},
		{"zero", 0, 0},
		{"negative is nothing", -5, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RoundBuyQty(tc.in); got != tc.want {
				t.Errorf("RoundBuyQty(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestRoundSellQtyNeverExceedsHolding(t *testing.T) {
	if got := RoundSellQty(50, 10); got != 10 {
		t.Errorf("selling more than held should cap at the holding, got %v want 10", got)
	}
}

// A position written before whole-share rounding existed can be fractional.
// Flooring a full exit of one would strand the remainder permanently, so a
// full exit returns the true holding.
func TestRoundSellQtyExitsLegacyFractionalPositionExactly(t *testing.T) {
	const held = 13.7429
	if got := RoundSellQty(held, held); got != held {
		t.Errorf("full exit should sell the exact holding, got %v want %v", got, held)
	}
	if got := RoundSellQty(1000, held); got != held {
		t.Errorf("oversized exit should sell the exact holding, got %v want %v", got, held)
	}
}

func TestRoundSellQtyPartialFloors(t *testing.T) {
	if got := RoundSellQty(4.8, 10); got != 4 {
		t.Errorf("partial sell should floor to whole shares, got %v want 4", got)
	}
}

func TestRoundSellQtyWithNothingHeld(t *testing.T) {
	if got := RoundSellQty(5, 0); got != 0 {
		t.Errorf("selling with no holding should be 0, got %v", got)
	}
}

func TestAffordableQty(t *testing.T) {
	// Rs.10,000 at Rs.732.50 buys 13 shares (13.65 floored), not 13.65.
	if got := AffordableQty(10000, 732.50); got != 13 {
		t.Errorf("AffordableQty(10000, 732.50) = %v, want 13", got)
	}
	if got := AffordableQty(100, 732.50); got != 0 {
		t.Errorf("a notional smaller than one share should buy nothing, got %v", got)
	}
	if got := AffordableQty(1000, 0); got != 0 {
		t.Errorf("a zero price must not divide, got %v", got)
	}
}
