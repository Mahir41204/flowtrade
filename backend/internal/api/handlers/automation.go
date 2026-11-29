package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"flowtrade/internal/audit"
	"flowtrade/internal/billing"
	"flowtrade/internal/broker"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/featureflags"
	"flowtrade/internal/ledger"
	"flowtrade/internal/livemarket"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/risk"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

type AutomationHandler struct{}

func (h *AutomationHandler) GetAll(c *gin.Context) {
	userID, _ := c.Get("user_id")

	var automations []models.Automation
	if err := database.DB.Preload("Strategy").Where("user_id = ?", userID).Order("started_at desc").Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch automations"})
		return
	}

	c.JSON(http.StatusOK, automations)
}

type CreateAutomationRequest struct {
	StrategyID         string  `json:"strategy_id" binding:"required"`
	BrokerConnectionID *string `json:"broker_connection_id"`
	Mode               string  `json:"mode" binding:"required"`
	Capital            float64 `json:"capital" binding:"required"`
	RiskConfig         string  `json:"risk_config"`
	// UniverseMode picks which candidate-pool rule this automation uses --
	// "all", "watchlist", or "custom" (see models.Automation.UniverseMode
	// and engine.ResolveUniverse). Omitted/empty defaults to "all" here,
	// deliberately NOT the same as the column's own DB default ("watchlist",
	// which exists only to preserve pre-existing rows' behavior -- see that
	// field's doc comment).
	UniverseMode string `json:"universe_mode"`
	// Symbols is only read when UniverseMode is "custom" -- the tickers THIS
	// automation's candidate pool is confined to, independent of the user's
	// shared watchlist and every other automation.
	Symbols []string `json:"symbols"`
	// Timeframe is the bar granularity this automation's strategy signals
	// are generated from -- omitted/"1day" preserves the only behavior that
	// existed before this field (see models.Automation.Timeframe and
	// engine.ValidateTimeframe for the accepted values).
	Timeframe string `json:"timeframe"`
	// CustomTimeframeDays is only read when Timeframe == "custom".
	CustomTimeframeDays int `json:"custom_timeframe_days"`
	// InstrumentType is "equity" (default; every automation before this
	// existed) or "futures" -- the latter ranks over the continuous "-FUT"
	// universe, sizes in whole exchange lots, and is paper-only + feature-
	// flag gated in this stage.
	InstrumentType string `json:"instrument_type"`
}

// validAutomationModes mirrors the two modes engine.go's tick()/live.go's
// LiveRuntime actually understand -- anything else would still get stored
// and ticked, just against state under whatever arbitrary mode string was
// submitted (see models.Portfolio's (user_id, mode) unique index), silently
// fragmenting a user's real state rather than failing loudly. "live" is
// real money via a connected broker -- see the dedicated gate below, well
// beyond just being an allowed string here.
//
// A third mode, "live_sim", existed here until it was removed: it ran
// through the exact same simulated-fill code path as paper (see engine.go's
// runTick, which never branched between the two), required a broker
// connection it then never actually read during execution, and existed
// purely as an extra probationary rung between paper and live -- gating
// nothing paper itself couldn't gate.
var validAutomationModes = map[string]bool{"paper": true, "live": true}

// resolveInstrumentType normalises + validates a deploy/edit request's
// instrument_type against the strategy and mode. Returns the resolved type
// ("equity" or "futures") and false (having already written the HTTP error) on
// any problem. Shared by Create and UpdateConfig so the futures gate can't
// drift between them.
//
// Futures rules for this stage: flag-gated (admin bypasses via
// requirePhase2Gate), paper-only, and only for a strategy an admin has marked
// SupportsFutures that also ranks over a stock pool.
func resolveInstrumentType(c *gin.Context, raw, mode string, strategy models.Strategy) (string, bool) {
	instrument := raw
	if instrument == "" {
		instrument = "equity"
	}
	if instrument != "equity" && instrument != "futures" {
		c.JSON(http.StatusBadRequest, gin.H{"error": `instrument_type must be "equity" or "futures"`})
		return "", false
	}
	if instrument == "futures" {
		if requirePhase2Gate(c, featureflags.FlagSingleStockFutures) {
			return "", false
		}
		if mode != "paper" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": "futures automations are limited to paper mode for now -- live single-stock futures trading isn't enabled yet"})
			return "", false
		}
		if !strategy.FuturesCapable() {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s is not enabled for single-stock futures", strategy.Name)})
			return "", false
		}
		if !engine.SymbolScoped(strategy.EngineKey) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s trades a fixed set of instruments rather than ranking over a stock pool, so it can't be run on single-stock futures", strategy.Name)})
			return "", false
		}
	}
	return instrument, true
}

// cleanInstrumentPool validates a custom symbol list for the given instrument
// type: against marketdata.SymbolMap for equity, or marketdata.FUTSymbolMap
// (accepting either the "-FUT" ticker or the bare underlying) for futures.
// Returns the cleaned, JSON-encoded list, or false (error already written).
func cleanInstrumentPool(c *gin.Context, raw []string, instrument string) (string, bool) {
	if len(raw) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "choose at least one stock, or use a different pool option"})
		return "", false
	}
	seen := make(map[string]bool, len(raw))
	cleaned := make([]string, 0, len(raw))
	for _, r := range raw {
		sym := strings.ToUpper(strings.TrimSpace(r))
		if sym == "" {
			continue
		}
		if instrument == "futures" {
			if !marketdata.IsFuturesSymbol(sym) {
				if ft, ok := marketdata.FuturesTickerFor(sym); ok {
					sym = ft
				} else {
					c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("no single-stock future for %q", r)})
					return "", false
				}
			}
		} else if _, ok := marketdata.SymbolMap[sym]; !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("unknown symbol %q", sym)})
			return "", false
		}
		if seen[sym] {
			continue
		}
		seen[sym] = true
		cleaned = append(cleaned, sym)
	}
	if len(cleaned) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbols list is empty after validation"})
		return "", false
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode symbols"})
		return "", false
	}
	return string(encoded), true
}

// defaultFuturesMinCapital is the fallback floor when config wasn't loaded
// with FUTURES_MIN_CAPITAL (LoadConfig defaults it to this same value). Mirrors
// the frontend's FUTURES_MIN_CAPITAL hint.
const defaultFuturesMinCapital = 300000.0

// futuresAwareMinCapital raises a strategy's ordinary MinCapital to the futures
// floor for a futures deploy (one lot is often Rs.3-20 lakh).
func futuresAwareMinCapital(strategy models.Strategy, instrument string) float64 {
	minCap := strategy.MinCapital
	if instrument != "futures" {
		return minCap
	}
	floor := config.AppConfig.FuturesMinCapital
	if floor <= 0 {
		floor = defaultFuturesMinCapital
	}
	if floor > minCap {
		return floor
	}
	return minCap
}

// shadowModeMinDays is the probation period a (user, strategy) pair must
// spend in paper mode before that user can deploy the same strategy live.
// The probation belongs to the user+strategy combination, not to a single
// automation's lifetime: once ANY paper automation for that pair has
// existed this long (running, paused, or stopped -- calendar time, not
// "time spent running"), every subsequent live deploy of that strategy for
// that user is allowed, including a brand new automation instance.
//
// Set to 0 -- a deliberate product decision, not an unset default -- so
// paperTrackRecordAge's elapsed-time check below never blocks anyone: the
// owner needs to be able to test the live path themselves without waiting
// out a clock, and the product decision is that a user who has already
// cleared every other live-money gate (KYC verified, the strategy marked
// SEBI-registered by an admin, a connected broker -- see this function's own
// checks further down) shouldn't ALSO be forced to wait a fixed number of
// days once those are satisfied. What this does NOT remove: !everPaper below
// still requires that the (user, strategy) pair has been deployed in paper
// mode at least once, ever, before live is reachable -- so the path to live
// still runs through paper first, it just isn't timed. Raise this back
// above 0 if a real minimum holding period is wanted later; every check
// below still uses this constant, not a hardcoded number.
const shadowModeMinDays = 0

// paperTrackRecordAge reports how long ago (userID, strategyID) was first
// deployed in paper mode, and whether it's ever been deployed in paper mode
// at all.
func paperTrackRecordAge(userID, strategyID uuid.UUID) (age time.Duration, everPaper bool) {
	var earliest models.Automation
	err := database.DB.
		Where("user_id = ? AND strategy_id = ? AND mode = ?", userID, strategyID, "paper").
		Order("started_at asc").
		First(&earliest).Error
	if err != nil {
		return 0, false
	}
	return time.Since(earliest.StartedAt), true
}

