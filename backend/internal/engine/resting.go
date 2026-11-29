package engine

import (
	"flowtrade/internal/database"
	"flowtrade/internal/ledger"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ---------------------------------------------------------------------------
// RESTING PAPER ORDERS
// ---------------------------------------------------------------------------
// The paper venue accepts market, limit and stop orders, and until now
// honoured only the first: a limit or stop order was stored with its price
// and then filled immediately at the prevailing market price anyway. A paper
// limit-buy at Rs.900 with the market at Rs.1,050 filled at Rs.1,050 -- the
// precise opposite of what the order type means -- with no warning anywhere
// in the UI, which offered all three types as equals.
//
// This is the other half of the fix (see handlers.restingOrder for the
// decision to rest rather than fill): a worker that checks every unfilled
// paper order against the current price each tick and executes the ones whose
// trigger has been reached. Day-order semantics, matching NSE: anything still
// unfilled at the close expires.
// ---------------------------------------------------------------------------

// EndOfTradingDay is the expiry stamped on a resting DAY order: 15:35 IST on
// the order's own trading day -- matching risk.IsMarketOpen's own close
// boundary (moved from 15:30 on 2026-08-03, see that function's doc comment).
func EndOfTradingDay(t time.Time) time.Time {
	local := t.In(marketfeed.IST)
	return time.Date(local.Year(), local.Month(), local.Day(), 15, 35, 0, 0, marketfeed.IST)
}

// workRestingOrders fills or expires every pending paper order.
//
// Runs on every tick regardless of the market gate, because expiry has to
// happen after the close (that's what expiry means) -- but only FILLS while
// the session is open, since a trigger can't be reached by a price that isn't
// moving.
// restingOrderFetchLimit caps how many pending orders one tick will load and
// work. Reaching it (see the warning below) means the oldest 500 got
// processed and every pending order past that cutoff -- neither filled nor
// expired -- sat untouched for this tick, silently, with nothing to show it
// happened.
const restingOrderFetchLimit = 500

func (s *SimulationRuntime) workRestingOrders(priceOf func(string) float64, now time.Time) {
	var resting []models.Order
	if err := database.DB.
		Where("status = ? AND mode = ? AND broker_order_id = ''",
			"pending", "paper").
		Order("created_at asc").Limit(restingOrderFetchLimit).Find(&resting).Error; err != nil {
		s.logger.Error("failed to load resting orders", zap.Error(err))
		return
	}
	if len(resting) == 0 {
		return
	}
	if len(resting) == restingOrderFetchLimit {
		s.logger.Warn("resting order queue likely truncated this tick -- some pending orders past the fetch limit were not worked",
			zap.Int("limit", restingOrderFetchLimit))
	}

	marketOpen, _ := risk.IsMarketOpen(now)

	// Cached per user for this pass -- several resting orders commonly
	// belong to the same user, and this is the only risk re-check a resting
	// order gets between placement and fill (see the kill-switch note
	// below), so it's worth not re-querying it per order.
	riskCache := make(map[uuid.UUID]models.RiskSetting)
	riskErrCache := make(map[uuid.UUID]error)

	for _, order := range resting {
		if order.ExpiresAt != nil && now.After(*order.ExpiresAt) {
			expireOrder(order)
			continue
		}
		if !marketOpen {
			continue
		}

		// The kill switch is the one Risk Engine control that blocks BOTH
		// directions (see risk.ValidateManual's own doc comment: "it means
		// stop everything, including getting out") -- but a resting order
		// was risk-checked once, at placement, and never again. Engaging
		// the kill switch mid-session previously did nothing to an order
		// already resting: it would still fill the moment its trigger was
		// reached. Re-checked here, per order, so a resting fill gets the
		// same one control every other order path re-verifies.
		rs, ok := riskCache[order.UserID]
		if !ok {
			if loadErr, seen := riskErrCache[order.UserID]; seen {
				if loadErr != nil {
					continue
				}
			} else {
				var loadErr error
				rs, loadErr = loadRiskSettings(order.UserID)
				riskErrCache[order.UserID] = loadErr
				if loadErr != nil {
					s.logger.Error("failed to load risk settings; leaving resting order unfilled to fail closed",
						zap.String("order_id", order.ID.String()), zap.Error(loadErr))
					continue
				}
			}
			riskCache[order.UserID] = rs
		}
		if blocked, _ := risk.CheckKillSwitch(rs); blocked {
			continue // stays resting; re-checked next tick
		}

		price := priceOf(order.Symbol)
		if price <= 0 {
			continue // no real price this tick; leave it resting
		}
		if !triggered(order, price) {
			continue
		}
		s.fillResting(order, price, priceOf, now)
	}
}

// triggered reports whether the market has reached this order's price.
func triggered(order models.Order, price float64) bool {
	switch order.OrderType {
	case "limit":
		if order.LimitPrice == nil {
			return false
		}
		if order.Side == "buy" {
			return price <= *order.LimitPrice
		}
		return price >= *order.LimitPrice
	case "stop":
		if order.StopPrice == nil {
			return false
		}
		if order.Side == "buy" {
			return price >= *order.StopPrice
		}
		return price <= *order.StopPrice
	default:
		// A market order should never be resting; fill it on sight rather
		// than leaving it stuck forever.
		return true
	}
}

// executionPriceFor is what a triggered order actually fills at.
//
// A limit order fills at its limit or better; modelled here as exactly the
// limit, which is the conservative assumption (never claims price
// improvement the simulation can't evidence). A triggered stop becomes a
// market order and fills at the market -- the same "stops are not guaranteed
// at their trigger" behaviour a real exchange has.
func executionPriceFor(order models.Order, price float64) float64 {
	if order.OrderType == "limit" && order.LimitPrice != nil {
		return *order.LimitPrice
	}
	return price
}

func (s *SimulationRuntime) fillResting(order models.Order, price float64, priceOf func(string) float64, now time.Time) {
	execPrice := executionPriceFor(order, price)

	// Claim the order BEFORE any money moves -- the same claim-then-act
	// pattern the immediate-fill path already uses (manual_trade.go creates
	// the Order row via ON CONFLICT before calling ApplyFill). This used to
	// run in the other order: ApplyFill first, this guarded update second,
	// with a comment claiming the guard meant "only the one that flips it
	// out of pending proceeds." It didn't -- by the time the guard ran, cash
	// and the position had already moved. Racing this against
	// CancelPaperOrder (which flips status pending->cancelled) meant a user
	// who cancelled between this order being selected and reaching here got
	// debited anyway: the guarded update found zero rows and returned
	// silently, with no Trade row, no notification, and an order the UI
	// showed as "cancelled" while the portfolio had already paid for it.
	// Claiming first means a losing race here affects zero rows and returns
	// before ApplyFill is ever called, so a cancelled order can no longer
	// move money at all.
	claim := database.DB.Model(&models.Order{}).Where("id = ? AND status = ?", order.ID, "pending").
		Updates(map[string]any{
			"status": "filled",
			"reason": fmt.Sprintf("Triggered at Rs.%.2f", price),
		})
	if claim.RowsAffected == 0 {
		return // cancelled, or already resolved, between selection and this claim
	}

	fill, err := ledger.ApplyFill(ledger.Fill{
		UserID: order.UserID, Mode: order.Mode, Symbol: order.Symbol,
		Side: order.Side, Qty: order.Qty, Price: execPrice, PriceOf: priceOf,
	})
	if err != nil {
		// Cash spent elsewhere, or the position sold from under it, between
		// the order being placed and its trigger being reached. Already
		// claimed as "filled" above; revert to "rejected" since the fill
		// never actually happened -- the order book must not claim a fill
		// that isn't real.
		database.DB.Model(&models.Order{}).Where("id = ?", order.ID).
			Updates(map[string]any{"status": "rejected", "reason": err.Error()})
		notify.Create(order.UserID, "trade_rejected",
			fmt.Sprintf("Resting order could not fill: %s %s", order.Side, order.Symbol), err.Error(), "")
		return
	}

	// The fill already happened (ledger.ApplyFill above committed it) --
	// there's nothing left to reject, but a failed insert here silently
	// orphans this fill from the audit trail. Logged loudly rather than
	// swallowed so a real DB error here is at least visible.
	if err := database.DB.Create(&models.Trade{
		ID: uuid.New(), UserID: order.UserID, OrderID: &order.ID, Mode: order.Mode,
		Symbol: order.Symbol, Side: order.Side, Qty: order.Qty,
		Price: execPrice, IntendedPrice: price, PriceSource: PriceSourceStoredBar,
		PnL:         fill.RealizedPnL,
		Explanation: `{"source":"manual","reason":"Resting order triggered"}`,
	}).Error; err != nil {
		zap.L().Error("failed to record Trade after a resting order fill -- fill is real, this row is missing",
			zap.String("order_id", order.ID.String()), zap.Error(err))
	}

	verb := "Bought"
	if order.Side == "sell" {
		verb = "Sold"
	}
	notify.Create(order.UserID, "trade_executed",
		fmt.Sprintf("%s %.0f %s @ Rs.%.2f (%s order triggered)", verb, order.Qty, order.Symbol, execPrice, order.OrderType),
		fmt.Sprintf("Your resting %s order was triggered at Rs.%.2f.", order.OrderType, price), "")

	s.logger.Info("resting order filled",
		zap.String("order_id", order.ID.String()), zap.String("symbol", order.Symbol),
		zap.String("type", order.OrderType), zap.Float64("price", execPrice))
}

func expireOrder(order models.Order) {
	res := database.DB.Model(&models.Order{}).Where("id = ? AND status = ?", order.ID, "pending").
		Updates(map[string]any{
			"status": "expired",
			"reason": "Day order expired unfilled at the market close",
		})
	if res.RowsAffected == 0 {
		return
	}
	notify.Create(order.UserID, "order_expired",
		fmt.Sprintf("Order expired: %s %.0f %s", order.Side, order.Qty, order.Symbol),
		"Your resting order wasn't triggered before the close and has expired. Place it again if you still want it.", "")
}
