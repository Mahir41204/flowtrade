package report

import (
	"bytes"
	"fmt"
	"html/template"
	"time"
)

// RenderHTML turns Data into a single self-contained HTML document: no
// external stylesheet/script/image references, so it's equally usable as a
// direct download, an email attachment, or opened straight from disk.
//
// HTML over CSV or PDF: CSV can't carry a highlighted summary alongside the
// itemized detail the spec asked for (a plain table has no way to call out
// "net P&L this week" distinctly from row #47), and this backend has no PDF
// library in go.mod today -- adding one is a real new dependency for a
// feature that doesn't need it. html/template is stdlib, auto-escapes every
// field (strategy names, rejection reasons -- anything that traces back to
// user input), and renders identically in a browser or a modern email
// client, which is the actual delivery surface here.
func RenderHTML(d Data) ([]byte, error) {
	tmpl, err := template.New("report").Funcs(template.FuncMap{
		"inr": func(v float64) string {
			neg := v < 0
			if neg {
				v = -v
			}
			s := fmt.Sprintf("%.2f", v)
			if neg {
				return "-Rs." + s
			}
			return "Rs." + s
		},
		"pct": func(v float64) string { return fmt.Sprintf("%.2f%%", v) },
		"ist": func(t time.Time, layout string) string { return t.In(ist).Format(layout) },
		"pnlClass": func(v float64) string {
			if v > 0 {
				return "pos"
			}
			if v < 0 {
				return "neg"
			}
			return "flat"
		},
	}).Parse(reportTemplate)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, d); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const reportTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>RuleForge -- {{.PeriodLabel}}</title>
