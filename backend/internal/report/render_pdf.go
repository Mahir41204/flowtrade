package report

import (
	"bytes"
	"fmt"

	"github.com/go-pdf/fpdf"
)

// RenderPDF renders the exact same information RenderHTML does, as a PDF
// instead. Built directly from Data with go-pdf/fpdf's cell-drawing API
// rather than converting the HTML itself: a real HTML->PDF conversion needs
// a rendering engine (headless Chrome, wkhtmltopdf), and backend/Dockerfile
// deliberately builds a CGO_ENABLED=0 binary onto a distroless base image
// with no shell, no package manager, and no filesystem extras at all (see
// SECURITY.md) -- there is nowhere to install either. fpdf is pure Go, adds
// no CGO/system dependency, and embeds its own core fonts, so it fits that
// constraint exactly.
//
// This is why "same content" means the same INFORMATION laid out with
// fpdf's own primitives, not a pixel-identical rendering of the HTML
// template -- every section RenderHTML has (hero summary, broker orders,
// per-mode equity/trades/positions/risk events) appears here in the same
// order, nothing omitted.
//
// Never crops: every row is its own Cell/CellFormat call under
// SetAutoPageBreak(true, ...), so fpdf inserts a new page automatically
// whenever the next row would run past the bottom margin -- long tables
// (a month of trades, a busy risk-event log) simply continue onto
// additional pages rather than being cut off or overlapping the footer.
func RenderPDF(d Data) ([]byte, error) {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AddPage()

	pdf.SetFont("Helvetica", "B", 16)
	pdf.CellFormat(0, 8, d.PeriodLabel, "", 1, "L", false, 0, "")
	pdf.SetFont("Helvetica", "", 10)
	pdf.SetTextColor(110, 110, 110)
	pdf.CellFormat(0, 6, fmt.Sprintf("%s - generated %s IST", d.UserEmail, d.GeneratedAt.In(ist).Format("2 Jan 2006, 15:04")), "", 1, "L", false, 0, "")
	pdf.SetTextColor(0, 0, 0)
	pdf.Ln(2)

	heroStats(pdf, [][2]string{
		{"Total trades & broker orders", fmt.Sprintf("%d", d.TotalTrades)},
		{"Net P&L (all accounts)", pdfINR(d.TotalPnL)},
		{"Win rate", fmt.Sprintf("%.2f%%", d.WinRatePct)},
	})

	if len(d.Modes) == 0 && len(d.BrokerOrders) == 0 {
		pdf.Ln(4)
		pdf.SetFont("Helvetica", "I", 11)
		pdf.CellFormat(0, 8, "No account activity yet.", "", 1, "L", false, 0, "")
	}

	if len(d.BrokerOrders) > 0 {
		sectionHeader(pdf, fmt.Sprintf("Real broker orders (%d)", len(d.BrokerOrders)))
		pdf.SetFont("Helvetica", "", 9)
		pdf.MultiCell(0, 5, "Orders actually sent to a connected broker -- real money, not simulated. Status/reason are what the broker confirmed at submission time; a later fill or rejection at the exchange is tracked separately via Reconciliation, not re-checked here.", "", "L", false)
		pdf.Ln(1)

		rows := make([][]string, 0, len(d.BrokerOrders))
		for _, o := range d.BrokerOrders {
			rows = append(rows, []string{
				o.CreatedAt.In(ist).Format("02 Jan 15:04"), o.Symbol, o.Side, o.OrderType,
				fmt.Sprintf("%.2f", o.Qty), o.Status, o.BrokerOrderID, o.Reason,
			})
		}
		table(pdf, []string{"Time (IST)", "Symbol", "Side", "Type", "Qty", "Status", "Order ID", "Reason"},
			[]float64{22, 20, 14, 16, 16, 20, 30, 42}, rows)
	}

	for _, m := range d.Modes {
		sectionHeader(pdf, m.Mode+" account")
		heroStats(pdf, [][2]string{
			{"Equity start -> end", pdfINR(m.StartEquity) + " -> " + pdfINR(m.EndEquity)},
			{"Net P&L", fmt.Sprintf("%s (%.2f%%)", pdfINR(m.NetPnL), m.NetPnLPct)},
			{"Win / loss", fmt.Sprintf("%d / %d (%.2f%%)", m.WinCount, m.LossCount, m.WinRatePct)},
		})

		pdf.SetFont("Helvetica", "B", 11)
		pdf.CellFormat(0, 7, fmt.Sprintf("Trades this period (%d)", len(m.Trades)), "", 1, "L", false, 0, "")
		if len(m.Trades) > 0 {
			rows := make([][]string, 0, len(m.Trades))
			for _, t := range m.Trades {
				rows = append(rows, []string{
					t.ExecutedAt.In(ist).Format("02 Jan 15:04"), t.Symbol, t.Side,
					fmt.Sprintf("%.2f", t.Qty), pdfINR(t.Price), pdfINR(t.PnL), t.Source,
				})
			}
			table(pdf, []string{"Time (IST)", "Symbol", "Side", "Qty", "Price", "P&L", "Source"},
				[]float64{24, 26, 14, 18, 24, 24, 50}, rows)
		} else {
			emptyNote(pdf, "No trades this period.")
		}

		pdf.SetFont("Helvetica", "B", 11)
		pdf.CellFormat(0, 7, fmt.Sprintf("Open positions (%d)", len(m.OpenPositions)), "", 1, "L", false, 0, "")
		if len(m.OpenPositions) > 0 {
			rows := make([][]string, 0, len(m.OpenPositions))
			for _, p := range m.OpenPositions {
				rows = append(rows, []string{p.Symbol, fmt.Sprintf("%.2f", p.Qty), pdfINR(p.AvgCost)})
			}
			table(pdf, []string{"Symbol", "Qty", "Avg cost"}, []float64{60, 40, 40}, rows)
		} else {
			emptyNote(pdf, "No open positions.")
		}

		if len(m.RiskEvents) > 0 {
			pdf.SetFont("Helvetica", "B", 11)
			pdf.CellFormat(0, 7, fmt.Sprintf("Risk events this period (%d, %d rejected)", len(m.RiskEvents), m.RejectedCount), "", 1, "L", false, 0, "")
			rows := make([][]string, 0, len(m.RiskEvents))
			for _, re := range m.RiskEvents {
				rows = append(rows, []string{
					re.CreatedAt.In(ist).Format("02 Jan 15:04"), re.Kind, re.Symbol, re.Decision, re.Reason,
				})
			}
			table(pdf, []string{"Time (IST)", "Kind", "Symbol", "Decision", "Reason"},
				[]float64{24, 26, 28, 22, 70}, rows)
		}
	}

	pdf.SetY(-15)
	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(130, 130, 130)
	pdf.CellFormat(0, 6, fmt.Sprintf("FlowTrade automated %s report - period %s to %s UTC",
		d.Cadence, d.From.Format("2006-01-02 15:04"), d.To.Format("2006-01-02 15:04")), "", 0, "L", false, 0, "")

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, fmt.Errorf("report: render PDF: %w", err)
	}
	return buf.Bytes(), nil
}

