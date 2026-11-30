package handlers

import (
	"flowtrade/internal/audit"
	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

// flattenConfirmPhrase must be sent verbatim in FlattenAllRequest.Confirm.
// A boolean "confirm: true" is easy to send by accident (a stale client
// script, a retried request, a copy-pasted curl command); requiring this
// exact phrase means firing this endpoint takes a deliberate, readable act.
const flattenConfirmPhrase = "FLATTEN ALL POSITIONS"

// FlattenAllRequest is FlattenAll's only input -- no per-symbol or
// per-connection targeting, deliberately: this is an all-or-nothing
// emergency stop for one user, not a scalpel.
type FlattenAllRequest struct {
	Confirm string `json:"confirm" binding:"required"`
}

// flattenConnectionResult reports what happened for one broker connection,
// returned to the caller and folded into the audit entry -- this endpoint's
// own actions need to be as explainable after the fact as anything the
// automated engine does (CLAUDE.md's explainability rule).
type flattenConnectionResult struct {
	BrokerConnectionID string   `json:"broker_connection_id"`
	Broker             string   `json:"broker"`
	Skipped            string   `json:"skipped,omitempty"`
	SessionError       string   `json:"session_error,omitempty"`
	OrdersCancelled    int      `json:"orders_cancelled"`
	CancelErrors       []string `json:"cancel_errors,omitempty"`
	PositionsClosed    int      `json:"positions_closed"`
	CloseErrors        []string `json:"close_errors,omitempty"`
}

type FlattenHandler struct{}

// FlattenAll is the emergency stop: cancel every resting real-broker order
// and close every open real-broker position for one user, across every
// connected broker connection they have. This is the single most
// consequential endpoint in this codebase -- it deliberately does what
// automation.go's closeAutomationPositions refuses to do for a live
// position on a normal stop ("the single most consequential action this
// app could take"). It exists for the scenario that refusal is protecting
// against in the ordinary case: an operator who has decided the override is
// now the right call.
//
// Gating, layered:
//   - Mounted under the /admin route group (routes.go), which already
//     requires role=admin AND MFA enrolled (middleware.RequireRole +
//     RequireMFAEnrolled) before any request reaches here at all.
//   - Additionally requires the exact confirmation phrase in the body, not
//     a boolean -- see flattenConfirmPhrase.
//   - Fully audited via audit.Record, capturing the acting admin, IP, and a
//     per-connection breakdown of what was cancelled/closed/failed, whether
//     the run as a whole succeeds or partially fails.
//
// Every cancel and every close goes through the same broker adapter and
// Risk Engine (risk.ValidateManual) any other manual real order goes
// through -- CLAUDE.md's "no third way for an order to exist" rule holds
// even here, deliberately. One real consequence: risk.ValidateManual's kill
// switch check applies to BOTH directions (it is the one gate that also
// blocks reductions, not just new entries -- see risk/manual.go's own doc
// comment), so if the target user's own kill switch is on, the closing
// sells this endpoint tries to place will be REJECTED by the same gate,
// same as any other sell attempt would be. This endpoint does not bypass
// that. Whether flatten should override the kill switch is a further
// product decision -- not one made unilaterally here; if you want that
// behavior, it needs an explicit bypass path added to ValidateManual (or a
// pre-step that clears the kill switch as part of this flow), reviewed on
// its own.
//
// Best-effort per connection and per order: one broker call failing does
// not abort the whole run. A failed order cancellation prevents the close
// for that same symbol, because the still-working order could fill alongside
// the market close and reverse the position. Other symbols and connections
// continue, and the response and audit entry report the partial result.
func (h *FlattenHandler) FlattenAll(c *gin.Context) {
	targetUserID, err := uuid.Parse(c.Param("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	var req FlattenAllRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Confirm != flattenConfirmPhrase {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": fmt.Sprintf("confirmation phrase did not match -- send {\"confirm\": %q} to proceed", flattenConfirmPhrase),
		})
		return
	}

	var connections []models.BrokerConnection
	if err := database.DB.Where("user_id = ? AND status = ?", targetUserID, "connected").
		Find(&connections).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load broker connections"})
		return
	}

	results := make([]flattenConnectionResult, 0, len(connections))
	totalCancelled, totalClosed, totalErrors := 0, 0, 0

	for _, conn := range connections {
		res := flattenConnectionResult{BrokerConnectionID: conn.ID.String(), Broker: conn.Broker}

		b, ok := broker.Get(conn.Broker)
		if !ok || broker.IsStub(b) {
			res.Skipped = "no real broker adapter for this connection"
			results = append(results, res)
			continue
		}

		session, err := resolveSession(c, conn)
		if err != nil {
			res.SessionError = err.Error() // already a safe, generic message -- see brokersession.Resolve
			totalErrors++
			results = append(results, res)
			continue
		}
		ctx := c.Request.Context()
		riskSettings, settingsErr := loadRiskSettingsFor(targetUserID)
		if settingsErr != nil {
			zap.L().Error("flatten: risk settings unavailable; skipping connection before cancelling orders", zap.String("user_id", targetUserID.String()), zap.String("broker_connection_id", conn.ID.String()), zap.Error(settingsErr))
			res.CloseErrors = append(res.CloseErrors, "risk settings are temporarily unavailable; no broker orders were cancelled")
			totalErrors++
			results = append(results, res)
			continue
		}
		if blocked, reason := risk.CheckKillSwitch(riskSettings); blocked {
			res.CloseErrors = append(res.CloseErrors, reason+"; no broker orders were cancelled")
			totalErrors++
			results = append(results, res)
			continue
		}
		// Confirm position access before cancelling anything. We read again
		// after cancellation below so the close quantity reflects the latest
		// broker snapshot, while this preflight avoids removing protection
		// during a known broker position-feed outage.
		if _, err := b.Positions(ctx, session); err != nil {
			res.CloseErrors = append(res.CloseErrors, "could not read positions from broker; no broker orders were cancelled: "+err.Error())
			totalErrors++
			results = append(results, res)
			continue
		}

		var resting []models.Order
		if err := database.DB.Where("broker_connection_id = ? AND broker_order_id <> ''", conn.ID).Find(&resting).Error; err != nil {
			res.CloseErrors = append(res.CloseErrors, "could not read local broker orders; no broker orders were cancelled: "+err.Error())
			totalErrors++
			results = append(results, res)
			continue
		}
		uncancelledSymbols := make(map[string]struct{})
		for _, o := range resting {
			if isTerminalStatus(o.Status) {
				continue
			}
			if err := b.CancelOrder(ctx, session, o.BrokerOrderID); err != nil {
				res.CancelErrors = append(res.CancelErrors, fmt.Sprintf("%s (%s): %s", o.Symbol, o.ID, err.Error()))
				uncancelledSymbols[marketdata.KeyForFeedSymbol(o.Symbol)] = struct{}{}
				totalErrors++
				continue
			}
			database.DB.Model(&models.Order{}).Where("id = ?", o.ID).Update("status", "cancelled")
			res.OrdersCancelled++
			totalCancelled++
		}

		positions, err := b.Positions(ctx, session)
		if err != nil {
			res.CloseErrors = append(res.CloseErrors, "could not read positions from broker: "+err.Error())
			totalErrors++
			results = append(results, res)
			continue
		}

		livePortfolio, livePositions, riskStateErr := brokerRiskState(c, b, conn)

		for _, p := range positions {
			if p.Qty == 0 {
				continue
			}
			// The broker reports the real ticker (e.g. "GILT5YBEES"); every
			// local record this app keeps -- Order.Symbol, risk classification
			// (IsAssetKey), this connection's other orders for the same
			// sleeve -- uses the internal asset-class Key ("GILT") instead.
			// Normalized once here so this loop's own bookkeeping matches the
			// rest of the app; only the broker-facing order request below
			// keeps using p.Symbol, since that's what the broker itself needs.
			symbol := marketdata.KeyForFeedSymbol(p.Symbol)
			if _, unresolved := uncancelledSymbols[symbol]; unresolved {
				res.CloseErrors = append(res.CloseErrors, fmt.Sprintf("%s: skipped close because a resting order could not be confirmed cancelled", symbol))
				totalErrors++
				continue
			}
			side := "sell"
			qty := p.Qty
			if qty < 0 {
				side = "buy"
				qty = -qty
			}

			portfolio := livePortfolio
			currentPositions := livePositions
			if riskStateErr != nil {
				// Fall back to the broker's own position snapshot for the
				// held-quantity check ValidateManual's sell branch needs --
				// still safer than skipping the close entirely, since the
				// quantity being closed comes directly from the broker, not
				// from this app's own possibly-stale bookkeeping.
				currentPositions = map[string]models.Position{symbol: {Symbol: symbol, Qty: p.Qty, AvgCost: p.AvgPrice}}
			}

			decision := risk.ValidateManual(risk.ManualRequest{
				UserID: targetUserID, Mode: "live",
				RiskSettings:     riskSettings,
				Portfolio:        portfolio,
				CurrentPositions: currentPositions,
				UniverseCandles:  candlesForRiskCheck(symbol, currentPositions),
				// This is an emergency reduction using the exact quantity from
				// the broker's position snapshot. Manual sell risk validation
				// checks held quantity and the kill switch; it does not size from
				// a stored market price. Keep flatten available if the market-data
				// feed is the failed component.
				Symbol: symbol, Side: side, Qty: qty, Price: 0,
			}, marketdata.NSESymbols)

			if !decision.Approved {
				res.CloseErrors = append(res.CloseErrors, fmt.Sprintf("%s: %s", symbol, decision.Reason))
				totalErrors++
				continue
			}

			// Day-scoped (not a bare user+connection+symbol key): without a
			// time component, closing this symbol today would permanently
			// block ever flattening a genuinely NEW position opened in the
			// same symbol on a later day -- the key would collide with
			// today's already-used one forever.
			idemKey := fmt.Sprintf("%s:flatten:%s:%s:%s", targetUserID, conn.ID, symbol, time.Now().Format("2006-01-02"))

			// Checked BEFORE calling the broker -- same reasoning as
			// manual_trade.go's placeViaBroker: the ON CONFLICT clause below
			// only protects the LOCAL row from a duplicate insert, and by
			// itself does nothing to stop a retried flatten call (a client
			// retry after a timeout, a second admin click) from reaching
			// b.PlaceOrder a second time and closing the same position twice
			// at the broker. This used to have no pre-check at all: the
			// broker call ran unconditionally, and only the resulting
			// INSERT's ON CONFLICT DO NOTHING silently swallowed the
			// duplicate, leaving a second real order with no local record of
			// it ever happening.
			if existing, found := findOrderByIdemKey(targetUserID, idemKey); found {
				res.PositionsClosed++
				totalClosed++
				zap.L().Info("flatten: symbol already closed earlier in this run or a retried call, not re-closing",
					zap.String("symbol", symbol), zap.String("existing_order_id", existing.ID.String()))
				continue
			}

			// Symbol here is deliberately p.Symbol, not the internal Key --
			// this is the one place in this loop that talks to the broker,
			// and the broker only knows the real ticker.
			orderReq := broker.OrderRequest{
				Symbol: p.Symbol, Side: decision.FinalSide, Qty: decision.FinalQty,
				OrderType: "market", Product: "DELIVERY",
			}
			result, err := b.PlaceOrder(ctx, session, orderReq)
			if err != nil {
				res.CloseErrors = append(res.CloseErrors, fmt.Sprintf("%s: %s", symbol, err.Error()))
				totalErrors++
				continue
			}

			order := models.Order{
				ID: uuid.New(), UserID: targetUserID, Mode: "live",
				Symbol: symbol, Side: decision.FinalSide, OrderType: "market", Qty: decision.FinalQty,
				Status: result.Status, Reason: "admin flatten-all", RiskEval: riskEvalJSON(&decision),
				BrokerConnectionID: &conn.ID, BrokerOrderID: result.BrokerOrderID, IdempotencyKey: idemKey,
			}
			database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)

			res.PositionsClosed++
			totalClosed++
		}

		results = append(results, res)
	}

	summary := fmt.Sprintf("flatten-all for user %s: %d order(s) cancelled, %d position(s) closed, %d error(s)",
		targetUserID, totalCancelled, totalClosed, totalErrors)

	audit.Record(c, audit.Entry{
		Action: audit.ActionAdminFlattenAll, TargetType: "user", TargetID: targetUserID.String(),
		Summary: summary,
		After: gin.H{
			"orders_cancelled": totalCancelled, "positions_closed": totalClosed,
			"errors": totalErrors, "connections": results,
		},
	})

	zap.L().Warn("admin: flatten-all invoked", zap.String("target_user_id", targetUserID.String()),
		zap.Int("orders_cancelled", totalCancelled), zap.Int("positions_closed", totalClosed), zap.Int("errors", totalErrors))

	notify.Create(targetUserID, "trade_rejected", "An administrator flattened your live positions",
		fmt.Sprintf("%d resting order(s) were cancelled and %d position(s) were closed as an emergency action. Check Trades and Orders for details.", totalCancelled, totalClosed), "")

	status := http.StatusOK
	if totalErrors > 0 {
		status = http.StatusMultiStatus
	}
	c.JSON(status, gin.H{
		"orders_cancelled": totalCancelled, "positions_closed": totalClosed,
		"errors": totalErrors, "connections": results,
	})
}