func (h *AutomationHandler) Create(c *gin.Context) {
	userID, _ := c.Get("user_id")

	// Checked before anything else: an admin-imposed deployments_blocked
	// restriction is a precaution while an account is under review, and
	// should turn away a new deployment before any other validation runs --
	// see models.UserRestriction's own doc comment. Automations already
	// running are never touched by this; only NEW ones are refused.
	if blocked, reason := activeRestriction(userID.(uuid.UUID), models.RestrictionDeploymentsBlocked); blocked {
		c.JSON(http.StatusForbidden, gin.H{"error": "New automation deployments are currently restricted on this account: " + reason})
		return
	}

	// Applies to every mode -- paper and live -- not just real money. See
	// phoneNotVerified's own doc comment.
	if blocked, reason := phoneNotVerified(userID.(uuid.UUID)); blocked {
		c.JSON(http.StatusForbidden, gin.H{"error": reason})
		return
	}

	var req CreateAutomationRequest
	if !bindJSON(c, &req) {
		return
	}

	strategyUUID, err := uuid.Parse(req.StrategyID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	if !validAutomationModes[req.Mode] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be \"paper\" or \"live\""})
		return
	}

	// Trial caps (see internal/billing) -- a no-op unless an admin has
	// turned featureflags.FlagPaidTrial on, and only ever checked for
	// paper deployments (the free trial's whole product).
	if blocked, reason := billing.CheckAutomationLimit(userID.(uuid.UUID), strategyUUID, req.Mode); blocked {
		c.JSON(http.StatusForbidden, gin.H{"error": reason})
		return
	}

	// Looked up before creating anything: the min-capital check below needs
	// it, and there's no point writing a row for a strategy that doesn't
	// exist. This used to run AFTER Create(), purely to get a display name
	// for the notification -- capital was never actually checked against it.
	var strategy models.Strategy
	if err := database.DB.First(&strategy, "id = ?", strategyUUID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	if !strategyVisibleTo(strategy, userID.(uuid.UUID)) {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	// Candidate-pool choice -- validated regardless of trading mode, since a
	// paper deployment can want a confined or full-universe pool just as
	// much as a live one. Defaults to "all", not the column's "watchlist"
	// default -- see CreateAutomationRequest.UniverseMode's doc comment.
	universeMode := req.UniverseMode
	if universeMode == "" {
		universeMode = engine.UniverseModeAll
	}
	if universeMode != engine.UniverseModeAll && universeMode != engine.UniverseModeWatchlist && universeMode != engine.UniverseModeCustom {
		c.JSON(http.StatusBadRequest, gin.H{"error": "universe_mode must be \"all\", \"watchlist\", or \"custom\""})
		return
	}

	if err := engine.ValidateTimeframe(req.Timeframe, req.CustomTimeframeDays); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	instrumentType, ok := resolveInstrumentType(c, req.InstrumentType, req.Mode, strategy)
	if !ok {
		return
	}

	symbolsJSON := "[]"
	if universeMode == engine.UniverseModeCustom {
		if !engine.SymbolScoped(strategy.EngineKey) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s trades a fixed set of instruments rather than ranking over a stock pool, so it can't take a custom symbol list", strategy.Name),
			})
			return
		}
		cleaned, ok := cleanInstrumentPool(c, req.Symbols, instrumentType)
		if !ok {
			return
		}
		symbolsJSON = cleaned
	}

	// Strategies whose INPUTS are generated cannot leave paper mode.
	//
	// Magic Formula and Piotroski F-Score rank real NSE securities on
	// fabricated financial statements -- EBIT, book value, and all nine
	// Piotroski signals come from a seeded PRNG (see
	// marketdata/fundamentals.go, whose own header says so in capitals). The
	// ranking arithmetic is real; the numbers it ranks are not. Watching that
	// run in paper is interesting and allocating money to it is indefensible,
	// and nothing previously stopped the latter: with an admin's SEBI flag
	// flipped, these were deployable to real money like any other strategy.
	if strategy.UsesSimulatedData() && req.Mode != "paper" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf(
				"%s can only be deployed in paper mode. It ranks real stocks using simulated fundamental data (generated EBIT, book value and accounting signals), so its picks must not be used to allocate real or simulated capital. It becomes deployable once a real fundamentals feed is connected.",
				strategy.Name),
		})
		return
	}

	if req.Mode == "live" {
		age, everPaper := paperTrackRecordAge(userID.(uuid.UUID), strategyUUID)
		daysDone := int(age.Hours() / 24)
		switch {
		case !everPaper:
			// Deliberately not phrased as a day count -- with shadowModeMinDays
			// at 0 there is no elapsed-time requirement, only "has this ever
			// been deployed in paper at all" (see that const's own doc comment).
			// A "needs at least 0 days" message would be literally true and
			// completely unhelpful.
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s must be deployed in paper mode at least once before it can go %s -- deploy it in paper first", strategy.Name, req.Mode),
			})
			return
		case age < shadowModeMinDays*24*time.Hour:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s has been in paper mode for %d of %d required days -- %d day(s) left before it can go %s",
					strategy.Name, daysDone, shadowModeMinDays, shadowModeMinDays-daysDone, req.Mode),
			})
			return
		}
	}

	// Real money, real broker -- gated well beyond the paper track-record bar
	// above. Three independent checks, each catching a different failure mode:
	// KYC (this is who's actually trading -- same bar as manual_trade.go's
	// real-order path), SEBI registration (this codebase's own explicit
	// choice, confirmed in chat: block real order flow through a strategy
	// nobody has formally registered as an algo with the exchange yet --
	// see models.Strategy.SEBIRegistrationStatus and admin.go's
	// UpdateMinCapital sibling, UpdateSEBIStatus), and a connected broker
	// (there's nowhere for a "live" order to go without one).
	if req.Mode == "live" {
		// Rollout gate, separate from and ahead of the KYC/SEBI/broker checks
		// below: live trading is being verified end-to-end before it's opened
		// beyond the platform operator. Role is read from the JWT claim
		// (middleware.JWTAuth), the same source RequireRole uses, so this
		// can't be spoofed by a stale client-side check. Lift by deleting
		// this block once live mode has been personally verified working.
		role, _ := c.Get("role")
		if role != "admin" {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "live trading is temporarily restricted to platform administrators while it's being verified end-to-end -- paper remains fully available",
			})
			return
		}
		var profile models.Profile
		if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil || profile.KYCStatus != "verified" {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "KYC verification required before deploying a strategy live -- submit your details on the Settings page",
			})
			return
		}
		// SEBI algo-registration is waived while live trading is admin-only:
		// the platform operator is trading their own account end-to-end to
		// verify the live path, not routing a public strategy's order flow.
		// The check re-applies automatically to any non-admin the moment the
		// role gate above is lifted -- the models.SEBIRegistration filing
		// table, its admin endpoints, and admin.go's status logic are all
		// left untouched, only this one enforcement point changes.
		if role != "admin" && strategy.SEBIRegistrationStatus != "registered" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s isn't SEBI algo-registered yet (status: %s) -- an admin must mark it \"registered\" before it can trade live", strategy.Name, strategy.SEBIRegistrationStatus),
			})
			return
		}
		if req.BrokerConnectionID == nil || *req.BrokerConnectionID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "a connected broker is required to deploy live"})
			return
		}
	}

	if req.Capital <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "capital must be greater than zero"})
		return
	}
	if minCap := futuresAwareMinCapital(strategy, instrumentType); req.Capital < minCap {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("%s requires at least Rs.%.0f -- got Rs.%.0f", strategy.Name, minCap, req.Capital),
		})
		return
	}

	// Capital assigned at deploy time isn't a real, separately-funded pot --
	// see loadOrCreatePortfolio in internal/engine/engine.go: it only seeds
	// Portfolio.Cash with this figure when NO portfolio exists yet for this
	// (user, mode) pair. Every later automation of the same mode shares that
	// same portfolio row, so nothing stops "capital" from promising more
	// than the account is actually worth unless it's checked here -- the
	// Risk Engine's exposure/cash-floor checks (internal/risk/exposure.go)
	// only prevent an actual overdraft at trade time, they don't stop a
	// strategy from being deployed with a target the account can never
	// fully fund in the first place. Blocked outright rather than allowed
	// with a warning: a strategy sized against a budget the account doesn't
	// have would just accumulate silent "no meaningful increment" no-ops
	// once every OTHER running strategy's own target is accounted for too.
	var existingPortfolio models.Portfolio
	hasExistingPortfolio := database.DB.Where("user_id = ? AND mode = ?", userID, req.Mode).
		First(&existingPortfolio).Error == nil
	// "live" has no local portfolio row, so hasExistingPortfolio is always
	// false for it -- check it explicitly, since a live deploy's capital
	// still has to fit the connected broker account (see
	// committedCapitalExceedsPortfolio's live branch).
	if req.Mode == "live" || hasExistingPortfolio {
		if exceeds, committed, portfolioValue := committedCapitalExceedsPortfolio(
			c.Request.Context(), userID.(uuid.UUID), req.Mode, req.Capital, nil); exceeds {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf(
					"Deploying %s at Rs.%.0f would commit Rs.%.0f total to running %s strategies, but that account is only worth Rs.%.0f. Lower this strategy's capital, reduce another running strategy's allocation, or %s.",
					strategy.Name, req.Capital, committed, automationModeLabel(req.Mode), portfolioValue, addFundsHint(req.Mode)),
			})
			return
		}
	}

	var brokerConnID *uuid.UUID
	if req.BrokerConnectionID != nil && *req.BrokerConnectionID != "" {
		id, err := uuid.Parse(*req.BrokerConnectionID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid broker_connection_id"})
			return
		}
		// Ownership check: without this, any authenticated user could pass
		// another user's broker_connection_id and have their automation
		// route orders through it -- the id alone carries no proof it's
		// theirs.
		var conn models.BrokerConnection
		if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&conn).Error; err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": "broker connection not found for this account"})
			return
		}
		// "live" mode specifically needs a broker that can place a REAL
		// order -- the frontend's disclosed "simulated" broker connections
		// (Zerodha, Groww, etc., see routes/_authenticated/app/brokers.tsx)
		// are fine to attach to paper automations (which never read real
		// broker state anyway, see CLAUDE.md's ledger ownership rule), but
		// letting one through here would clear the entire live-deploy gate
		// above and then silently ErrNotImplemented on every order the
		// engine ever tried to place through it.
		if req.Mode == "live" {
			b, ok := broker.Get(conn.Broker)
			if !ok || broker.IsStub(b) {
				c.JSON(http.StatusUnprocessableEntity, gin.H{
					"error": fmt.Sprintf("%s isn't a live trading integration yet -- Motilal Oswal and Upstox are the brokers that can place real orders today", conn.Broker),
				})
				return
			}
		}
		brokerConnID = &id
	}

	auto := models.Automation{
		ID:                  uuid.New(),
		UserID:              userID.(uuid.UUID),
		StrategyID:          strategyUUID,
		BrokerConnectionID:  brokerConnID,
		Mode:                req.Mode,
		Capital:             req.Capital,
		Status:              "running",
		RiskConfig:          req.RiskConfig,
		Symbols:             symbolsJSON,
		UniverseMode:        universeMode,
		Timeframe:           req.Timeframe,
		CustomTimeframeDays: req.CustomTimeframeDays,
		InstrumentType:      instrumentType,
	}

	if auto.RiskConfig == "" {
		auto.RiskConfig = "{}"
	}

	if err := database.DB.Create(&auto).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create automation"})
		return
	}

	notify.Create(auto.UserID, "strategy_started", strategy.Name+" deployed",
		automationModeLabel(auto.Mode)+" · engine now evaluating market data.", "")

	c.JSON(http.StatusCreated, auto)
}

