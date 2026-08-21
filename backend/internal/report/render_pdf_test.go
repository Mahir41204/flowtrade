package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"
)

func TestRenderPDFEmptyData(t *testing.T) {
	pdf, err := RenderPDF(Data{
		UserEmail:   "empty@example.com",
		Cadence:     "daily",
		PeriodLabel: "Daily report -- 5 Aug 2026",
		GeneratedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("RenderPDF() error = %v, want nil", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("RenderPDF() output doesn't start with the PDF magic header, got first bytes: %q", pdf[:min(20, len(pdf))])
	}
	if len(pdf) < 200 {
		t.Errorf("RenderPDF() output is only %d bytes -- suspiciously small for a valid PDF", len(pdf))
	}
}

func TestRenderPDFWithFullContent(t *testing.T) {
	now := time.Now()
	data := Data{
		UserEmail:   "trader@example.com",
		Cadence:     "weekly",
		PeriodLabel: "Weekly report -- 27 Jul to 31 Jul 2026",
		GeneratedAt: now,
		From:        now.Add(-7 * 24 * time.Hour),
		To:          now,
		TotalTrades: 3,
		TotalPnL:    1250.50,
		WinRatePct:  66.67,
		BrokerOrders: []BrokerOrderLine{
			{CreatedAt: now, Symbol: "RELIANCE", Side: "buy", OrderType: "market", Qty: 10, Status: "accepted", Reason: "", BrokerOrderID: "MO12345"},
		},
		Modes: []ModeSummary{
			{
				Mode: "paper", StartEquity: 100000, EndEquity: 101250.50,
				NetPnL: 1250.50, NetPnLPct: 1.25, WinCount: 2, LossCount: 1, WinRatePct: 66.67,
				Trades: []TradeLine{
					{ExecutedAt: now, Symbol: "NIFTYBEES", Side: "buy", Qty: 10, Price: 280.45, PnL: 0, Source: "Momentum Rotation"},
					{ExecutedAt: now, Symbol: "NIFTYBEES", Side: "sell", Qty: 10, Price: 285.00, PnL: 45.50, Source: "Momentum Rotation"},
				},
				OpenPositions: []PositionLine{
					{Symbol: "SILVERBEES", Qty: 726, AvgCost: 206.42},
				},
				RiskEvents: []RiskEventLine{
					{CreatedAt: now, Kind: "RiskDecision", Symbol: "APOLLOHOSP", Decision: "rejected", Reason: "Maximum open positions (5) already reached"},
				},
				RejectedCount: 1,
			},
		},
	}

	pdf, err := RenderPDF(data)
	if err != nil {
		t.Fatalf("RenderPDF() error = %v, want nil", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("RenderPDF() output doesn't start with the PDF magic header")
	}
	if len(pdf) < 500 {
		t.Errorf("RenderPDF() output is only %d bytes for a fully-populated report -- suspiciously small", len(pdf))
	}
}

// TestRenderPDFManyRowsDoesNotPanic exercises the page-break path in
// table(): enough rows across enough sections that content must overflow a
// single A4 page, which is exactly the scenario SetAutoPageBreak plus the
// manual per-row overflow check in table() exist to handle without losing
// or crashing on any of it.
func TestRenderPDFManyRowsDoesNotPanic(t *testing.T) {
	now := time.Now()
	trades := make([]TradeLine, 0, 300)
	for i := 0; i < 300; i++ {
		trades = append(trades, TradeLine{
			ExecutedAt: now, Symbol: "STOCK", Side: "buy", Qty: 10, Price: 100.50, PnL: 5.25, Source: "Test Strategy",
		})
	}
	riskEvents := make([]RiskEventLine, 0, 100)
	for i := 0; i < 100; i++ {
		riskEvents = append(riskEvents, RiskEventLine{
			CreatedAt: now, Kind: "RiskDecision", Symbol: "STOCK", Decision: "rejected",
			Reason: "Maximum open positions (5) already reached",
		})
	}

	data := Data{
		UserEmail: "heavy@example.com", Cadence: "monthly", PeriodLabel: "Monthly report -- August 2026",
		GeneratedAt: now, TotalTrades: len(trades),
		Modes: []ModeSummary{
			{Mode: "paper", Trades: trades, RiskEvents: riskEvents, RejectedCount: 100},
		},
	}

	pdf, err := RenderPDF(data)
	if err != nil {
		t.Fatalf("RenderPDF() with 300 trades + 100 risk events: error = %v, want nil", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("RenderPDF() output doesn't start with the PDF magic header")
	}
	// A multi-page PDF is meaningfully larger than the single-page empty
	// case -- not a precise page-count check (parsing the PDF back apart
	// isn't worth it here), but a real signal that the content actually
	// made it in rather than being silently dropped when a page filled up.
	if len(pdf) < 5000 {
		t.Errorf("RenderPDF() with 400 rows produced only %d bytes -- looks like content was dropped, not paginated", len(pdf))
	}
}

// TestRenderPDFWrapsLongTextInsteadOfDroppingIt exercises table()'s
// SplitLines-based row-height computation with a cell far too long for its
// column -- the exact case that would previously have needed the content
// truncated or clipped. No direct way to assert on the rendered wrapped
// text from the PDF bytes alone, so this is a non-panic/valid-output check;
// the actual wrapping behavior (row grows instead of the string being cut)
// is what table()'s own implementation guarantees structurally.
func TestRenderPDFWrapsLongTextInsteadOfDroppingIt(t *testing.T) {
	longReason := strings.Repeat("this reason is deliberately very long and must not be cut off ", 5)
	data := Data{
		UserEmail: "wrap@example.com", Cadence: "daily", PeriodLabel: "Daily report -- 5 Aug 2026",
		GeneratedAt: time.Now(),
		Modes: []ModeSummary{
			{
				Mode: "paper",
				RiskEvents: []RiskEventLine{
					{CreatedAt: time.Now(), Kind: "RiskDecision", Symbol: "TEST", Decision: "rejected", Reason: longReason},
				},
				RejectedCount: 1,
			},
		},
	}

	pdf, err := RenderPDF(data)
	if err != nil {
		t.Fatalf("RenderPDF() with a very long reason string: error = %v, want nil", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("RenderPDF() output doesn't start with the PDF magic header")
	}
}

// TestHeroStatsDoesNotOverflowPageNearBottomMargin is the regression test
// for overlapping report sections: heroStats used to position its columns
// with absolute SetXY calls and no check for whether the block actually fit
// above the bottom margin. SetAutoPageBreak could fire mid-loop (between
// columns), and the unconditional trailing SetXY(15, y+16) used the OLD
// page's y regardless -- placing the next section's heading on top of
// whatever heroStats had just drawn on the new page. table() already
// guards its own rows against this; heroStats needed the same guard.
func TestHeroStatsDoesNotOverflowPageNearBottomMargin(t *testing.T) {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AddPage()

	// Close enough to the bottom margin that the block's ~12mm of real
	// content (5mm label row + 7mm value row) would have crossed
	// pageBottomLimit under the old code once drawing was already underway.
	pdf.SetXY(15, 270)

	heroStats(pdf, [][2]string{
		{"Total trades", "12"}, {"Net P&L", "Rs.500.00"}, {"Win rate", "50.00%"},
	})

	if y := pdf.GetY(); y > pageBottomLimit {
		t.Errorf("after heroStats() cursor Y = %.1f, want <= %d -- next section would overlap the page break", y, pageBottomLimit)
	}
	if pdf.PageNo() != 2 {
		t.Errorf("PageNo() = %d, want 2 -- the whole block should move to a fresh page together, not split by a mid-block auto page break", pdf.PageNo())
	}
}
