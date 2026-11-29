package handlers

import (
	"encoding/json"
	"errors"
	"flowtrade/internal/billing"
	"flowtrade/internal/broker"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/ledger"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// resolveIdempotencyKey scopes an optional client-supplied key to the
// calling user (so two different users can never collide on the same raw
// string) and falls back to a fresh server-generated key when the client
// sends none. A client that wants retry-safety across a network blip or a
// duplicate button click supplies the SAME key on the retried request; one
// that doesn't still gets a real key on the Order row (satisfying "every
// order-creation path uses idempotency_key"), just without cross-request
// dedupe.
func resolveIdempotencyKey(userID uuid.UUID, client *string) string {
	if client != nil && *client != "" {
		return userID.String() + ":" + *client
	}
	return uuid.New().String()
}

// findOrderByIdemKey looks up the order a previous request with this key
// already created, scoped to the same user idempotencyKey was resolved
// against.
func findOrderByIdemKey(userID uuid.UUID, key string) (models.Order, bool) {
	var o models.Order
	if err := database.DB.Where("user_id = ? AND idempotency_key = ?", userID, key).First(&o).Error; err != nil {
		return models.Order{}, false
	}
	return o, true
}

// executionPrice returns the freshest REAL price for a symbol, and whether
// one exists at all.
//
// Prefers the most recent intraday bar over the daily one: the collector
// stores 5-minute bars through the session (see internal/marketfeed), so
// during market hours the daily bar is a stale open-to-now aggregate while
// the intraday bar is minutes old. Filling a manual order at the previous
// daily close while the trade screen displayed a live quote meant the price
// the user saw and the price they got were routinely different numbers.
//
// Never falls back to marketdata.PriceAtAny. That helper is the synthetic
// GBM generator; a fill booked against it has an invented price and
// therefore an invented P&L, and on the broker path an invented order size.
// No real price means no paper fill. Exposure-increasing broker orders also
// use engine.TradeablePrice before risk sizing; reducing broker sells remain
// available because their safety check is held quantity, not price.
func executionPrice(symbol string) (price float64, ok bool) {
	price, _, ok = executionPriceDetails(symbol)
	return price, ok
}

// executionPriceDetails returns the freshest real stored reference price and
// its bar timestamp. Callers that submit real orders must apply the engine's
// tradeability/freshness rule before using it for risk sizing.
func executionPriceDetails(symbol string) (price float64, timestamp *time.Time, ok bool) {
	// Stored bars are keyed by the real ticker, never an asset-class Key
	// ("GILT") -- see marketdata.ResolveFeedSymbol's doc comment. A no-op
	// for every ordinary stock symbol.
	symbol = marketdata.ResolveFeedSymbol(symbol)
	best := 0.0
	var bestTS time.Time

	for _, interval := range []string{"5min", "1day"} {
		bars, err := marketfeed.LoadBars(symbol, interval, 1)
		if err != nil || len(bars) == 0 {
			continue
		}
		bar := bars[len(bars)-1]
		if bar.Close > 0 && bar.TS.After(bestTS) {
			best, bestTS = bar.Close, bar.TS
		}
	}
	if best <= 0 {
		return 0, nil, false
	}
	return best, &bestTS, true
}

// ManualTradeHandler handles user-initiated (not automation-driven) orders
// placed from the "Manual trade" screen.
//
// Every order placed here now passes through the Risk Engine
// (risk.ValidateManual) before anything is filled or sent to a broker. That
// is not a refinement, it is the rule CLAUDE.md states without qualification
// -- "Every candidate order passes through the Risk Engine before it can
// reach a broker" -- and this handler previously did not follow it in either
// direction: the paper path wrote a fill straight to the ledger and the
// broker path called PlaceOrder directly. The kill switch, the daily/weekly/
// monthly loss circuit breakers, the position and sector caps and the
// max-open-positions limit therefore applied to automated orders and to no
// manual order at all, while the Risk Controls screen told the user the
// opposite.
//
// By default a paper order executes against the user's paper portfolio. If
// BrokerConnectionID is supplied, the order routes through that connection's
// real broker.Broker adapter instead (see placeViaBroker) -- a genuinely
// different code path, not a variation on the paper fill: real orders never
// touch the paper Portfolio/Position/Trade tables, since that ledger's
// balances would otherwise be corrupted by real cash movements it never
// priced in.
type ManualTradeHandler struct{}

func NewManualTradeHandler() *ManualTradeHandler { return &ManualTradeHandler{} }

type PlaceManualTradeRequest struct {
	Symbol     string   `json:"symbol" binding:"required"`
	Side       string   `json:"side" binding:"required,oneof=buy sell"`
	Qty        float64  `json:"qty" binding:"required,gt=0"`
	OrderType  string   `json:"order_type" binding:"required,oneof=market limit stop"`
	LimitPrice *float64 `json:"limit_price"`
	// StopPrice is the trigger level for OrderType "stop" -- e.g. "sell if
	// it falls to 1030" or "buy if it breaks above 1040". Distinct from
	// LimitPrice: the broker adapter derives its own execution price near
	// this trigger once it fires (see motilaloswal.marketableLimitPrice),
	// the user only sets the level that arms the order.
	StopPrice          *float64 `json:"stop_price"`
	BrokerConnectionID *string  `json:"broker_connection_id"`
	// IdempotencyKey is optional. When a client resends the exact same
	// request (network timeout, a double form submission) with the same
	// key, it gets the original order back instead of placing a second one
	// -- critical on the real-broker path, where a duplicate is a real
	// order with real money behind it, not just a duplicate DB row.
	IdempotencyKey *string `json:"idempotency_key"`
}

func (h *ManualTradeHandler) Place(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req PlaceManualTradeRequest
	if !bindJSON(c, &req) {
		return
	}

	// manual_trading_blocked is a buy-side-only gate, same "reducing risk is
	// never blocked" reasoning as everywhere else in this codebase -- an
	// account under review can still exit a position, just not open a new
	// one. See models.UserRestriction's own doc comment.
	if req.Side == "buy" {
		if blocked, reason := activeRestriction(userID, models.RestrictionManualTradingBlocked); blocked {
			c.JSON(http.StatusForbidden, gin.H{"error": "Manual buy orders are currently restricted on this account: " + reason})
			return
		}
		if blocked, reason := phoneNotVerified(userID); blocked {
			c.JSON(http.StatusForbidden, gin.H{"error": reason})
			return
		}
	}

	if _, ok := marketdata.SymbolMap[req.Symbol]; !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown symbol"})
		return
	}

	// NSE cash equity trades in whole shares; single-stock futures in whole
	// lots. Rejected here rather than silently floored, because a manual
	// order's quantity is the user's own explicit instruction -- quietly
	// changing it would place a different order than the one they submitted.
	// marketdata.LotSizeFor is 1 for cash equity, so this is unchanged there.
	lotSize := marketdata.LotSizeFor(req.Symbol)
	if req.Qty != risk.RoundToLot(req.Qty, lotSize) {
		msg := fmt.Sprintf("Quantity must be a whole number of shares -- NSE cash equity cannot trade %.4f units", req.Qty)
		if lotSize > 1 {
			msg = fmt.Sprintf("Quantity must be a whole multiple of the %.0f-unit lot size (you asked for %.4f)", lotSize, req.Qty)
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}

	if req.OrderType == "limit" && (req.LimitPrice == nil || *req.LimitPrice <= 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a limit order needs a limit price"})
		return
	}
	if req.OrderType == "stop" && (req.StopPrice == nil || *req.StopPrice <= 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a stop order needs a stop price"})
		return
	}

	idemKey := resolveIdempotencyKey(userID, req.IdempotencyKey)

	if req.BrokerConnectionID != nil && *req.BrokerConnectionID != "" {
		placeViaBroker(c, userID, req, idemKey)
		return
	}

	placePaper(c, userID, req, idemKey)
}

// placePaper executes (or rests) a manual order against the paper portfolio.
func placePaper(c *gin.Context, userID uuid.UUID, req PlaceManualTradeRequest, idemKey string) {
	const mode = "paper"

	// Trial trade-count cap (see internal/billing) -- a no-op unless an
	// admin has turned featureflags.FlagPaidTrial on. Buy-side only, same
	// "reducing risk is never blocked" reasoning as activeRestriction/
	// phoneNotVerified just above: hitting the cap must never trap an
	// existing paper position open.
	if req.Side == "buy" {
		if blocked, reason := billing.CheckTradeLimit(userID); blocked {
			c.JSON(http.StatusForbidden, gin.H{"error": reason})
			return
		}
	}

	marketPrice, hasPrice := executionPrice(req.Symbol)
	if !hasPrice {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "No real market data for this symbol yet -- FlowTrade will not fill an order at a simulated price. Try again once the feed has caught up.",
		})
		return
	}

	var portfolio models.Portfolio
	if err := database.DB.Where("user_id = ? AND mode = ?", userID, mode).First(&portfolio).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "paper portfolio not found"})
		return
	}

	positions := loadPositions(portfolio.ID)

	// The price this order would actually transact at.
	//
	// A limit price is the WORST price the user will accept, not the price
	// they get. An immediately-marketable limit buy (limit above the market)
	// fills at the market, which is better than the limit; only a resting
	// order that later triggers fills at its limit. Treating the limit as the
	// execution price meant a buy limit of Rs.9,999 on a stock trading at
	// Rs.2,306 filled at Rs.9,999 -- charging the user four times the market
	// price for asking to pay no more than that.
	execPrice := marketPrice
	if req.OrderType == "limit" && req.LimitPrice != nil {
		limit := *req.LimitPrice
		if req.Side == "buy" && limit < marketPrice {
			execPrice = limit
		} else if req.Side == "sell" && limit > marketPrice {
			execPrice = limit
		}
		// Otherwise the market price is at least as good as the limit, so
		// that's what it transacts at.
	}

	// Every manual order through the Risk Engine, same gates the automated
	// path clears -- see this file's type doc comment.
	riskSettings, err := loadRiskSettingsFor(userID)
	if err != nil {
		zap.L().Error("manual trade: risk settings unavailable; rejecting order", zap.String("user_id", userID.String()), zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Risk settings are temporarily unavailable; the order was not submitted"})
		return
	}
	decision := risk.ValidateManual(risk.ManualRequest{
		UserID: userID, Mode: mode,
		RiskSettings:     riskSettings,
		Portfolio:        portfolio,
		CurrentPositions: positions,
		UniverseCandles:  candlesForRiskCheck(req.Symbol, positions),
		Symbol:           req.Symbol, Side: req.Side, Qty: req.Qty, Price: execPrice,
	}, marketdata.NSESymbols)

	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: mode,
		Symbol: req.Symbol, Side: req.Side, OrderType: req.OrderType, Qty: req.Qty,
		LimitPrice: req.LimitPrice, StopPrice: req.StopPrice,
		RiskEval:       riskEvalJSON(&decision),
		IdempotencyKey: idemKey,
	}

	if !decision.Approved {
		order.Status = "rejected"
		order.Reason = decision.Reason
		database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": decision.Reason, "order": order})
		return
	}

	// ---- Resting orders -------------------------------------------------
	// A limit or stop order whose trigger hasn't been reached does NOT fill.
	//
	// This used to be the single most misleading behaviour in the app: the
	// order type was stored and then completely ignored, so `Status` was set
	// to "filled" at the CURRENT market price regardless. A paper limit-buy
	// at Rs.900 with the market at Rs.1,050 filled instantly at Rs.1,050 --
	// the exact opposite of what a limit order means, and the UI offered all
	// three types with no caveat.
	if resting, reason := restingOrder(req, marketPrice); resting {
		order.Status = "pending"
		order.Reason = reason
		expiry := engine.EndOfTradingDay(time.Now())
		order.ExpiresAt = &expiry
		if err := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create order"})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"order": order, "resting": true, "message": reason})
		return
	}

	// ---- Immediate fill --------------------------------------------------
	order.Status = "filled"
	createResult := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
	if createResult.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create order"})
		return
	}
	if createResult.RowsAffected == 0 {
		// Retried request carrying the same idempotency key as an order that
		// already filled -- return the original outcome rather than filling
		// the paper portfolio a second time. If the row genuinely can't be
		// found (a key collision with a deleted order), fail rather than fill:
		// an unexplained duplicate fill is worse than a failed retry.
		existing, found := findOrderByIdemKey(userID, idemKey)
		if !found {
			c.JSON(http.StatusConflict, gin.H{"error": "this order could not be recorded; nothing was filled"})
			return
		}
		var existingTrade models.Trade
		database.DB.Where("order_id = ?", existing.ID).First(&existingTrade)
		c.JSON(http.StatusOK, gin.H{
			"order": existing, "trade": existingTrade, "portfolio": portfolio, "duplicate": true,
		})
		return
	}

	fill, err := ledger.ApplyFill(ledger.Fill{
		UserID: userID, Mode: mode, Symbol: req.Symbol,
		Side: req.Side, Qty: req.Qty, Price: execPrice,
		PriceOf: storedPriceLookup,
	})
	if err != nil {
		msg := ledgerErrorMessage(err)
		database.DB.Model(&models.Order{}).Where("id = ?", order.ID).
			Updates(map[string]any{"status": "rejected", "reason": msg})
		status := http.StatusUnprocessableEntity
		if !errors.Is(err, ledger.ErrInsufficientCash) && !errors.Is(err, ledger.ErrInsufficientPosition) {
			status = http.StatusInternalServerError
		}
		c.JSON(status, gin.H{"error": msg})
		return
	}

	trade := models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, Mode: mode,
		Symbol: req.Symbol, Side: req.Side, Qty: req.Qty,
		Price: execPrice, IntendedPrice: marketPrice, PriceSource: engine.PriceSourceStoredBar,
		PnL:         fill.RealizedPnL,
		Explanation: `{"source":"manual","reason":"Manual order, risk-checked"}`,
	}
	// The fill already happened (ledger.ApplyFill above committed it) --
	// there's nothing left to reject, but a failed insert here silently
	// orphans this fill from the audit trail. Logged loudly rather than
	// swallowed so a real DB error here is at least visible.
	if err := database.DB.Create(&trade).Error; err != nil {
		zap.L().Error("failed to record Trade after a manual fill -- fill is real, this row is missing",
			zap.String("order_id", order.ID.String()), zap.Error(err))
	}

	title := "Bought"
	if req.Side == "sell" {
		title = "Sold"
	}
	notify.Create(userID, "trade_executed",
		fmt.Sprintf("%s %.0f %s @ Rs.%.2f (manual order)", title, req.Qty, req.Symbol, execPrice),
		"Manual order", "")

	c.JSON(http.StatusCreated, gin.H{"order": order, "trade": trade, "portfolio": fill.Portfolio})
}

