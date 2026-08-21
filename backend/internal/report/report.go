// Package report generates a user's periodic trade report -- the data
// gathering half (see render.go for turning this into a file, and
// scheduler.go for when it runs). Deliberately reads real wall-clock time
// throughout, not the compressed simulated clock internal/engine's
// automations run against (rebalanceMinutes there are a compressed analogue
// of real cadences, not literal minutes) -- a report is about what actually
// happened in calendar time, so "this week" has to mean a real week.
package report

import (
	"flowtrade/internal/database"
	"flowtrade/internal/ledger"
	"flowtrade/internal/models"
	"time"

	"github.com/google/uuid"
)

// TradeLine is one trade, annotated with which strategy (or "Manual")
// caused it -- Trade itself only carries an AutomationID, not a name.
type TradeLine struct {
	ExecutedAt time.Time
	Symbol     string
	Side       string
	Qty        float64
	Price      float64
	PnL        float64
	Source     string // strategy name, or "Manual"
}

type PositionLine struct {
	Symbol  string
	Qty     float64
	AvgCost float64
}

type RiskEventLine struct {
	CreatedAt time.Time
	Kind      string
	Symbol    string
	Decision  string
	Reason    string
}

// ModeSummary is one section of the report -- one per (user, mode)
// portfolio that exists, regardless of whether it had activity this period:
// "nothing happened, here's where you stand" is still real information, not
// something worth omitting (see the package's "no missing information"
// requirement in the chat that specified this feature).
type ModeSummary struct {
	Mode          string
	StartEquity   float64
	EndEquity     float64
	NetPnL        float64
	NetPnLPct     float64
	Trades        []TradeLine
	WinCount      int
	LossCount     int
	WinRatePct    float64 // of trades with a nonzero realized PnL, i.e. sells
	OpenPositions []PositionLine
	RiskEvents    []RiskEventLine
	RejectedCount int
}

// BrokerOrderLine is one order actually sent to a real broker (mode
// "live"). Kept separate from ModeSummary/TradeLine rather than folded in:
// a broker-routed order never gets a Trade row at all (see
// manual_trade.go's placeViaBroker -- real orders never touch
// Portfolio/Position/Trade, only Order), and there's no local Portfolio for
// "live" mode either (real cash/positions live at the broker, not
// simulated here -- see CLAUDE.md's "portfolio state is broker-derived"
// principle). Reporting status/reason instead of a fill price or P&L is
// the honest version of what this app actually knows about a real order:
// MO confirms acceptance synchronously, but fill state comes from the
// order book later (see internal/reconcile), which this report doesn't
// re-fetch live.
type BrokerOrderLine struct {
	CreatedAt     time.Time
	Symbol        string
	Side          string
	OrderType     string
	Qty           float64
	Status        string
	Reason        string
	BrokerOrderID string
}

// Data is everything render.go needs -- one struct so the HTML template has
// no separate data-fetching of its own.
type Data struct {
	UserEmail    string
	Cadence      string // "daily" | "weekly" | "monthly"
	PeriodLabel  string
	From         time.Time
	To           time.Time
	GeneratedAt  time.Time
	Modes        []ModeSummary
	BrokerOrders []BrokerOrderLine
	TotalTrades  int
	TotalPnL     float64
	WinRatePct   float64
}

// ist mirrors motilaloswal.ist -- a fixed offset avoids depending on the
// system tzdata database, and report boundaries (day/week/month) should
// read as IST calendar days since that's the market this app is for.
var ist = time.FixedZone("IST", 5*3600+30*60)

// reportableModes are the only book modes a report ever surfaces --
// mirrors automation.go's validAutomationModes and portfolio.go's
// depositableModes. "live_sim" was removed as a mode (see automation.go's
// doc comment on validAutomationModes), but that only stopped NEW live_sim
// Portfolio/Trade rows from being created -- it never deleted whatever
// already existed for an account that used it before the removal. Without
// this filter, Generate's unscoped "every portfolio this user has" query
// below would still surface that stale live_sim section in every report a
// once-live_sim account ever generates, forever.
var reportableModes = []string{"paper", "live"}