// automationModeLabel is the display name for an Automation.Mode value --
// shared by every place that needs to say "Paper"/"Live" in a user-facing
// string.
func automationModeLabel(mode string) string {
	switch mode {
	case "live":
		return "Live"
	default:
		return "Paper"
	}
}

// addFundsHint is the "...or <hint>." tail of the over-commit error message,
// pointed at the right place per mode: a paper book is topped up with the
// Deposit button in-app, while a live book's cash is whatever the connected
// broker reports and has to be funded there.
func addFundsHint(mode string) string {
	if mode == "live" {
		return "add funds to your broker account first"
	}
	return "add funds first"
}

// committedCapitalExceedsPortfolio reports whether committing `capital` to a
// (user, mode) book -- on top of every OTHER running automation's own
// capital target in that same mode -- would push the total above what that
// book is actually worth (cash + open positions, mark-to-market). Used to
// block a deployment or a capital increase outright, not just warn about it
// after the fact -- see the callers' own doc comments for why "capital" was
// previously allowed to promise more than an account could ever fund.
//
// excludeAutomationID lets UpdateCapital re-check an automation against its
// OWN new target without double-counting its current one.
//
// "live" has no local models.Portfolio row (CLAUDE.md: live portfolio state
// is broker-derived, never assumed) -- for that mode the account value comes
// from the connected real broker(s), read fresh via aggregateLivePortfolio,
// the same source GET /api/portfolios/live and manual_trade.go's
// brokerRiskState use. With no readable real broker there's no figure to
// validate against, so the guard stays a no-op rather than blocking on a
// value it couldn't fetch.
func committedCapitalExceedsPortfolio(ctx context.Context, userID uuid.UUID, mode string, capital float64, excludeAutomationID *uuid.UUID) (exceeds bool, committed, portfolioValue float64) {
	if mode == "live" {
		live, err := aggregateLivePortfolio(ctx, userID)
		if err != nil || live.ConnectionsIncluded == 0 {
			return false, capital, 0
		}
		portfolioValue = live.Cash + live.EquityValue
	} else {
		var portfolio models.Portfolio
		if database.DB.Where("user_id = ? AND mode = ?", userID, mode).First(&portfolio).Error != nil {
			// No portfolio yet -- there's nothing to exceed. The first
			// automation ever deployed in a mode seeds Portfolio.Cash with its
			// own capital (loadOrCreatePortfolio), so it can't be "over" a
			// value that doesn't exist until it runs.
			return false, capital, 0
		}
		portfolioValue = portfolio.Cash + portfolio.EquityValue
	}

	q := database.DB.Model(&models.Automation{}).
		Where("user_id = ? AND mode = ? AND status = ?", userID, mode, "running")
	if excludeAutomationID != nil {
		q = q.Where("id <> ?", *excludeAutomationID)
	}
	var otherCommitted float64
	q.Select("COALESCE(SUM(capital), 0)").Scan(&otherCommitted)

	committed = otherCommitted + capital
	return committed > portfolioValue, committed, portfolioValue
}

type UpdateStatusRequest struct {
	Status string `json:"status" binding:"required,oneof=running paused stopped"`
	// ClosePositions liquidates whatever this automation still holds as part
	// of stopping it.
	//
	// Stopping used to change a status string and nothing else, leaving every
	// open position behind with no strategy managing it: no stop-loss, no
	// rebalance-out, no exit of any kind, forever. In live mode that meant
	// real positions abandoned at a real broker. Making the choice explicit
	// (rather than always liquidating) matters because both answers are
	// legitimate -- "stop trading but let me keep the shares" is a real
	// intent -- but it must be a choice, not a silent default.
	ClosePositions bool `json:"close_positions"`
}

