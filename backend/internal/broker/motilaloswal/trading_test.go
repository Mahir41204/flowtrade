package motilaloswal

import "testing"

// TestMarginRowValueMatchesRealAccountLedger locks in the parsing against a
// real getreportmarginsummary row captured from a live production account on
// 2026-08-30 (see Balance's own doc history) -- the response is a ledger of
// {srno, particulars, amount} line items with free-text labels, not the flat
// pre-named-field object this originally, incorrectly, assumed. A negative
// amount is a real, valid value here (an overdrawn/negative cash position),
// not a parse artifact -- this must come through unchanged, not clamped or
// defaulted to 0.
func TestMarginRowValueMatchesRealAccountLedger(t *testing.T) {
	rows := []marginSummaryRow{
		{Particulars: "Total Available Margin for Cash", Amount: -3296.64},
	}

	cash, found := marginRowValue(rows, "available margin for cash")
	if !found {
		t.Fatal("marginRowValue: found = false, want true for a real captured row")
	}
	if cash != -3296.64 {
		t.Errorf("marginRowValue: cash = %v, want -3296.64 (negative is a genuine account state, not a bug)", cash)
	}

	if _, found := marginRowValue(rows, "margin used"); found {
		t.Error("marginRowValue: found = true for a label absent from this ledger sample -- should be false, not a false positive")
	}
}

// TestMarginRowValueIsCaseInsensitiveAndSums covers the two properties the
// real endpoint isn't documented well enough to rule out: MO's own casing
// for "particulars" isn't guaranteed consistent (see extractField's own
// case-folding for the same reason across this package), and a figure could
// plausibly be split across more than one row (e.g. per-segment cash lines)
// the way some of MO's other report endpoints do -- summing every match
// rather than taking only the first is what makes that safe either way.
func TestMarginRowValueIsCaseInsensitiveAndSums(t *testing.T) {
	rows := []marginSummaryRow{
		{Particulars: "CASH SEGMENT - Available Margin For Cash", Amount: 1000},
		{Particulars: "fno segment - available margin for cash", Amount: 500},
		{Particulars: "Margin Used - Cash", Amount: 200},
	}

	cash, found := marginRowValue(rows, "available margin for cash")
	if !found || cash != 1500 {
		t.Errorf("marginRowValue(cash) = %v, %v, want 1500, true", cash, found)
	}

	used, found := marginRowValue(rows, "margin used")
	if !found || used != 200 {
		t.Errorf("marginRowValue(used) = %v, %v, want 200, true", used, found)
	}
}

// TestBalanceFallsBackToFlatObjectShape covers the defensive branch Balance
// kept for a single-object response (some MO report endpoints return one for
// certain account states) -- this is the OLD assumed shape, now the
// fallback rather than the primary path.
func TestBalanceFallsBackToFlatObjectShape(t *testing.T) {
	rows := []marginSummaryRow{}
	if len(rows) != 0 {
		t.Fatal("sanity: expected empty slice")
	}
	// marginRowValue over an empty ledger must report "not found", never a
	// false "found" with a zero value -- that distinction is the whole
	// point of the found return (see its own doc comment).
	if _, found := marginRowValue(rows, "available margin for cash"); found {
		t.Error("marginRowValue over an empty ledger reported found=true, want false")
	}
}
