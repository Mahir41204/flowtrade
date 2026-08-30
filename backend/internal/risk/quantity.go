package risk

import "math"

// ---------------------------------------------------------------------------
// WHOLE-SHARE QUANTITIES
// ---------------------------------------------------------------------------
// NSE cash equity trades in whole shares. There is no such thing as buying
// 13.7429 units of RELIANCE.
//
// Every quantity in this engine used to be a raw `notional / price` float,
// passed straight through to the broker adapter as Motilal Oswal's
// `quantityinlot` (see internal/broker/motilaloswal/trading.go) and straight
// into the simulated ledger as a Position.Qty. Two separate failures came out
// of that:
//
//   - A real order carrying a fractional quantity is rejected or silently
//     mangled by the broker. Nothing downstream of sizing was ever going to
//     produce a placeable order.
//   - The paper ledger happily booked 13.7429 shares and computed P&L on
//     them, so the entire simulated track record described positions that
//     could not exist. The user was never even shown the discrepancy, because
//     the fill notification formats quantity as "%.0f".
//
// Rounding therefore has to happen inside the Risk Engine, at the point the
// final quantity is decided, not cosmetically at the display layer.
// ---------------------------------------------------------------------------

// qtyEpsilon absorbs float representation noise so a quantity that is
// arithmetically 3.0 but computed as 2.9999999996 floors to 3, not 2.
const qtyEpsilon = 1e-9

// RoundToLot floors qty to a whole multiple of lotSize.
//
// This is the futures generalisation of RoundBuyQty: NSE cash equity trades in
// whole shares (lot size 1), NSE single-stock futures trade in exchange-set
// lots (per-stock, revised roughly quarterly -- see marketdata.LotSizeFor).
// Quantities in this engine are always in UNITS (lots x lotSize), so a "1 lot"
// RELIANCE-FUT order with lot size 500 is qty 500; the constraint futures add
// is only that qty must be a whole multiple of lotSize.
//
// lotSize <= 1 reproduces RoundBuyQty exactly, so every existing whole-share
// caller keeps its behaviour by passing a lot size that resolves to 1.
func RoundToLot(qty, lotSize float64) float64 {
	if qty <= 0 {
		return 0
	}
	if lotSize <= 1 {
		return math.Floor(qty + qtyEpsilon)
	}
	lots := math.Floor(qty/lotSize + qtyEpsilon)
	if lots <= 0 {
		return 0
	}
	return lots * lotSize
}

// AffordableLotQty is RoundToLot expressed in money: the largest whole number
// of lot-multiples `notional` buys at `price`. (notional, price, 1) is
// AffordableQty unchanged.
func AffordableLotQty(notional, price, lotSize float64) float64 {
	if notional <= 0 || price <= 0 {
		return 0
	}
	return RoundToLot(notional/price, lotSize)
}

// RoundSellToLot is RoundSellQty generalised to lots: floor the sell to a lot
// multiple, never exceed the holding, and return the EXACT held quantity on a
// full exit (the legacy-fractional-dust rule -- see RoundSellQty). lotSize <= 1
// reproduces RoundSellQty.
func RoundSellToLot(qty, held, lotSize float64) float64 {
	if qty <= 0 || held <= 0 {
		return 0
	}
	if qty >= held-qtyEpsilon {
		return held // full exit, including any legacy fractional / sub-lot remainder
	}
	rounded := RoundToLot(qty, lotSize)
	if rounded > held {
		return RoundToLot(held, lotSize)
	}
	return rounded
}

// RoundBuyQty converts a desired buy quantity into whole shares.
//
// Floors rather than rounds to nearest, deliberately: rounding up would spend
// more than the exposure/budget headroom the pipeline just finished computing,
// which is the one direction a risk engine must never err in. Returns 0 when
// the sized notional can't afford a single share -- the caller treats that as
// "no meaningful increment", not as a rejection.
func RoundBuyQty(qty float64) float64 {
	return RoundToLot(qty, 1)
}

// RoundSellQty converts a desired sell quantity into whole shares, given how
// much is actually held.
//
// Two rules beyond flooring, both about not stranding a position:
//
//   - A sell is never larger than the holding. Overselling would be a short
//     position, which this platform does not permit at all (leverage is 0x by
//     policy, see CheckExposure).
//   - When the request is for effectively the whole position, the EXACT held
//     quantity is returned rather than a floored one. Positions written before
//     whole-share rounding existed can be fractional (e.g. 13.7429 shares);
//     flooring a full exit of one of those to 13 would leave 0.7429 shares
//     permanently stuck, un-exitable and invisible. Selling the true holding
//     is both correct and how the legacy dust gets cleaned up.
func RoundSellQty(qty, held float64) float64 {
	return RoundSellToLot(qty, held, 1)
}

// AffordableQty is RoundBuyQty expressed in money: the largest whole number
// of shares `notional` buys at `price`. Kept separate so callers reason in
// the unit they actually have -- the sizing stage works in notional, the
// order works in shares.
func AffordableQty(notional, price float64) float64 {
	return AffordableLotQty(notional, price, 1)
}