func (h *AutomationHandler) UpdateStatus(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	var req UpdateStatusRequest
	if !bindJSON(c, &req) {
		return
	}

	var auto models.Automation
	if err := database.DB.Preload("Strategy").Where("id = ? AND user_id = ?", id, userID).First(&auto).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "automation not found"})
		return
	}

	previous := auto.Status

	// Resuming clears an automatic suspension. The Risk Engine set that
	// status on a drawdown breach (see risk.CheckAndUpdateSuspension); the
	// user acknowledging it is what lifts it.
	updates := map[string]any{"status": req.Status}
	if req.Status == models.AutomationRunning {
		updates["suspended_reason"] = ""
	}
	// This is always a deliberate, user-initiated status change (scoped to
	// the owner above) -- clear the platform-halt marker regardless of
	// which status they're changing to, so it never lingers stale once the
	// user has taken their own action on this automation (see
	// AdminHandler.ResumeAutomations, which only ever touches automations
	// still carrying this marker).
	updates["halted_by_admin_at"] = nil
	if err := database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update status"})
		return
	}
	auto.Status = req.Status

	closed, closeErr := 0, error(nil)
	if req.ClosePositions && req.Status != models.AutomationRunning {
		// The kill switch means "stop everything, including getting out" --
		// same rule StopSellAll enforces (see its own call to
		// CheckKillSwitch) -- and closing THIS automation's positions is
		// exactly the selling that rule exists to block. Only gates the
		// liquidation, not the status change itself: pausing/stopping an
		// automation without touching its positions is not a market action
		// and stays allowed even with the kill switch on.
		rs, riskErr := loadRiskSettingsFor(userID)
		if riskErr != nil {
			closeErr = fmt.Errorf("automation stopped, but positions were left open because risk settings could not be verified: %w", riskErr)
		} else if blocked, reason := risk.CheckKillSwitch(rs); blocked {
			closeErr = fmt.Errorf("automation stopped, but positions were left open: %s", reason)
		} else {
			closed, closeErr = closeAutomationPositions(c, auto)
		}
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAutomationStatus, TargetType: "automation", TargetID: auto.ID.String(),
		Summary: fmt.Sprintf("%s -> %s", previous, req.Status),
		Before:  map[string]any{"status": previous},
		After:   map[string]any{"status": req.Status, "positions_closed": closed},
	})

	resp := gin.H{"automation": auto, "positions_closed": closed}
	if closeErr != nil {
		// The status change succeeded and the liquidation didn't; say so
		// plainly rather than reporting a clean stop that left positions open.
		resp["close_error"] = closeErr.Error()
		c.JSON(http.StatusMultiStatus, resp)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// closeAutomationPositions liquidates everything this automation still holds.
//
// Scoped to the automation's OWN book (risk.HeldLots, reconstructed from its
// own trades) rather than the portfolio's: positions are shared per
// (portfolio, symbol), so liquidating everything in the portfolio would close
// other automations' positions too.
func closeAutomationPositions(c *gin.Context, auto models.Automation) (int, error) {
	lots := risk.HeldLots(auto.ID)
	if len(lots) == 0 {
		return 0, nil
	}

	if auto.Mode == "live" {
		// Real positions at a real broker. Deliberately NOT liquidated from
		// here: an unattended market-sell of a whole book is the single most
		// consequential action this app could take, and doing it as a side
		// effect of a status change -- with no price limit, no confirmation
		// of what it will realize, and no ability to stop it halfway -- is not
		// a defensible default. The user is told exactly what remains open.
		symbols := make([]string, 0, len(lots))
		for symbol := range lots {
			symbols = append(symbols, symbol)
		}
		sort.Strings(symbols)
		notify.Create(auto.UserID, "automation_stopped",
			fmt.Sprintf("%s stopped -- %d live position(s) still open", auto.Strategy.Name, len(symbols)),
			fmt.Sprintf("This automation held %s at your broker. FlowTrade does not auto-liquidate real positions when an automation stops; close them from the Manual Trade page or your broker account if that's what you want.",
				strings.Join(symbols, ", ")), "")
		return 0, fmt.Errorf("this automation held %d live position(s) at your broker (%s) -- FlowTrade won't market-sell real holdings automatically; close them from Manual Trade or your broker account",
			len(symbols), strings.Join(symbols, ", "))
	}

	// Same reasoning as Sell's identical check: executionPrice would still
	// happily return the last stored close outside a real session, so
	// without this a paper liquidation fills at a stale price and books a
	// P&L that never actually happened today. Left open rather than
	// silently sold, same posture as the live-mode block just above.
	if open, reason := risk.IsMarketOpen(time.Now()); !open {
		symbols := make([]string, 0, len(lots))
		for symbol := range lots {
			symbols = append(symbols, symbol)
		}
		sort.Strings(symbols)
		notify.Create(auto.UserID, "automation_stopped",
			fmt.Sprintf("%s stopped -- %d position(s) still open", auto.Strategy.Name, len(symbols)),
			fmt.Sprintf("This automation held %s. %s -- FlowTrade won't sell paper positions outside a real session, since they'd only fill at the last stored close, not a current price. Close them once the market reopens.",
				strings.Join(symbols, ", "), reason), "")
		return 0, fmt.Errorf("%s -- %d position(s) left open (%s); paper fills only happen at a real, current price, not the last stored close",
			reason, len(symbols), strings.Join(symbols, ", "))
	}

	closed := 0
	var firstErr error
	for symbol, lot := range lots {
		price, ok := executionPrice(symbol)
		if !ok {
			if firstErr == nil {
				firstErr = fmt.Errorf("no market price available for %s", symbol)
			}
			continue
		}

		order := models.Order{
			ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: auto.Mode,
			Symbol: symbol, Side: "sell", OrderType: "market", Qty: lot.Qty,
			Status: "filled", Reason: "Position closed when the automation was stopped",
			RiskEval:       "{}",
			IdempotencyKey: fmt.Sprintf("close-on-stop:%s:%s:%d", auto.ID, symbol, time.Now().UnixNano()),
		}
		if err := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order).Error; err != nil {
			if firstErr == nil {
				zap.L().Error("closeAutomationPositions: failed to record closing order",
					zap.String("automation_id", auto.ID.String()), zap.String("symbol", symbol), zap.Error(err))
				firstErr = fmt.Errorf("failed to record a closing order for %s", symbol)
			}
			continue
		}

		_, err := ledger.ApplyFill(ledger.Fill{
			UserID: auto.UserID, Mode: auto.Mode, Symbol: symbol,
			Side: "sell", Qty: lot.Qty, Price: price, PriceOf: storedPriceLookup,
		})
		if err != nil {
			msg := ledgerErrorMessage(err)
			database.DB.Model(&models.Order{}).Where("id = ?", order.ID).
				Updates(map[string]any{"status": "rejected", "reason": msg})
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %s", symbol, msg)
			}
			continue
		}

		// Attributed to THIS automation's own average buy price (the `lot`
		// this loop is already iterating over), not the shared position's
		// blended AvgCost that fill.RealizedPnL would have given -- this
		// used to use that blended figure, which meant an automation
		// stopped-and-closed here got credited/blamed for gains or losses
		// another automation's buys actually produced, exactly the bug
		// Sell's identical fix (and attributedRealizedPnL's own doc
		// comment) already describes for the other two sell paths.
		pnl := (price - lot.AvgBuyPrice) * lot.Qty

		database.DB.Create(&models.Trade{
			ID: uuid.New(), UserID: auto.UserID, OrderID: &order.ID, AutomationID: &auto.ID, Mode: auto.Mode,
			Symbol: symbol, Side: "sell", Qty: lot.Qty, Price: price, IntendedPrice: price,
			PriceSource: engine.PriceSourceStoredBar, PnL: pnl,
			Explanation: `{"source":"automation","reason":"Closed on stop"}`,
		})
		if err := risk.CreditAutomationCapital(auto.ID, pnl); err != nil {
			zap.L().Warn("failed to credit automation capital from realized P&L",
				zap.String("automation_id", auto.ID.String()), zap.Error(err))
		}
		closed++
	}

	if closed > 0 {
		notify.Create(auto.UserID, "automation_stopped",
			fmt.Sprintf("%s stopped -- %d position(s) closed", auto.Strategy.Name, closed),
			"All positions this automation held have been sold at market.", "")
	}
	return closed, firstErr
}

// stopSellAllConfirmPhrase must be sent verbatim in StopSellAllRequest.Confirm
// -- see FlattenAllRequest's identical reasoning (flatten.go) for why this is
// an exact phrase rather than a boolean: this is the single most
// consequential action a user can take on their own account short of an
// admin-triggered live flatten, and it should take a deliberate, readable
// act to fire, not a stale retry or a client bug sending "confirm: true".
const stopSellAllConfirmPhrase = "STOP AND SELL ALL"

type StopSellAllRequest struct {
	Confirm string `json:"confirm" binding:"required"`
}

// stopSellAllResult reports what happened to one automation, returned to the
// caller and folded into the audit entry -- same "as explainable after the
// fact as anything the automated engine does" reasoning flatten.go's own
// per-connection result type documents.
type stopSellAllResult struct {
	AutomationID    string `json:"automation_id"`
	StrategyName    string `json:"strategy_name"`
	Mode            string `json:"mode"`
	PreviousStatus  string `json:"previous_status"`
	PositionsClosed int    `json:"positions_closed"`
	Error           string `json:"error,omitempty"`
}