// restingOrder reports whether this order should sit unfilled awaiting its
// trigger, and why. A market order never rests. A limit order rests until
// the market reaches its price; a stop order rests until the market crosses
// its trigger.
func restingOrder(req PlaceManualTradeRequest, marketPrice float64) (bool, string) {
	switch req.OrderType {
	case "limit":
		limit := *req.LimitPrice
		if req.Side == "buy" && marketPrice > limit {
			return true, fmt.Sprintf("Resting: will buy when %s trades at or below Rs.%.2f (currently Rs.%.2f)", req.Symbol, limit, marketPrice)
		}
		if req.Side == "sell" && marketPrice < limit {
			return true, fmt.Sprintf("Resting: will sell when %s trades at or above Rs.%.2f (currently Rs.%.2f)", req.Symbol, limit, marketPrice)
		}
		return false, "" // marketable: fills now, at the limit price
	case "stop":
		stop := *req.StopPrice
		if req.Side == "buy" && marketPrice < stop {
			return true, fmt.Sprintf("Resting: will buy when %s breaks above Rs.%.2f (currently Rs.%.2f)", req.Symbol, stop, marketPrice)
		}
		if req.Side == "sell" && marketPrice > stop {
			return true, fmt.Sprintf("Resting: will sell when %s falls to Rs.%.2f (currently Rs.%.2f)", req.Symbol, stop, marketPrice)
		}
		return false, "" // already triggered: fills now
	default:
		return false, ""
	}
}