// pdfINR mirrors render.go's own "inr" template func -- kept as a separate,
// tiny copy rather than shared, since the HTML version returns markup-free
// plain text already and importing across the two rendering paths for one
// three-line function isn't worth the coupling.
func pdfINR(v float64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	s := fmt.Sprintf("%.2f", v)
	if neg {
		return "-Rs." + s
	}
	return "Rs." + s
}

// heroStatsHeight is the real vertical space a heroStats block occupies (a
// label row plus a value row) before the trailing gap SetXY leaves for the
// next section -- see heroStats' own comment on why this is checked
// up front rather than left to SetAutoPageBreak.
const heroStatsHeight = 16.0

// heroStats draws up to three labeled figures side by side -- the PDF
// equivalent of RenderHTML's ".hero .card" row. Positions every column with
// absolute SetXY calls, which SetAutoPageBreak cannot account for: if a
// label/value CellFormat crossed the bottom margin mid-loop, fpdf would
// insert a page break between columns, scattering them across two pages,
// and the unconditional SetXY(15, y+16) below (using the OLD page's y) would
// then place the next section's heading at that same stale offset on the
// NEW page -- on top of whatever this block just drew there. Checking the
// block's own height against the bottom margin before drawing anything, the
// same way table() already does per-row, keeps every column together on one
// page and keeps the cursor honest for whatever comes next.
func heroStats(pdf *fpdf.Fpdf, stats [][2]string) {
	if pdf.GetY()+heroStatsHeight > pageBottomLimit {
		pdf.AddPage()
	}
	colWidth := 180.0 / float64(len(stats))
	y := pdf.GetY()
	for i, s := range stats {
		x := 15 + float64(i)*colWidth
		pdf.SetXY(x, y)
		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(120, 120, 120)
		pdf.CellFormat(colWidth-4, 5, s[0], "", 2, "L", false, 0, "")
		pdf.SetXY(x, pdf.GetY())
		pdf.SetFont("Helvetica", "B", 12)
		pdf.SetTextColor(0, 0, 0)
		pdf.CellFormat(colWidth-4, 7, s[1], "", 2, "L", false, 0, "")
	}
	pdf.SetXY(15, y+heroStatsHeight)
}