// StopSellAll stops every one of the caller's own automations and sells
// whatever each one attributably holds, in one action -- the "Stop & Sell
// All" button on the Automations page. Built from the same two primitives a
// single automation's "Stop and close positions" already uses (UpdateStatus
// with close_positions=true -> closeAutomationPositions), just looped across
// every automation this user owns instead of one. Mode policy is therefore
// identical to that existing flow, per automation: a paper automation's
// holding is actually sold at market; a live automation is only ever
// stopped, never auto-liquidated -- see closeAutomationPositions' own doc
// comment for why, and this endpoint's response reports which automations
// that applies to rather than silently skipping them.
//
// Already-stopped automations are left untouched (not re-processed, no
// duplicate notification) -- this button means "stop and sell everything
// still running", not "re-run the close on everything I've ever deployed".
func (h *AutomationHandler) StopSellAll(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	var req StopSellAllRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Confirm != stopSellAllConfirmPhrase {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": fmt.Sprintf("confirmation phrase did not match -- send {\"confirm\": %q} to proceed", stopSellAllConfirmPhrase),
		})
		return
	}
	rs, riskErr := loadRiskSettingsFor(userID)
	if riskErr != nil {
		zap.L().Error("stop sell all: risk settings unavailable; refusing liquidation", zap.String("user_id", userID.String()), zap.Error(riskErr))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Risk settings are temporarily unavailable; no positions were closed"})
		return
	}
	if blocked, reason := risk.CheckKillSwitch(rs); blocked {
		c.JSON(http.StatusForbidden, gin.H{"error": reason})
		return
	}

	var automations []models.Automation
	if err := database.DB.Preload("Strategy").
		Where("user_id = ? AND status <> ?", userID, models.AutomationStopped).
		Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load automations"})
		return
	}
	if len(automations) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"stopped": 0, "positions_closed": 0, "errors": 0, "automations": []stopSellAllResult{},
		})
		return
	}

	results := make([]stopSellAllResult, 0, len(automations))
	totalClosed, totalErrors := 0, 0

	for _, auto := range automations {
		res := stopSellAllResult{
			AutomationID: auto.ID.String(), StrategyName: auto.Strategy.Name,
			Mode: auto.Mode, PreviousStatus: auto.Status,
		}

		// Same "always clear the platform-halt marker on a deliberate
		// user-initiated status change" reasoning as UpdateStatus.
		if err := database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).
			Updates(map[string]any{"status": models.AutomationStopped, "halted_by_admin_at": nil}).Error; err != nil {
			zap.L().Error("StopSellAll: failed to stop automation",
				zap.String("automation_id", auto.ID.String()), zap.Error(err))
			res.Error = "failed to stop this automation"
			totalErrors++
			results = append(results, res)
			continue
		}

		closed, closeErr := closeAutomationPositions(c, auto)
		res.PositionsClosed = closed
		totalClosed += closed
		if closeErr != nil {
			res.Error = closeErr.Error()
			totalErrors++
		}
		results = append(results, res)
	}

	summary := fmt.Sprintf("stop-and-sell-all for user %s: %d automation(s) stopped, %d position(s) sold, %d error(s)",
		userID, len(automations), totalClosed, totalErrors)
	audit.Record(c, audit.Entry{
		Action: audit.ActionAutomationStopSellAll, TargetType: "user", TargetID: userID.String(),
		Summary: summary,
		After: gin.H{
			"automations_stopped": len(automations), "positions_closed": totalClosed,
			"errors": totalErrors, "automations": results,
		},
	})
	notify.Create(userID, "automation_stopped",
		fmt.Sprintf("Stop & Sell All: %d automation(s) stopped, %d position(s) sold", len(automations), totalClosed),
		"Any live positions are left open at your broker -- FlowTrade never auto-liquidates real holdings. Check the details for what remains.", "")

	status := http.StatusOK
	if totalErrors > 0 {
		status = http.StatusMultiStatus
	}
	c.JSON(status, gin.H{
		"stopped": len(automations), "positions_closed": totalClosed,
		"errors": totalErrors, "automations": results,
	})
}

type UpdateCapitalRequest struct {
	Capital float64 `json:"capital" binding:"required,gt=0"`
}

// UpdateCapital changes an automation's allocated capital slice.
//
// There was previously no way to do this at all, which turned any
// capital-exhaustion condition into a dead end: an automation that had
// deployed its allocation could only ever be abandoned and replaced. That is
// a poor answer generally and was an acute one while risk.CheckRiskBudget
// leaked allocation on every losing trade (see its doc comment), since
// automations reached "fully deployed" holding nothing at all.
func (h *AutomationHandler) UpdateCapital(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	var req UpdateCapitalRequest
	if !bindJSON(c, &req) {
		return
	}

	var auto models.Automation
	if err := database.DB.Preload("Strategy").Where("id = ? AND user_id = ?", id, userID).First(&auto).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "automation not found"})
		return
	}

	// Refused outright while suspended, in both directions -- not just the
	// existing "can't lower below deployed" case below.
	//
	// risk.automationDrawdownPct anchors both the running peak and current
	// equity to auto.Capital, so raising it recomputes the SAME historical
	// losses as a percentage of a bigger base -- which can silently drop the
	// measured drawdown back under the auto-suspend threshold with zero
	// friction and no acknowledgment of what triggered the suspension in the
	// first place. Resuming an automation the Risk Engine suspended is
	// already a deliberate act the user has to take (UpdateStatus, which
	// clears suspended_reason) -- capital changes must not be a side-channel
	// that reaches the same outcome without it. Resume first, then adjust
	// capital.
	if auto.Status == models.AutomationSuspended {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "this automation is suspended after breaching its drawdown limit -- resume it from the Automations page first, then change its capital",
		})
		return
	}

	if req.Capital < auto.Strategy.MinCapital {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("%s requires at least Rs.%.0f", auto.Strategy.Name, auto.Strategy.MinCapital),
		})
		return
	}

	// Lowering capital below what's already deployed is refused rather than
	// silently forcing a liquidation: the Risk Engine would then read the
	// automation as over-allocated and it would be unable to do anything but
	// sell, which is not what "reduce the allocation" should mean.
	deployed := risk.DeployedCapital(auto.ID)
	if req.Capital < deployed {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("This automation already has Rs.%.0f deployed in open positions. Lower it to at most that, or close some positions first.", deployed),
		})
		return
	}

	// Same cap Create enforces at deploy time, re-checked here since raising
	// capital is the other way total committed capital across a book's
	// running automations can be pushed past what that book is actually
	// worth -- see committedCapitalExceedsPortfolio's own doc comment. Only
	// relevant when RAISING: a decrease can only ever bring the total down.
	if req.Capital > auto.Capital {
		if exceeds, committed, portfolioValue := committedCapitalExceedsPortfolio(
			c.Request.Context(), userID, auto.Mode, req.Capital, &auto.ID); exceeds {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf(
					"Raising %s to Rs.%.0f would commit Rs.%.0f total to running %s strategies, but that account is only worth Rs.%.0f. Choose a smaller increase, reduce another running strategy's allocation, or %s.",
					auto.Strategy.Name, req.Capital, committed, automationModeLabel(auto.Mode), portfolioValue, addFundsHint(auto.Mode)),
			})
			return
		}
	}

	previous := auto.Capital
	if err := database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).
		Update("capital", req.Capital).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update capital"})
		return
	}
	auto.Capital = req.Capital

	audit.Record(c, audit.Entry{
		Action: audit.ActionAutomationCapital, TargetType: "automation", TargetID: auto.ID.String(),
		Summary: fmt.Sprintf("capital Rs.%.0f -> Rs.%.0f", previous, req.Capital),
		Before:  map[string]any{"capital": previous},
		After:   map[string]any{"capital": req.Capital},
	})

	c.JSON(http.StatusOK, auto)
}

// UpdateAutomationConfigRequest mirrors CreateAutomationRequest field-for-field
// (minus StrategyID, which never changes post-deploy -- swapping the
// underlying strategy is a new deployment, not an edit of this one) because
// UpdateConfig re-runs the exact same validation Create does and expects the
// caller to submit the automation's complete desired state, not a sparse
// patch. A partial-update shape (all pointer fields, apply only what's set)
// was considered and rejected: Go's JSON decoding can't tell an omitted
// broker_connection_id from an explicit null, so a sparse request could never
// unambiguously express "clear the broker" vs. "leave it alone" for that one
// field. The deploy page already builds this same full-state payload once;
// the automations page's edit form does the same, just pre-filled from the
// current row instead of blank.
type UpdateAutomationConfigRequest struct {
	Mode                string   `json:"mode" binding:"required"`
	BrokerConnectionID  *string  `json:"broker_connection_id"`
	Capital             float64  `json:"capital" binding:"required,gt=0"`
	RiskConfig          string   `json:"risk_config"`
	UniverseMode        string   `json:"universe_mode"`
	Symbols             []string `json:"symbols"`
	Timeframe           string   `json:"timeframe"`
	CustomTimeframeDays int      `json:"custom_timeframe_days"`
	// InstrumentType may be sent for completeness but cannot be CHANGED once
	// the automation has traded -- see UpdateConfig. Omitted keeps the
	// automation's existing instrument type.
	InstrumentType string `json:"instrument_type"`
}

// automationHasTraded reports whether an automation has any order or trade
// attributed to it -- used to freeze its instrument type after first activity.
func automationHasTraded(automationID uuid.UUID) bool {
	var n int64
	database.DB.Model(&models.Order{}).Where("automation_id = ?", automationID).Limit(1).Count(&n)
	if n > 0 {
		return true
	}
	database.DB.Model(&models.Trade{}).Where("automation_id = ?", automationID).Limit(1).Count(&n)
	return n > 0
}

