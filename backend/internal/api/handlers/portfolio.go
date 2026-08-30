package handlers

import (
	"context"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/broker"
	"flowtrade/internal/brokersession"
	"flowtrade/internal/database"
	"flowtrade/internal/ledger"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type PortfolioHandler struct{}

// depositableModes are the only modes a user may add virtual cash to
// themselves -- see ledger.Deposit's own doc comment for why "live" is
// refused outright rather than merely discouraged.
var depositableModes = map[string]bool{"paper": true}

func (h *PortfolioHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var portfolios []models.Portfolio
	if err := database.DB.Where("user_id = ?", userID).Find(&portfolios).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch portfolios"})
		return
	}

	c.JSON(http.StatusOK, portfolios)
}

func (h *PortfolioHandler) GetPaper(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var portfolio models.Portfolio
	if err := database.DB.Where("user_id = ? AND mode = ?", userID, "paper").First(&portfolio).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "paper portfolio not found"})
		return
	}

	c.JSON(http.StatusOK, portfolio)
}

// GetDepositsSince answers "how much has been deposited into this
// portfolio since <a given timestamp>" -- built for the dashboard's
// "return since inception" figure, which needs to know how much of the
// growth since its OLDEST VISIBLE equity snapshot (routes/_authenticated/
// app/index.tsx's oldestEquity, from GET /api/portfolios/history) was a
// deposit rather than trading profit (see ledger.DepositsBetween's own
// doc comment).
//
// Deliberately NOT all-time: a brand-new account's very first
// PortfolioHistory row can itself be recorded AFTER its first deposit --
// nothing snapshots a portfolio at registration, only later activity does
// -- so oldestEquity already reflects that deposit. Subtracting the
// all-time deposit total in that case double-subtracts it, producing a
// wildly wrong (and, empirically, wildly negative) return percentage.
// Scoping to "since=oldestEquity's own timestamp" is exactly the deposits
// NOT already baked into that starting number.
func (h *PortfolioHandler) GetDepositsSince(c *gin.Context) {
	userID, _ := c.Get("user_id")
	mode := c.Param("mode")

	sinceRaw := c.Query("since")
	since, err := time.Parse(time.RFC3339, sinceRaw)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "since must be an RFC3339 timestamp"})
		return
	}

	var portfolio models.Portfolio
	if err := database.DB.Where("user_id = ? AND mode = ?", userID, mode).First(&portfolio).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": mode + " portfolio not found"})
		return
	}

	total := ledger.DepositsBetween(portfolio.ID, since, time.Now())
	c.JSON(http.StatusOK, gin.H{"total_deposited": total})
}

// defaultHistoryLimit comfortably covers several trading days at the
// engine's 5-minute snapshot cadence (see engine.minSnapshotInterval) --
// enough for the dashboard's equity-curve chart to show a meaningful recent
// trend without shipping a year's worth of rows (this table has no LIMIT,
// date window, or mode filter at all until now, and grows without bound:
// two portfolios per user, one snapshot per portfolio per five minutes
// during each 6h20m session, roughly 150 rows/user/day).
const (
	defaultHistoryLimit = 720
	maxHistoryLimit     = 5000
)

func historyQuery(userID any, mode string) *gorm.DB {
	q := database.DB.Where("user_id = ?", userID)
	if mode != "" {
		q = q.Where("mode = ?", mode)
	}
	return q
}