func sectionHeader(pdf *fpdf.Fpdf, title string) {
	pdf.Ln(3)
	pdf.SetFont("Helvetica", "B", 13)
	pdf.SetTextColor(0, 0, 0)
	pdf.CellFormat(0, 8, title, "B", 1, "L", false, 0, "")
	pdf.Ln(2)
}

func emptyNote(pdf *fpdf.Fpdf, text string) {
	pdf.SetFont("Helvetica", "I", 9)
	pdf.SetTextColor(120, 120, 120)
	pdf.CellFormat(0, 6, text, "", 1, "L", false, 0, "")
	pdf.SetTextColor(0, 0, 0)
	pdf.Ln(2)
}

// pageBottomLimit is where a row must stop before AddPage kicks in --
// A4 height (297mm) minus the bottom margin SetAutoPageBreak was given.
const pageBottomLimit = 297 - 18

// table draws a bordered header row followed by one row per entry. Every
// cell wraps to its own column width (via fpdf's own SplitLines, the same
// wrapping MultiCell uses internally) rather than being clipped at a fixed
// single-line height -- a long free-text value (a risk-engine rejection
// reason, especially) grows the row instead of losing whatever didn't fit
// one line. Nothing in this table is ever truncated.
func table(pdf *fpdf.Fpdf, headers []string, widths []float64, rows [][]string) {
	const lineHeight = 4.5

	drawHeader := func() {
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetFillColor(240, 240, 240)
		for i, h := range headers {
			pdf.CellFormat(widths[i], 6, h, "1", 0, "L", true, 0, "")
		}
		pdf.Ln(-1)
		pdf.SetFont("Helvetica", "", 8)
	}
	drawHeader()

	for _, row := range rows {
		cellLines := make([][]string, len(row))
		maxLines := 1
		for i, cell := range row {
			raw := pdf.SplitLines([]byte(cell), widths[i]-2)
			lines := make([]string, 0, len(raw))
			for _, l := range raw {
				lines = append(lines, string(l))
			}
			if len(lines) == 0 {
				lines = []string{""}
			}
			cellLines[i] = lines
			if len(lines) > maxLines {
				maxLines = len(lines)
			}
		}
		rowHeight := float64(maxLines) * lineHeight

		// A row that would cross the bottom margin gets its own page first
		// (and a repeated header), so a wrapped multi-line row is never
		// split across two pages either.
		if pdf.GetY()+rowHeight > pageBottomLimit {
			pdf.AddPage()
			drawHeader()
		}

		x, y := pdf.GetX(), pdf.GetY()
		for i, lines := range cellLines {
			pdf.Rect(x, y, widths[i], rowHeight, "D")
			pdf.SetXY(x+1, y+1)
			for _, line := range lines {
				pdf.CellFormat(widths[i]-2, lineHeight, line, "", 2, "L", false, 0, "")
				pdf.SetX(x + 1)
			}
			x += widths[i]
		}
		pdf.SetXY(15, y+rowHeight)
	}
	pdf.Ln(3)
}