// UpdateConfig lets a user change every field they chose at deploy time --
// mode, broker, capital, risk overrides, candidate-pool/symbols, timeframe --
// from the Automations page, not just capital (see UpdateCapital, which
// predates this and stays as its own narrower endpoint). Deliberately shares
// Create's validation logic rather than trusting a previously-valid row to
// still be valid: KYC/SEBI/broker status, an admin restriction, or the
// strategy's own min-capital can all change after deploy time, and an edit
// endpoint that skipped re-checking them would be a back door around every
// gate Create enforces on the way in.
func (h *AutomationHandler) UpdateConfig(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	var req UpdateAutomationConfigRequest
	if !bindJSON(c, &req) {
		return
	}

	var auto models.Automation
	if err := database.DB.Preload("Strategy").Where("id = ? AND user_id = ?", id, userID).First(&auto).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "automation not found"})
		return
	}

	// Same reasoning as UpdateCapital's identical guard: resuming a
	// suspended automation is a deliberate, separate act (UpdateStatus), not
	// a side effect of editing something else about it.
	if auto.Status == models.AutomationSuspended {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "this automation is suspended after breaching its drawdown limit -- resume it from the Automations page first, then edit its configuration",
		})
		return
	}

	if blocked, reason := phoneNotVerified(userID); blocked {
		c.JSON(http.StatusForbidden, gin.H{"error": reason})
		return
	}

	if !validAutomationModes[req.Mode] {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be \"paper\" or \"live\""})
		return
	}

	universeMode := req.UniverseMode
	if universeMode == "" {
		universeMode = engine.UniverseModeAll
	}
	if universeMode != engine.UniverseModeAll && universeMode != engine.UniverseModeWatchlist && universeMode != engine.UniverseModeCustom {
		c.JSON(http.StatusBadRequest, gin.H{"error": "universe_mode must be \"all\", \"watchlist\", or \"custom\""})
		return
	}

	if err := engine.ValidateTimeframe(req.Timeframe, req.CustomTimeframeDays); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Instrument type: keep the automation's existing type unless the request
	// explicitly names a (valid, allowed) one; refuse a CHANGE once it has
	// traded, since orders/positions already carry the old type.
	instrumentType := auto.InstrumentType
	if instrumentType == "" {
		instrumentType = "equity"
	}
	if req.InstrumentType != "" {
		resolved, ok := resolveInstrumentType(c, req.InstrumentType, req.Mode, auto.Strategy)
		if !ok {
			return
		}
		if resolved != instrumentType && automationHasTraded(auto.ID) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": "this automation has already traded, so its instrument type can't be changed"})
			return
		}
		instrumentType = resolved
	} else if instrumentType == "futures" {
		// Re-check the futures gates on every edit even when the field is
		// omitted (mirrors how UsesSimulatedData is re-checked below).
		if _, ok := resolveInstrumentType(c, "futures", req.Mode, auto.Strategy); !ok {
			return
		}
	}

	symbolsJSON := "[]"
	if universeMode == engine.UniverseModeCustom {
		if !engine.SymbolScoped(auto.Strategy.EngineKey) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s trades a fixed set of instruments rather than ranking over a stock pool, so it can't take a custom symbol list", auto.Strategy.Name),
			})
			return
		}
		cleaned, ok := cleanInstrumentPool(c, req.Symbols, instrumentType)
		if !ok {
			return
		}
		symbolsJSON = cleaned
	}

	if auto.Strategy.UsesSimulatedData() && req.Mode != "paper" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf(
				"%s can only run in paper mode. It ranks real stocks using simulated fundamental data, so its picks must not be used to allocate real or simulated capital.",
				auto.Strategy.Name),
		})
		return
	}

	if req.Mode == "live" {
		// Moving TO live is exactly the exposure activeRestriction's
		// deployments_blocked guards against, even though this isn't a brand
		// new row -- an account under review shouldn't be able to route
		// around that by editing an existing paper automation into a live
		// one instead of creating a fresh one.
		if auto.Mode != "live" {
			if blocked, reason := activeRestriction(userID, models.RestrictionDeploymentsBlocked); blocked {
				c.JSON(http.StatusForbidden, gin.H{"error": "New live deployments are currently restricted on this account: " + reason})
				return
			}
		}

		age, everPaper := paperTrackRecordAge(userID, auto.StrategyID)
		daysDone := int(age.Hours() / 24)
		switch {
		case !everPaper:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s must be deployed in paper mode at least once before it can go %s -- deploy it in paper first", auto.Strategy.Name, req.Mode),
			})
			return
		case age < shadowModeMinDays*24*time.Hour:
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s has been in paper mode for %d of %d required days -- %d day(s) left before it can go %s",
					auto.Strategy.Name, daysDone, shadowModeMinDays, shadowModeMinDays-daysDone, req.Mode),
			})
			return
		}

		role, _ := c.Get("role")
		if role != "admin" {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "live trading is temporarily restricted to platform administrators while it's being verified end-to-end -- paper remains fully available",
			})
			return
		}
		var profile models.Profile
		if err := database.DB.Where("id = ?", userID).First(&profile).Error; err != nil || profile.KYCStatus != "verified" {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "KYC verification required before running a strategy live -- submit your details on the Settings page",
			})
			return
		}
		// Waived for admins -- see Create's identical SEBI block for the full
		// reasoning; re-applies to non-admins automatically once the role
		// gate above is lifted.
		if role != "admin" && auto.Strategy.SEBIRegistrationStatus != "registered" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": fmt.Sprintf("%s isn't SEBI algo-registered yet (status: %s) -- an admin must mark it \"registered\" before it can trade live", auto.Strategy.Name, auto.Strategy.SEBIRegistrationStatus),
			})
			return
		}
		if req.BrokerConnectionID == nil || *req.BrokerConnectionID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "a connected broker is required to run live"})
			return
		}
	}

	if minCap := futuresAwareMinCapital(auto.Strategy, instrumentType); req.Capital < minCap {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("%s requires at least Rs.%.0f", auto.Strategy.Name, minCap),
		})
		return
	}
	deployed := risk.DeployedCapital(auto.ID)
	if req.Capital < deployed {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("This automation already has Rs.%.0f deployed in open positions. Lower it to at most that, or close some positions first.", deployed),
		})
		return
	}
	// Checked against the TARGET mode, not the automation's current one --
	// switching paper<->live moves this capital into a different book's
	// commitment total entirely.
	if exceeds, committed, portfolioValue := committedCapitalExceedsPortfolio(
		c.Request.Context(), userID, req.Mode, req.Capital, &auto.ID); exceeds {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf(
				"Setting %s to Rs.%.0f would commit Rs.%.0f total to running %s strategies, but that account is only worth Rs.%.0f. Choose a smaller amount, reduce another running strategy's allocation, or %s.",
				auto.Strategy.Name, req.Capital, committed, automationModeLabel(req.Mode), portfolioValue, addFundsHint(req.Mode)),
		})
		return
	}

	var brokerConnID *uuid.UUID
	if req.BrokerConnectionID != nil && *req.BrokerConnectionID != "" {
		bid, err := uuid.Parse(*req.BrokerConnectionID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid broker_connection_id"})
			return
		}
		var conn models.BrokerConnection
		if err := database.DB.Where("id = ? AND user_id = ?", bid, userID).First(&conn).Error; err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": "broker connection not found for this account"})
			return
		}
		if req.Mode == "live" {
			b, ok := broker.Get(conn.Broker)
			if !ok || broker.IsStub(b) {
				c.JSON(http.StatusUnprocessableEntity, gin.H{
					"error": fmt.Sprintf("%s isn't a live trading integration yet -- Motilal Oswal and Upstox are the brokers that can place real orders today", conn.Broker),
				})
				return
			}
		}
		brokerConnID = &bid
	}

	riskConfig := req.RiskConfig
	if riskConfig == "" {
		riskConfig = "{}"
	}

	before := map[string]any{
		"mode": auto.Mode, "broker_connection_id": auto.BrokerConnectionID, "capital": auto.Capital,
		"risk_config": auto.RiskConfig, "universe_mode": auto.UniverseMode, "symbols": auto.Symbols,
		"timeframe": auto.Timeframe, "custom_timeframe_days": auto.CustomTimeframeDays,
		"instrument_type": auto.InstrumentType,
	}
	updates := map[string]any{
		"mode": req.Mode, "broker_connection_id": brokerConnID, "capital": req.Capital,
		"risk_config": riskConfig, "universe_mode": universeMode, "symbols": symbolsJSON,
		"timeframe": req.Timeframe, "custom_timeframe_days": req.CustomTimeframeDays,
		"instrument_type": instrumentType,
	}
	if err := database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update automation"})
		return
	}
	auto.Mode, auto.BrokerConnectionID, auto.Capital = req.Mode, brokerConnID, req.Capital
	auto.RiskConfig, auto.UniverseMode, auto.Symbols = riskConfig, universeMode, symbolsJSON
	auto.Timeframe, auto.CustomTimeframeDays = req.Timeframe, req.CustomTimeframeDays
	auto.InstrumentType = instrumentType

	audit.Record(c, audit.Entry{
		Action: audit.ActionAutomationConfig, TargetType: "automation", TargetID: auto.ID.String(),
		Summary: fmt.Sprintf("configuration updated for %s", auto.Strategy.Name),
		Before:  before, After: updates,
	})

	c.JSON(http.StatusOK, auto)
}