func (h *PortfolioHandler) GetHistory(c *gin.Context) {
	userID, _ := c.Get("user_id")
	mode := c.Query("mode")

	limit := defaultHistoryLimit
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= maxHistoryLimit {
			limit = parsed
		}
	}

	// Newest-first with the limit, then reversed -- the same pattern
	// marketfeed.LoadBars uses, for the same reason: ordering ascending and
	// limiting would return the OLDEST rows, the wrong end of a table that
	// only grows.
	var recent []models.PortfolioHistory
	if err := historyQuery(userID, mode).Order("ts desc").Limit(limit).Find(&recent).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch portfolio history"})
		return
	}
	for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
		recent[i], recent[j] = recent[j], recent[i]
	}

	// A full page of results means the window likely didn't reach back to
	// this account's very first snapshot -- prepend it so the dashboard's
	// "return since inception" figure (routes/_authenticated/app/index.tsx's
	// oldestEquity) still has a real starting point instead of silently
	// rebasing to wherever this page happens to begin.
	if len(recent) == limit {
		var earliest models.PortfolioHistory
		if err := historyQuery(userID, mode).Order("ts asc").First(&earliest).Error; err == nil && earliest.ID != recent[0].ID {
			recent = append([]models.PortfolioHistory{earliest}, recent...)
		}
	}

	c.JSON(http.StatusOK, recent)
}

// LivePosition is one symbol's aggregated real holding across every one of
// the caller's connected real broker connections.
type LivePosition struct {
	Symbol  string  `json:"symbol"`
	Qty     float64 `json:"qty"`
	AvgCost float64 `json:"avg_cost"`
	LTP     float64 `json:"ltp"`
}

// LivePortfolio is what GET /api/portfolios/live returns. Shaped for the
// dashboard's convenience, but never backed by a local row: CLAUDE.md's rule
// is that live portfolio state is broker-derived, never assumed or
// simulated locally, and that holds here exactly as it does for
// engine.LiveRuntime -- cash and positions are read fresh from every
// connected real broker on every call, not cached in Postgres.
type LivePortfolio struct {
	Cash        float64        `json:"cash"`
	EquityValue float64        `json:"equity_value"`
	Positions   []LivePosition `json:"positions"`
	// ConnectionsIncluded is how many real (non-stub) connected brokers
	// actually contributed to the totals above -- 0 with no errors means
	// "no real broker connected yet," which the frontend renders as an
	// empty state rather than a zero balance.
	ConnectionsIncluded int      `json:"connections_included"`
	ConnectionErrors    []string `json:"connection_errors,omitempty"`
}