// loadPositions reads a portfolio's open positions keyed by symbol.
func loadPositions(portfolioID uuid.UUID) map[string]models.Position {
	var rows []models.Position
	database.DB.Where("portfolio_id = ?", portfolioID).Find(&rows)
	out := make(map[string]models.Position, len(rows))
	for _, p := range rows {
		out[p.Symbol] = p
	}
	return out
}

// loadRiskSettingsFor applies defaults only for a user who has no settings
// row yet. All other read failures propagate so order handlers fail closed.
func loadRiskSettingsFor(userID uuid.UUID) (models.RiskSetting, error) {
	return loadRiskSettingsFrom(database.DB, userID)
}

func loadRiskSettingsFrom(db *gorm.DB, userID uuid.UUID) (models.RiskSetting, error) {
	if db == nil {
		return models.RiskSetting{}, fmt.Errorf("database unavailable while loading risk settings")
	}
	var rs models.RiskSetting
	if err := db.Model(&models.RiskSetting{}).Where("user_id = ?", userID).First(&rs).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return risk.DefaultRiskSetting(userID, risk.ProfileBalanced), nil
		}
		return models.RiskSetting{}, fmt.Errorf("load risk settings for user %s: %w", userID, err)
	}
	return rs, nil
}

// candlesForRiskCheck loads the daily bars the Risk Engine's exposure and
// volatility stages need: the symbol being traded, plus every symbol already
// held (so held positions can be valued and their sectors totalled).
func candlesForRiskCheck(symbol string, positions map[string]models.Position) map[string][]marketdata.Candle {
	wanted := map[string]bool{symbol: true}
	for held := range positions {
		wanted[held] = true
	}

	out := make(map[string][]marketdata.Candle, len(wanted))
	for sym := range wanted {
		// Loaded by real ticker, stored back under sym (the internal Key) so
		// this map stays keyed the same way CurrentPositions/Symbol already
		// are -- see marketdata.ResolveFeedSymbol's doc comment.
		bars, err := marketfeed.LoadBars(marketdata.ResolveFeedSymbol(sym), "1day", 300)
		if err != nil || len(bars) == 0 {
			continue
		}
		candles := make([]marketdata.Candle, 0, len(bars))
		for _, b := range bars {
			candles = append(candles, marketdata.Candle{
				Ts: b.TS.UnixMilli(), Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume,
			})
		}
		out[sym] = candles
	}
	return out
}