// Delete removes a stopped automation. Its orders, trades and journal rows
// are append-only financial records and are deliberately NOT deleted -- they
// remain queryable by automation_id (see CLAUDE.md's append-only rule); only
// the automation row itself goes.
func (h *AutomationHandler) Delete(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	var auto models.Automation
	if err := database.DB.Where("id = ? AND user_id = ?", id, userID).First(&auto).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "automation not found"})
		return
	}
	if auto.Status != models.AutomationStopped {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "stop this automation before deleting it, so you can decide what happens to any open positions first",
		})
		return
	}
	if lots := risk.HeldLots(auto.ID); len(lots) > 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("this automation still holds %d open position(s) -- close them first, or they'd be left with nothing tracking them", len(lots)),
		})
		return
	}

	if err := database.DB.Delete(&models.Automation{}, "id = ?", auto.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete automation"})
		return
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAutomationDelete, TargetType: "automation", TargetID: auto.ID.String(),
		Summary: "automation deleted (orders and trades retained)",
		Before:  map[string]any{"mode": auto.Mode, "capital": auto.Capital, "strategy_id": auto.StrategyID},
	})

	c.JSON(http.StatusOK, gin.H{"success": true})
}

// AutomationHeldPosition is one symbol an automation's own trade history
// shows it still holds (see risk.HeldLots), marked to the latest available
// price.
type AutomationHeldPosition struct {
	Symbol        string  `json:"symbol"`
	Qty           float64 `json:"qty"`
	AvgBuyPrice   float64 `json:"avg_buy_price"`
	CurrentPrice  float64 `json:"current_price"`
	UnrealizedPnL float64 `json:"unrealized_pnl"`
}

// AutomationPnL is one automation's performance, computed fresh on every
// request rather than stored anywhere. RealizedPnL sums Trade.PnL for trades
// tagged with this automation's ID -- populated only on a closing sell (see
// TradeHandler.GetStats' doc comment). UnrealizedPnL marks the automation's
// own reconstructed open book (risk.HeldLots -- positions are shared per
// (portfolio, symbol) rather than segregated per automation, so this is the
// only way to attribute an open position back to the strategy that opened
// it) to the latest available price.
type AutomationPnL struct {
	AutomationID    uuid.UUID                `json:"automation_id"`
	RealizedPnL     float64                  `json:"realized_pnl"`
	UnrealizedPnL   float64                  `json:"unrealized_pnl"`
	TotalPnL        float64                  `json:"total_pnl"`
	DeployedCapital float64                  `json:"deployed_capital"`
	Positions       []AutomationHeldPosition `json:"positions"`
}

// GetPnL returns realized + unrealized P&L for every one of the caller's own
// automations (optionally scoped to one ?mode=paper|live), broken
// down to the individual positions behind the unrealized figure. Without
// this, a user could only ever see capital ALLOCATED to a strategy -- not
// whether it's actually making or losing money -- short of manually
// cross-referencing the trade history themselves.
func (h *AutomationHandler) GetPnL(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)

	query := database.DB.Where("user_id = ?", userID)
	if mode := c.Query("mode"); mode != "" {
		query = query.Where("mode = ?", mode)
	}
	var automations []models.Automation
	if err := query.Find(&automations).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch automations"})
		return
	}

	type realizedRow struct {
		AutomationID uuid.UUID
		Sum          float64
	}
	var realizedRows []realizedRow
	database.DB.Model(&models.Trade{}).
		Select("automation_id, SUM(pn_l) AS sum").
		Where("user_id = ? AND automation_id IS NOT NULL", userID).
		Group("automation_id").
		Scan(&realizedRows)
	realizedByAutomation := make(map[uuid.UUID]float64, len(realizedRows))
	for _, r := range realizedRows {
		realizedByAutomation[r.AutomationID] = r.Sum
	}

	// One HeldLots reconstruction per automation (small N -- a user's own
	// deployments), then a single batched quote fetch across every symbol any
	// of them hold, rather than a price lookup per symbol per automation.
	lotsByAutomation := make(map[uuid.UUID]map[string]risk.HeldLot, len(automations))
	symbolSet := map[string]bool{}
	for _, a := range automations {
		lots := risk.HeldLots(a.ID)
		lotsByAutomation[a.ID] = lots
		for symbol := range lots {
			symbolSet[symbol] = true
		}
	}
	symbols := make([]string, 0, len(symbolSet))
	for s := range symbolSet {
		symbols = append(symbols, s)
	}
	// livemarket.Svc only knows real tickers -- an asset-class sleeve's
	// internal Key (e.g. "GILT") isn't one, only its FeedSymbol
	// ("GILT5YBEES") is (see marketdata.ResolveFeedSymbol's doc comment).
	// Quoted by FeedSymbol, then mapped back onto the Key every other field
	// on this response uses, so callers never need to know the difference.
	feedSymbols := make([]string, len(symbols))
	for i, s := range symbols {
		feedSymbols[i] = marketdata.ResolveFeedSymbol(s)
	}
	quotes := map[string]livemarket.Quote{}
	if len(symbols) > 0 {
		if q, err := livemarket.Svc.Quotes(c.Request.Context(), feedSymbols); err == nil {
			for i, s := range symbols {
				quotes[s] = q[feedSymbols[i]]
			}
		}
		// A quote-fetch error is not fatal: positions still render, marked at
		// cost (unrealized 0 for that leg) rather than failing the whole
		// response -- same "unknown, not assumed worthless" stance ledger.go
		// takes when it can't price a symbol.
	}

	out := make([]AutomationPnL, 0, len(automations))
	for _, a := range automations {
		lots := lotsByAutomation[a.ID]
		positions := make([]AutomationHeldPosition, 0, len(lots))
		var unrealized, deployed float64
		for symbol, lot := range lots {
			price := lot.AvgBuyPrice
			// A synthetic quote (no real upstream price available right now)
			// must not silently stand in for a real one here -- this number
			// is presented to the user as this position's real unrealized
			// P&L, not a chart-continuity placeholder. Held at cost instead,
			// same as a missing quote just below.
			if q, ok := quotes[symbol]; ok && q.Price > 0 && q.Source != "synthetic" {
				price = q.Price
			}
			u := (price - lot.AvgBuyPrice) * lot.Qty
			unrealized += u
			deployed += lot.CostBasis()
			positions = append(positions, AutomationHeldPosition{
				Symbol: symbol, Qty: lot.Qty, AvgBuyPrice: lot.AvgBuyPrice,
				CurrentPrice: price, UnrealizedPnL: u,
			})
		}
		sort.Slice(positions, func(i, j int) bool { return positions[i].Symbol < positions[j].Symbol })
		realized := realizedByAutomation[a.ID]
		out = append(out, AutomationPnL{
			AutomationID: a.ID, RealizedPnL: realized, UnrealizedPnL: unrealized,
			TotalPnL: realized + unrealized, DeployedCapital: deployed, Positions: positions,
		})
	}

	c.JSON(http.StatusOK, out)
}

type SellRequest struct {
	Symbol string  `json:"symbol" binding:"required"`
	Qty    float64 `json:"qty" binding:"required,gt=0"`
	// IdempotencyKey: see PlaceManualTradeRequest's doc comment -- same
	// retry-safety reasoning applies to every order-creation path.
	IdempotencyKey *string `json:"idempotency_key"`
}