<style>
  body { font-family: -apple-system, Segoe UI, Roboto, Arial, sans-serif; background: #0f1115; color: #e6e8eb; margin: 0; padding: 24px; }
  .wrap { max-width: 880px; margin: 0 auto; }
  h1 { font-size: 20px; margin: 0 0 4px; }
  .sub { color: #9aa1ac; font-size: 13px; margin-bottom: 24px; }
  .hero { display: flex; gap: 16px; flex-wrap: wrap; margin-bottom: 28px; }
  .card { background: #171a21; border: 1px solid #262b35; border-radius: 10px; padding: 14px 18px; min-width: 140px; flex: 1; }
  .card .label { font-size: 11px; text-transform: uppercase; letter-spacing: .04em; color: #9aa1ac; }
  .card .value { font-size: 22px; font-weight: 600; margin-top: 4px; }
  .pos { color: #3ecf8e; }
  .neg { color: #f0616d; }
  .flat { color: #e6e8eb; }
  section { margin-bottom: 30px; }
  h2 { font-size: 15px; text-transform: uppercase; letter-spacing: .03em; color: #c7cbd3; border-bottom: 1px solid #262b35; padding-bottom: 8px; }
  table { width: 100%; border-collapse: collapse; font-size: 13px; margin-top: 10px; }
  th { text-align: left; color: #9aa1ac; font-weight: 500; padding: 6px 10px; border-bottom: 1px solid #262b35; }
  td { padding: 6px 10px; border-bottom: 1px solid #1c2028; }
  .empty { color: #6b7280; font-size: 13px; padding: 10px 0; }
  footer { color: #6b7280; font-size: 11px; margin-top: 30px; }
</style>
</head>
<body>
<div class="wrap">
  <h1>{{.PeriodLabel}}</h1>
  <div class="sub">{{.UserEmail}} &middot; generated {{ist .GeneratedAt "2 Jan 2006, 15:04"}} IST</div>

  <div class="hero">
    <div class="card"><div class="label">Total trades &amp; broker orders</div><div class="value">{{.TotalTrades}}</div></div>
    <div class="card"><div class="label">Net P&amp;L (all accounts)</div><div class="value {{pnlClass .TotalPnL}}">{{inr .TotalPnL}}</div></div>
    <div class="card"><div class="label">Win rate</div><div class="value">{{pct .WinRatePct}}</div></div>
  </div>

  {{if and (not .Modes) (not .BrokerOrders)}}
  <p class="empty">No account activity yet.</p>
  {{end}}

  {{if .BrokerOrders}}
  <section>
    <h2>Real broker orders ({{len .BrokerOrders}})</h2>
    <p class="empty" style="padding-top:0">
      Orders actually sent to a connected broker -- real money, not simulated. Status/reason are
      what the broker confirmed at submission time; a later fill or rejection at the exchange is
      tracked separately via Reconciliation, not re-checked here.
    </p>
    <table>
      <thead><tr><th>Time (IST)</th><th>Symbol</th><th>Side</th><th>Type</th><th>Qty</th><th>Status</th><th>Broker order ID</th><th>Reason</th></tr></thead>
      <tbody>
      {{range .BrokerOrders}}
        <tr>
          <td>{{ist .CreatedAt "02 Jan 15:04"}}</td>
          <td>{{.Symbol}}</td>
          <td>{{.Side}}</td>
          <td>{{.OrderType}}</td>
          <td>{{printf "%.2f" .Qty}}</td>
          <td>{{.Status}}</td>
          <td>{{.BrokerOrderID}}</td>
          <td>{{.Reason}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
  </section>
  {{end}}

  {{range .Modes}}
  <section>
    <h2>{{.Mode}} account</h2>
    <div class="hero">
      <div class="card"><div class="label">Equity start &rarr; end</div><div class="value">{{inr .StartEquity}} &rarr; {{inr .EndEquity}}</div></div>
      <div class="card"><div class="label">Net P&amp;L</div><div class="value {{pnlClass .NetPnL}}">{{inr .NetPnL}} ({{pct .NetPnLPct}})</div></div>
      <div class="card"><div class="label">Win / loss</div><div class="value">{{.WinCount}} / {{.LossCount}} ({{pct .WinRatePct}})</div></div>
    </div>

    <h2>Trades this period ({{len .Trades}})</h2>
    {{if .Trades}}
    <table>
      <thead><tr><th>Time (IST)</th><th>Symbol</th><th>Side</th><th>Qty</th><th>Price</th><th>P&amp;L</th><th>Source</th></tr></thead>
      <tbody>
      {{range .Trades}}
        <tr>
          <td>{{ist .ExecutedAt "02 Jan 15:04"}}</td>
          <td>{{.Symbol}}</td>
          <td>{{.Side}}</td>
          <td>{{printf "%.2f" .Qty}}</td>
          <td>{{inr .Price}}</td>
          <td class="{{pnlClass .PnL}}">{{inr .PnL}}</td>
          <td>{{.Source}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="empty">No trades this period.</p>
    {{end}}

    <h2>Open positions ({{len .OpenPositions}})</h2>
    {{if .OpenPositions}}
    <table>
      <thead><tr><th>Symbol</th><th>Qty</th><th>Avg cost</th></tr></thead>
      <tbody>
      {{range .OpenPositions}}
        <tr><td>{{.Symbol}}</td><td>{{printf "%.2f" .Qty}}</td><td>{{inr .AvgCost}}</td></tr>
      {{end}}
      </tbody>
    </table>
    {{else}}
    <p class="empty">No open positions.</p>
    {{end}}

    {{if .RiskEvents}}
    <h2>Risk events this period ({{len .RiskEvents}}, {{.RejectedCount}} rejected)</h2>
    <table>
      <thead><tr><th>Time (IST)</th><th>Kind</th><th>Symbol</th><th>Decision</th><th>Reason</th></tr></thead>
      <tbody>
      {{range .RiskEvents}}
        <tr>
          <td>{{ist .CreatedAt "02 Jan 15:04"}}</td>
          <td>{{.Kind}}</td>
          <td>{{.Symbol}}</td>
          <td>{{.Decision}}</td>
          <td>{{.Reason}}</td>
        </tr>
      {{end}}
      </tbody>
    </table>
    {{end}}
  </section>
  {{end}}

  <footer>RuleForge automated {{.Cadence}} report &middot; period {{.From.Format "2006-01-02 15:04"}} to {{.To.Format "2006-01-02 15:04"}} UTC</footer>
</div>
</body>
</html>
`