// GetLive aggregates real positions and cash across every one of the
// caller's connected real broker connections (simulated/stub connections,
// e.g. the disclosed Zerodha/Groww placeholders, contribute nothing since
// there's no real account behind them to read).
//
// Previously the dashboard's mode toggle offered only paper --
// nothing anywhere showed a user their actual real-money positions, even
// though engine.LiveRuntime has been placing real orders through Motilal
// Oswal since the live runtime shipped. This is the read path that was
// missing; it deliberately mirrors LiveRuntime.liveState's and
// manual_trade.go's brokerRiskState's own logic (read Positions+Balance
// fresh, never a local Portfolio row) rather than introducing a third,
// slightly-different way to compute the same thing.
func (h *PortfolioHandler) GetLive(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	resp, err := aggregateLivePortfolio(c.Request.Context(), userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load broker connections"})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// aggregateLivePortfolio reads real cash + positions fresh from every one of
// userID's connected real (non-stub) broker connections and folds them into
// a single LivePortfolio. It is the shared core of GET /api/portfolios/live
// (PortfolioHandler.GetLive) and the live-mode branch of
// committedCapitalExceedsPortfolio in automation.go -- rather than a third,
// slightly-different way to compute the same thing (see LivePortfolio's own
// doc comment). Never a local row: CLAUDE.md's rule is that live portfolio
// state is broker-derived, never assumed.
//
// Only the initial connection lookup returns an error; a per-connection
// broker failure is recorded in ConnectionErrors and that connection is
// skipped, exactly as the HTTP handler always did. ConnectionsIncluded is
// how many real brokers actually contributed -- 0 means "no readable real
// broker", which callers treat as "nothing to validate against" rather than
// a zero balance.
func aggregateLivePortfolio(ctx context.Context, userID uuid.UUID) (LivePortfolio, error) {
	var connections []models.BrokerConnection
	if err := database.DB.Where("user_id = ? AND status = ?", userID, "connected").
		Find(&connections).Error; err != nil {
		return LivePortfolio{Positions: []LivePosition{}}, err
	}

	resp := LivePortfolio{Positions: []LivePosition{}}
	bySymbol := map[string]*LivePosition{}
	var order []string // first-seen order, for a stable response shape

	for _, conn := range connections {
		b, ok := broker.Get(conn.Broker)
		if !ok || broker.IsStub(b) {
			continue // simulated/placeholder connection -- nothing real to read
		}

		session, err := brokersession.Resolve(ctx, conn)
		if err != nil {
			resp.ConnectionErrors = append(resp.ConnectionErrors, conn.Broker+": "+err.Error())
			continue
		}

		positions, err := b.Positions(ctx, session)
		if err != nil {
			resp.ConnectionErrors = append(resp.ConnectionErrors, conn.Broker+": couldn't read positions")
			continue
		}
		balance, err := b.Balance(ctx, session)
		if err != nil {
			resp.ConnectionErrors = append(resp.ConnectionErrors, conn.Broker+": couldn't read balance")
			continue
		}

		resp.Cash += balance.AvailableCash
		resp.ConnectionsIncluded++

		for _, p := range positions {
			if p.Qty == 0 {
				continue
			}
			ltp := p.LTP
			if ltp <= 0 {
				ltp = p.AvgPrice
			}
			if existing, held := bySymbol[p.Symbol]; held {
				// The same symbol held across more than one connected
				// broker (uncommon, but not impossible) -- blended the same
				// way ledger.ApplyFill blends a single connection's own
				// repeat buys, so the aggregate is at least internally
				// consistent.
				totalQty := existing.Qty + p.Qty
				if totalQty != 0 {
					existing.AvgCost = (existing.Qty*existing.AvgCost + p.Qty*p.AvgPrice) / totalQty
				}
				existing.Qty = totalQty
				existing.LTP = ltp
			} else {
				bySymbol[p.Symbol] = &LivePosition{Symbol: p.Symbol, Qty: p.Qty, AvgCost: p.AvgPrice, LTP: ltp}
				order = append(order, p.Symbol)
			}
		}
	}

	for _, sym := range order {
		pos := bySymbol[sym]
		if pos.Qty == 0 {
			continue // fully offset across connections -- nothing left to report
		}
		resp.Positions = append(resp.Positions, *pos)
		resp.EquityValue += pos.Qty * pos.LTP
	}

	return resp, nil
}

type DepositRequest struct {
	Amount float64 `json:"amount" binding:"required,gt=0"`
}

// Deposit adds virtual cash to the caller's own paper portfolio. See
// ledger.Deposit's doc comment for why this is the missing other half of
// registration seeding the portfolio at Cash: 0, and why "live" is refused.
func (h *PortfolioHandler) Deposit(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	mode := c.Param("mode")

	if !depositableModes[mode] {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "mode must be \"paper\" -- a live portfolio's cash comes from your broker, not a deposit here",
		})
		return
	}

	var req DepositRequest
	if !bindJSON(c, &req) {
		return
	}

	portfolio, err := ledger.Deposit(userID, mode, req.Amount)
	if err != nil {
		if errors.Is(err, ledger.ErrPortfolioMissing) {
			c.JSON(http.StatusNotFound, gin.H{"error": mode + " portfolio not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to add funds"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionPortfolioDeposit, TargetType: "portfolio", TargetID: portfolio.ID.String(),
		Summary: fmt.Sprintf("%s: added Rs.%.2f (cash now Rs.%.2f)", mode, req.Amount, portfolio.Cash),
		After:   map[string]any{"mode": mode, "amount": req.Amount, "cash_after": portfolio.Cash},
	})

	notify.Create(userID, "funds_added",
		fmt.Sprintf("Rs.%.2f added to your %s account", req.Amount, mode),
		fmt.Sprintf("Your %s balance is now Rs.%.2f.", mode, portfolio.Cash), "")

	c.JSON(http.StatusOK, portfolio)
}