// Generate builds a report for [from, to) -- from is exclusive-ish in
// practice (period boundaries come from the scheduler's Last*ReportAt), to
// is normally "now". userID's email and every mode they have a portfolio
// for are looked up directly; cadence/from/to are provided by the caller
// (scheduler.go for a scheduled send, the on-demand handler for a manual
// one) rather than recomputed here.
func Generate(userID uuid.UUID, cadence string, from, to time.Time) Data {
	data := Data{
		Cadence:     cadence,
		From:        from,
		To:          to,
		GeneratedAt: time.Now(),
	}

	var user models.User
	if database.DB.Select("email").First(&user, "id = ?", userID).Error == nil {
		data.UserEmail = user.Email
	}

	var portfolios []models.Portfolio
	database.DB.Where("user_id = ? AND mode IN ?", userID, reportableModes).Find(&portfolios)

	var allTrades []models.Trade
	database.DB.Where("user_id = ? AND executed_at >= ? AND executed_at < ?", userID, from, to).
		Order("executed_at asc").Find(&allTrades)

	// Batch-resolve automation_id -> strategy name once, not per trade --
	// the same lookup engine.go's journal already needs (Automation
	// preloads Strategy, see models.Automation).
	autoIDs := make(map[uuid.UUID]bool)
	for _, t := range allTrades {
		if t.AutomationID != nil {
			autoIDs[*t.AutomationID] = true
		}
	}
	strategyNameByAutoID := make(map[uuid.UUID]string, len(autoIDs))
	if len(autoIDs) > 0 {
		ids := make([]uuid.UUID, 0, len(autoIDs))
		for id := range autoIDs {
			ids = append(ids, id)
		}
		var autos []models.Automation
		database.DB.Preload("Strategy").Where("id IN ?", ids).Find(&autos)
		for _, a := range autos {
			strategyNameByAutoID[a.ID] = a.Strategy.Name
		}
	}

	var allRiskEvents []models.RiskEvent
	database.DB.Where("user_id = ? AND created_at >= ? AND created_at < ?", userID, from, to).
		Order("created_at asc").Find(&allRiskEvents)

	tradesByMode := make(map[string][]models.Trade)
	for _, t := range allTrades {
		tradesByMode[t.Mode] = append(tradesByMode[t.Mode], t)
	}
	riskEventsByMode := make(map[string][]models.RiskEvent)
	for _, re := range allRiskEvents {
		// RiskEvent isn't mode-tagged directly -- resolve via its
		// automation when it has one; account-level events (kill switch,
		// circuit breaker with no automation) fall under "" and are
		// attached to every mode section below so they aren't dropped.
		mode := ""
		if re.AutomationID != nil {
			var a models.Automation
			if database.DB.Select("mode").First(&a, "id = ?", *re.AutomationID).Error == nil {
				mode = a.Mode
			}
		}
		riskEventsByMode[mode] = append(riskEventsByMode[mode], re)
	}

	for _, pf := range portfolios {
		summary := ModeSummary{
			Mode:        pf.Mode,
			StartEquity: equityAsOf(userID, pf.Mode, from, pf.Cash+pf.EquityValue),
			EndEquity:   pf.Cash + pf.EquityValue,
		}

		if hist := latestEquityBefore(userID, pf.Mode, to); hist != nil {
			summary.EndEquity = *hist
		}
		// A deposit raises EndEquity with nothing else in this period to
		// explain it, so a plain equity delta reads it as trading profit --
		// see ledger.DepositsBetween's own doc comment. Subtract deposits
		// made within [from, to) back out; there's no withdraw in this app,
		// so deposits are the only external cash flow to account for.
		summary.NetPnL = summary.EndEquity - summary.StartEquity - ledger.DepositsBetween(pf.ID, from, to)
		if summary.StartEquity > 0 {
			summary.NetPnLPct = summary.NetPnL / summary.StartEquity * 100
		}

		for _, t := range tradesByMode[pf.Mode] {
			source := "Manual"
			if t.AutomationID != nil {
				if name, ok := strategyNameByAutoID[*t.AutomationID]; ok && name != "" {
					source = name
				} else {
					source = "Automation"
				}
			}
			summary.Trades = append(summary.Trades, TradeLine{
				ExecutedAt: t.ExecutedAt, Symbol: t.Symbol, Side: t.Side,
				Qty: t.Qty, Price: t.Price, PnL: t.PnL, Source: source,
			})
			if t.Side == "sell" {
				if t.PnL > 0 {
					summary.WinCount++
				} else if t.PnL < 0 {
					summary.LossCount++
				}
			}
		}
		if decided := summary.WinCount + summary.LossCount; decided > 0 {
			summary.WinRatePct = float64(summary.WinCount) / float64(decided) * 100
		}

		var positions []models.Position
		database.DB.Where("portfolio_id = ?", pf.ID).Order("symbol asc").Find(&positions)
		for _, p := range positions {
			summary.OpenPositions = append(summary.OpenPositions, PositionLine{
				Symbol: p.Symbol, Qty: p.Qty, AvgCost: p.AvgCost,
			})
		}

		for _, re := range append(riskEventsByMode[pf.Mode], riskEventsByMode[""]...) {
			summary.RiskEvents = append(summary.RiskEvents, RiskEventLine{
				CreatedAt: re.CreatedAt, Kind: re.Kind, Symbol: re.Symbol,
				Decision: re.Decision, Reason: re.Reason,
			})
			if re.Decision == "rejected" {
				summary.RejectedCount++
			}
		}

		data.Modes = append(data.Modes, summary)
		data.TotalTrades += len(summary.Trades)
		data.TotalPnL += summary.NetPnL
	}

	var brokerOrders []models.Order
	database.DB.Where("user_id = ? AND mode = 'live' AND created_at >= ? AND created_at < ?", userID, from, to).
		Order("created_at asc").Find(&brokerOrders)
	for _, o := range brokerOrders {
		data.BrokerOrders = append(data.BrokerOrders, BrokerOrderLine{
			CreatedAt: o.CreatedAt, Symbol: o.Symbol, Side: o.Side, OrderType: o.OrderType,
			Qty: o.Qty, Status: o.Status, Reason: o.Reason, BrokerOrderID: o.BrokerOrderID,
		})
	}
	data.TotalTrades += len(data.BrokerOrders)

	totalWins, totalDecided := 0, 0
	for _, m := range data.Modes {
		totalWins += m.WinCount
		totalDecided += m.WinCount + m.LossCount
	}
	if totalDecided > 0 {
		data.WinRatePct = float64(totalWins) / float64(totalDecided) * 100
	}

	data.PeriodLabel = periodLabel(cadence, from, to)
	return data
}