// storedPriceLookup values a position from stored bars, for the ledger's
// mark-to-market pass. Returns 0 when nothing real is stored, which the
// ledger reads as "hold at cost".
func storedPriceLookup(symbol string) float64 {
	price, ok := executionPrice(symbol)
	if !ok {
		return 0
	}
	return price
}

// placeViaBroker routes a manual order through a real broker.Broker adapter
// instead of the paper engine. It never touches Portfolio/Position/Trade --
// those tables are the paper ledger's state of record, and a real order's
// cash/quantity effects belong to the broker's own account, not this app's
// simulated one. The resulting models.Order is created either way so the
// order still shows up in order history, tagged with which broker executed
// it (see models.Order.BrokerConnectionID/BrokerOrderID).
func placeViaBroker(c *gin.Context, userID uuid.UUID, req PlaceManualTradeRequest, idemKey string) {
	// Checked BEFORE anything touches the broker: unlike the paper path
	// (where ON CONFLICT DO NOTHING on Create() alone is enough, since
	// nothing external happens before that insert), a retried request here
	// must never reach b.PlaceOrder a second time -- that would be a real
	// duplicate order at the broker, not just a duplicate local row. The
	// ON CONFLICT clauses on the Create() calls below remain as a
	// defense-in-depth backstop for the race between this check and the
	// insert (two concurrent requests with the same key), not the primary
	// guard.
	if existing, found := findOrderByIdemKey(userID, idemKey); found {
		c.JSON(http.StatusOK, gin.H{"order": existing, "duplicate": true})
		return
	}

	reject := func(status int, reason string, conn *uuid.UUID, decision *risk.Decision) {
		order := models.Order{
			ID: uuid.New(), UserID: userID, Mode: "live", Symbol: req.Symbol, Side: req.Side,
			OrderType: req.OrderType, Qty: req.Qty, LimitPrice: req.LimitPrice, StopPrice: req.StopPrice,
			BrokerConnectionID: conn, Status: "rejected", Reason: reason,
			RiskEval:       riskEvalJSON(decision),
			IdempotencyKey: idemKey,
		}
		database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
		c.JSON(status, gin.H{"error": reason, "order": order})
	}

	// Rollout gate, ahead of KYC: live trading is being verified end-to-end
	// before it's opened beyond the platform operator. See the identical
	// gate and comment on automation.go's Create -- lift both together.
	if role, _ := c.Get("role"); role != "admin" {
		reject(http.StatusForbidden,
			"live trading is temporarily restricted to platform administrators while it's being verified end-to-end -- paper remains fully available", nil, nil)
		return
	}

	// Real money, real broker -- gated on KYC before anything else here,
	// same as the idempotency pre-check above. See api/handlers/kyc.go.
	// Paper orders and simply connecting/viewing a broker are NOT gated:
	// this is the one place an order actually leaves this app.
	var profile models.Profile
	if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil || profile.KYCStatus != "verified" {
		reject(http.StatusForbidden,
			"KYC verification required before placing real orders -- submit your details on the Settings page", nil, nil)
		return
	}

	connID, err := uuid.Parse(*req.BrokerConnectionID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid broker_connection_id"})
		return
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ? AND user_id = ?", connID, userID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "broker connection not found"})
		return
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no adapter registered for this broker"})
		return
	}

	// ---- Risk Engine, before the order leaves this app -------------------
	// The live book, not the paper one: a real order is checked against the
	// positions and cash the BROKER reports, since that is what it will
	// actually consume. A broker that can't report them fails the order
	// rather than being waved through -- an unmeasurable account is not a
	// safe one to place unattended orders into.
	livePortfolio, livePositions, err := brokerRiskState(c, b, conn)
	if err != nil {
		// err can carry raw broker/MO response detail (see brokerRiskState) --
		// logged, not appended to the client-facing message.
		zap.L().Warn("manual_trade: broker risk state read failed", zap.String("broker", conn.Broker), zap.Error(err))
		reject(http.StatusBadGateway,
			"Couldn't read your account from "+brokerDisplayNames[conn.Broker]+" to risk-check this order", &conn.ID, nil)
		return
	}

	refPrice, barTS, hasPrice := executionPriceDetails(req.Symbol)
	if req.Side == "buy" && (!hasPrice || !engine.TradeablePrice(refPrice, engine.PriceSourceStoredBar, barTS, time.Now(), req.Symbol)) {
		reject(http.StatusServiceUnavailable,
			"No fresh real market price for "+req.Symbol+" right now, so this exposure-increasing live order can't be risk-checked or submitted", &conn.ID, nil)
		return
	}
	if req.OrderType == "limit" && req.LimitPrice != nil {
		refPrice = *req.LimitPrice
	} else if !hasPrice {
		// A sell is validated only against the broker-reported held quantity;
		// it reduces risk and must remain available during a data outage.
		refPrice = 0
	}

	riskSettings, err := loadRiskSettingsFor(userID)
	if err != nil {
		zap.L().Error("manual broker order: risk settings unavailable; rejecting order", zap.String("user_id", userID.String()), zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Risk settings are temporarily unavailable; the order was not submitted"})
		return
	}
	decision := risk.ValidateManual(risk.ManualRequest{
		UserID: userID, Mode: "live",
		RiskSettings:     riskSettings,
		Portfolio:        livePortfolio,
		CurrentPositions: livePositions,
		UniverseCandles:  candlesForRiskCheck(req.Symbol, livePositions),
		Symbol:           req.Symbol, Side: req.Side, Qty: req.Qty, Price: refPrice,
	}, marketdata.NSESymbols)
	if !decision.Approved {
		reject(http.StatusUnprocessableEntity, decision.Reason, &conn.ID, &decision)
		return
	}

	session, err := resolveSession(c, conn)
	if err != nil {
		reject(http.StatusUnprocessableEntity, err.Error(), &conn.ID, &decision)
		return
	}

	orderReq := broker.OrderRequest{
		Symbol:    req.Symbol,
		Side:      req.Side,
		Qty:       req.Qty,
		OrderType: req.OrderType,
		Product:   "DELIVERY",
	}
	if req.LimitPrice != nil {
		orderReq.Price = *req.LimitPrice
	}
	if req.OrderType == "stop" && req.StopPrice != nil {
		orderReq.TriggerPrice = *req.StopPrice
	}

	order := models.Order{
		ID: uuid.New(), UserID: userID, Mode: "live", Symbol: req.Symbol, Side: req.Side,
		OrderType: req.OrderType, Qty: req.Qty, LimitPrice: req.LimitPrice, StopPrice: req.StopPrice,
		BrokerConnectionID: &conn.ID, Status: "submitting",
		RiskEval: riskEvalJSON(&decision), IdempotencyKey: idemKey,
	}
	order, created, persistErr := createBrokerOrderIntent(order)
	if persistErr != nil {
		zap.L().Error("manual_trade: failed to persist broker order intent; order was not sent", zap.Error(persistErr))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not persist order intent; no broker order was sent"})
		return
	}
	if !created {
		c.JSON(http.StatusOK, gin.H{"order": order, "duplicate": true})
		return
	}

	result, err := b.PlaceOrder(c.Request.Context(), session, orderReq)
	broker.RecordOrderPlaced(conn.Broker, err == nil)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, broker.ErrTradingNotConfigured) || errors.Is(err, broker.ErrNotImplemented) || errors.Is(err, broker.ErrNotConfigured) {
			status = http.StatusUnprocessableEntity
		}
		order.Status = "submission_unknown"
		order.Reason = brokerErrorMessage(conn, err)
		if saveErr := database.DB.Save(&order).Error; saveErr != nil {
			zap.L().Error("manual_trade: broker error and unresolved intent could not be saved", zap.String("order_id", order.ID.String()), zap.Error(saveErr))
		}
		c.JSON(status, gin.H{
			"error": "broker submission outcome may be uncertain; check the broker order book before retrying",
			"order": order,
		})
		return
	}
	if result.BrokerOrderID == "" {
		order.Status = "submission_unknown"
		order.Reason = "broker accepted order request without returning an order ID"
		if saveErr := database.DB.Save(&order).Error; saveErr != nil {
			zap.L().Error("manual_trade: broker omitted order ID and unresolved intent could not be saved", zap.String("order_id", order.ID.String()), zap.Error(saveErr))
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": order.Reason + "; check the broker order book before retrying", "order": order})
		return
	}
	order.BrokerOrderID = result.BrokerOrderID
	order.Status = result.Status
	order.Reason = result.Reason
	if order.Status == "" {
		order.Status = "submitted"
	}
	if err := database.DB.Save(&order).Error; err != nil {
		zap.L().Error("manual_trade: broker accepted order but acknowledgement could not be saved", zap.String("order_id", order.ID.String()), zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "broker accepted the order but FlowTrade could not save the acknowledgement; check the broker order book", "order": order})
		return
	}

	notify.Create(userID, "trade_executed", "Order submitted to "+brokerDisplayNames[conn.Broker],
		req.Side+" "+req.Symbol+" -- broker order "+result.BrokerOrderID, "")

	c.JSON(http.StatusCreated, gin.H{"order": order, "broker_result": result})
}