// Sell lets a user sell some or all of an automation's own attributed
// holding at market, on their own schedule rather than waiting for the
// strategy's next sell signal. Formerly called "Realize" throughout this
// codebase and the UI; renamed because "sell" is what a user actually
// recognizes this as doing -- see git history for the rename if the old name
// is needed for context.
//
// Mechanically this IS an ordinary sell -- it goes through the exact same
// ledger.ApplyFill every other fill in this app uses, since that is the only
// safe way to move Position.Qty/Portfolio.Cash (see internal/ledger's
// package doc comment). What makes it attributable to one specific
// automation rather than an ordinary manual sell is that the resulting
// Trade is tagged with THIS automation's ID and its PnL is computed against
// the automation's own average buy price (risk.HeldLots), not the shared
// position's blended AvgCost -- mirroring engine.attributedRealizedPnL.
//
// The cash itself still lands in the one undivided Portfolio.Cash pool for
// this (user, mode) -- there is no separate per-automation cash account, and
// there never needs to be one for this to work correctly in live mode too
// (where cash is the broker's own real, undivided balance). What DOES move
// per-automation is Automation.Capital, this automation's own allocation:
// risk.CreditAutomationCapital adds this sell's attributed PnL to it, so a
// profitable sell grows the automation's own allocation and a loss shrinks
// it -- the number this automation is actually managing against, as
// distinct from risk.DeployedCapital (the cost basis of what it still
// holds, which this does NOT touch -- see CreditAutomationCapital's doc
// comment for why conflating those two was a real, previously-fixed bug).
//
// Scoped to the automation's own reconstructed holding (risk.HeldLots), not
// the shared position: a request can never sell more than THIS automation
// is attributed to hold, even if the same symbol is also held by another of
// the user's automations. ledger.ApplyFill's own insufficient-position check
// is the backstop if that attribution has ever drifted from the real shared
// position (e.g. an earlier unattributed manual sell of the same symbol).
func (h *AutomationHandler) Sell(c *gin.Context) {
	userIDVal, _ := c.Get("user_id")
	userID := userIDVal.(uuid.UUID)
	id := c.Param("id")

	var auto models.Automation
	if err := database.DB.Preload("Strategy").Where("id = ? AND user_id = ?", id, userID).First(&auto).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "automation not found"})
		return
	}
	if auto.Mode == "live" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Manual selling isn't available for live automations -- real positions are only ever closed at your broker, never simulated locally.",
		})
		return
	}

	var req SellRequest
	if !bindJSON(c, &req) {
		return
	}
	// Whole shares (equity) / whole lots (futures). marketdata.LotSizeFor is 1
	// for cash equity, so this is unchanged for every existing automation.
	sellLot := marketdata.LotSizeFor(req.Symbol)
	if req.Qty != risk.RoundToLot(req.Qty, sellLot) {
		msg := fmt.Sprintf("Quantity must be a whole number of shares -- NSE cash equity cannot trade %.4f units", req.Qty)
		if sellLot > 1 {
			msg = fmt.Sprintf("Quantity must be a whole multiple of the %.0f-unit lot size (you asked for %.4f)", sellLot, req.Qty)
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return
	}

	rs, riskErr := loadRiskSettingsFor(userID)
	if riskErr != nil {
		zap.L().Error("automation sell: risk settings unavailable; rejecting order", zap.String("user_id", userID.String()), zap.Error(riskErr))
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Risk settings are temporarily unavailable; the order was not submitted"})
		return
	}
	if blocked, reason := risk.CheckKillSwitch(rs); blocked {
		// Recorded even though nothing else about this request is validated
		// yet -- CLAUDE.md's explainability rule ("every rejected order...
		// should have a queryable reason attached") makes no exception for a
		// rejection this early. Without this, a kill-switch-blocked sell left
		// no trace anywhere queryable, unlike every other rejection path on
		// this handler.
		audit.Record(c, audit.Entry{
			Action: audit.ActionAutomationSell, TargetType: "automation", TargetID: auto.ID.String(),
			Summary: fmt.Sprintf("sell blocked: %s", reason),
			After:   map[string]any{"symbol": req.Symbol, "qty": req.Qty, "blocked_by": "kill_switch"},
		})
		c.JSON(http.StatusForbidden, gin.H{"error": reason})
		return
	}

	// A paper fill has no exchange behind it to price it honestly outside a
	// real session -- executionPrice would still happily return the last
	// stored close, so without this check a "sell" placed while the market
	// is shut fills at a stale price and can book a P&L that never actually
	// happened today. Real positions don't have this problem (a broker only
	// ever fills during a real session); this only needs to guard paper,
	// which is the only mode Sell ever reaches (see the "live" rejection
	// above).
	if open, reason := risk.IsMarketOpen(time.Now()); !open {
		audit.Record(c, audit.Entry{
			Action: audit.ActionAutomationSell, TargetType: "automation", TargetID: auto.ID.String(),
			Summary: fmt.Sprintf("sell blocked: %s", reason),
			After:   map[string]any{"symbol": req.Symbol, "qty": req.Qty, "blocked_by": "market_closed"},
		})
		c.JSON(http.StatusForbidden, gin.H{
			"error": reason + " -- paper fills only happen at a real, current price, not the last stored close.",
		})
		return
	}

	lot, held := risk.HeldLots(auto.ID)[req.Symbol]
	if !held || lot.Qty <= 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": fmt.Sprintf("This automation doesn't currently hold %s", req.Symbol)})
		return
	}
	if req.Qty > lot.Qty+1e-9 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf("Only %.4f share(s) of %s are attributed to this automation", lot.Qty, req.Symbol),
		})
		return
	}

	marketPrice, hasPrice := executionPrice(req.Symbol)
	if !hasPrice {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "No real market data for this symbol yet -- FlowTrade will not fill an order at a simulated price. Try again once the feed has caught up.",
		})
		return
	}

	idemKey := resolveIdempotencyKey(userID, req.IdempotencyKey)

	order := models.Order{
		ID: uuid.New(), UserID: userID, AutomationID: &auto.ID, Mode: auto.Mode,
		Symbol: req.Symbol, Side: "sell", OrderType: "market", Qty: req.Qty,
		Status: "filled", Purpose: "manual_sell",
		Reason:         "User manually sold from this automation's holding",
		RiskEval:       "{}",
		IdempotencyKey: idemKey,
	}
	createResult := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
	if createResult.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create order"})
		return
	}
	if createResult.RowsAffected == 0 {
		existing, found := findOrderByIdemKey(userID, idemKey)
		if !found {
			c.JSON(http.StatusConflict, gin.H{"error": "this order could not be recorded; nothing was sold"})
			return
		}
		var existingTrade models.Trade
		database.DB.Where("order_id = ?", existing.ID).First(&existingTrade)
		c.JSON(http.StatusOK, gin.H{"order": existing, "trade": existingTrade, "duplicate": true})
		return
	}

	fill, err := ledger.ApplyFill(ledger.Fill{
		UserID: userID, Mode: auto.Mode, Symbol: req.Symbol,
		Side: "sell", Qty: req.Qty, Price: marketPrice, PriceOf: storedPriceLookup,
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

	// Attributed to THIS automation's own average buy price, not the shared
	// position's blended AvgCost -- see this function's doc comment.
	pnl := (marketPrice - lot.AvgBuyPrice) * req.Qty

	trade := models.Trade{
		ID: uuid.New(), UserID: userID, OrderID: &order.ID, AutomationID: &auto.ID, Mode: auto.Mode,
		Symbol: req.Symbol, Side: "sell", Qty: req.Qty,
		Price: marketPrice, IntendedPrice: marketPrice, PriceSource: engine.PriceSourceStoredBar,
		PnL:         pnl,
		Explanation: `{"source":"manual_sell","reason":"User manually sold from this automation's holding"}`,
	}
	// The fill already happened (ledger.ApplyFill above committed it) --
	// there's nothing left to reject, but a failed insert here silently
	// orphans this fill from the audit trail and from risk.HeldLots'
	// reconstruction of this automation's own holdings. Logged loudly rather
	// than swallowed so a real DB error here is at least visible.
	if err := database.DB.Create(&trade).Error; err != nil {
		zap.L().Error("failed to record Trade after a manual sell fill -- fill is real, this row is missing",
			zap.String("order_id", order.ID.String()), zap.String("automation_id", auto.ID.String()), zap.Error(err))
	}

	if err := risk.CreditAutomationCapital(auto.ID, pnl); err != nil {
		zap.L().Warn("failed to credit automation capital from realized P&L",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
	}

	audit.Record(c, audit.Entry{
		Action: audit.ActionAutomationSell, TargetType: "automation", TargetID: auto.ID.String(),
		Summary: fmt.Sprintf("sold %.0f %s @ Rs.%.2f (Rs.%.2f)", req.Qty, req.Symbol, marketPrice, pnl),
		After:   map[string]any{"symbol": req.Symbol, "qty": req.Qty, "price": marketPrice, "realized_pnl": pnl},
	})
	notify.Create(userID, "trade_executed",
		fmt.Sprintf("Sold %.0f %s @ Rs.%.2f", req.Qty, req.Symbol, marketPrice),
		// sellPnlPhrase's own "a loss of"/"a profit of" already carries the
		// sign -- pnl itself must be its magnitude here, or a loss reads as
		// the double negative "a loss of Rs.-500.00". Found 2026-09-21.
		fmt.Sprintf("%s -- %s Rs.%.2f", auto.Strategy.Name, sellPnlPhrase(pnl), math.Abs(pnl)), "")

	c.JSON(http.StatusCreated, gin.H{
		"order": order, "trade": trade, "portfolio": fill.Portfolio, "realized_pnl": pnl,
	})
}

// sellPnlPhrase reads naturally on either side of zero in a notification
// body ("... a Rs.500 profit" vs "... a Rs.500 loss") -- the raw signed
// number alone reads oddly next to prose ("profit Rs.-500.00").
func sellPnlPhrase(pnl float64) string {
	if pnl < 0 {
		return "a loss of"
	}
	return "a profit of"
}