// equityAsOf returns the portfolio's equity at the start of the period:
// the latest PortfolioHistory row before `from`, or -- if none exists yet
// (a brand new portfolio, or history collection hasn't run) -- falls back
// to the CURRENT equity minus this call's own best-effort period PnL isn't
// known yet at this point, so it falls back to fallback directly. This can
// slightly understate a genuinely new portfolio's "start" (there's no
// earlier snapshot to be precise against), which is the honest answer for
// a portfolio with no history yet rather than a fabricated one.
func equityAsOf(userID uuid.UUID, mode string, from time.Time, fallback float64) float64 {
	if v := latestEquityBefore(userID, mode, from); v != nil {
		return *v
	}
	return fallback
}

func latestEquityBefore(userID uuid.UUID, mode string, ts time.Time) *float64 {
	var h models.PortfolioHistory
	if err := database.DB.Where("user_id = ? AND mode = ? AND ts <= ?", userID, mode, ts).
		Order("ts desc").First(&h).Error; err != nil {
		return nil
	}
	return &h.Equity
}

func periodLabel(cadence string, from, to time.Time) string {
	f, t := from.In(ist), to.In(ist)
	switch cadence {
	case "daily":
		return "Daily report -- " + f.Format("2 Jan 2006")
	case "monthly":
		return "Monthly report -- " + f.Format("January 2006")
	default:
		return "Weekly report -- " + f.Format("2 Jan") + " to " + t.Format("2 Jan 2006")
	}
}