// createBrokerOrderIntent records the request's idempotency key before an
// external broker call. A database failure means no order may be sent.
func createBrokerOrderIntent(order models.Order) (models.Order, bool, error) {
	if database.DB == nil {
		return models.Order{}, false, fmt.Errorf("database unavailable")
	}
	created := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
	if created.Error != nil {
		return models.Order{}, false, created.Error
	}
	if created.RowsAffected > 0 {
		return order, true, nil
	}
	var existing models.Order
	if err := database.DB.Where("user_id = ? AND idempotency_key = ?", order.UserID, order.IdempotencyKey).First(&existing).Error; err != nil {
		return models.Order{}, false, err
	}
	return existing, false, nil
}

// brokerRiskState builds the Portfolio/Positions the Risk Engine needs for a
// real order, from the broker's own reported state rather than the local
// paper ledger. Mirrors engine.LiveRuntime.liveState, scoped to a whole
// connection instead of one automation.
func brokerRiskState(c *gin.Context, b broker.Broker, conn models.BrokerConnection) (models.Portfolio, map[string]models.Position, error) {
	session, err := resolveSession(c, conn)
	if err != nil {
		return models.Portfolio{}, nil, err
	}
	ctx := c.Request.Context()

	positions, err := b.Positions(ctx, session)
	if err != nil {
		return models.Portfolio{}, nil, fmt.Errorf("reading positions: %w", err)
	}
	balance, err := b.Balance(ctx, session)
	if err != nil {
		return models.Portfolio{}, nil, fmt.Errorf("reading balance: %w", err)
	}

	posMap := make(map[string]models.Position, len(positions))
	var equity float64
	for _, p := range positions {
		if p.Qty == 0 {
			continue
		}
		posMap[p.Symbol] = models.Position{Symbol: p.Symbol, Qty: p.Qty, AvgCost: p.AvgPrice}
		ltp := p.LTP
		if ltp <= 0 {
			ltp = p.AvgPrice
		}
		equity += p.Qty * ltp
	}

	return models.Portfolio{Cash: balance.AvailableCash, EquityValue: equity}, posMap, nil
}

// riskEvalJSON renders a risk decision for models.Order.RiskEval.
//
// Returns "{}" rather than "" for a nil decision: RiskEval is a jsonb column
// and Postgres rejects an empty string as invalid json (SQLSTATE 22P02).
// Four call sites in this file hit exactly that before the column gained a
// default, and the default only covers a field left at its zero value on
// Create -- an explicitly-set empty string still fails.
func riskEvalJSON(d *risk.Decision) string {
	if d == nil {
		return "{}"
	}
	b, err := json.Marshal(d)
	if err != nil || len(b) == 0 {
		return "{}"
	}
	return string(b)
}

func brokerErrorMessage(conn models.BrokerConnection, err error) string {
	name := brokerDisplayNames[conn.Broker]
	switch {
	case errors.Is(err, broker.ErrTradingNotConfigured):
		return name + " trading isn't fully connected yet -- add its Interactive API credentials to enable real order placement."
	case errors.Is(err, broker.ErrNotImplemented):
		return name + " doesn't have a real trading integration yet."
	case errors.Is(err, broker.ErrNotConfigured):
		return name + " isn't configured yet."
	default:
		return err.Error()
	}
}
