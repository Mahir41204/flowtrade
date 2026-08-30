package handlers

import (
	"errors"
	"flowtrade/internal/backtest"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

type BacktestHandler struct{}

// Run triggers a backtest for a strategy and returns the completed result.
//
// Synchronous, but no longer cheap: this comment used to claim "~300 daily
// bars... well under a second", which stopped being true when DeepBackfill
// raised the per-symbol cap from 400 bars to 10,000 (decades of history for
// an old listing). A full run is now a strategy function evaluated once per
// trading day per window across the whole universe -- seconds of CPU, not
// milliseconds. It stays synchronous because the result is only useful
// immediately, and is instead bounded two ways: the route carries its own
// rate limit (see routes.go) and the replay is capped (see
// backtest.maxReplayDays).
//
// Available to any authenticated user, not admin-gated: deciding which
// strategy to deploy is exactly what this answers, for anyone about to make
// that choice.
func (h *BacktestHandler) Run(c *gin.Context) {
	userID, _ := c.Get("user_id")
	strategyID := c.Param("id")

	strategyUUID, err := uuid.Parse(strategyID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	var strategy models.Strategy
	if err := database.DB.First(&strategy, "id = ?", strategyUUID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	if !strategyVisibleTo(strategy, userID.(uuid.UUID)) {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	// Same candidate pool a deployment for this user would get, so the
	// backtest measures the strategy they're actually about to run rather
	// than the same rules over a different (usually much wider) universe --
	// see engine.ResolveUniverse. universeSource decides whether this run is
	// canonical enough to update the shared marketplace stats, below.
	// No automation exists yet at backtest time (this runs before deploy), so
	// there's no per-automation universe mode/Symbols to apply here -- always
	// the user's watchlist/default rule, same as before UniverseMode existed.
	universe, universeSource := engine.ResolveUniverse(userID.(uuid.UUID), engine.UniverseModeWatchlist, nil)

	// Strategy.Stats is the PUBLIC marketplace card every user sees. In
	// addition to the scheduled canonical sweep (backtest.Scheduler), a
	// user's OWN run updates it too, but only when their resolved universe
	// happens to equal the full default (an empty/unresolvable watchlist) --
	// never a narrowed one. Writing a narrowed run there would let any user
	// redefine the headline CAGR/Sharpe/max-drawdown every other user sees
	// simply by narrowing their watchlist to three stocks and clicking "Run
	// backtest" -- cross-tenant data contamination on the numbers people use
	// to choose what to deploy, and trivially abusable. A narrowed run is
	// still saved and still shown to the user who ran it, via BacktestRun
	// history on the strategy detail page; it just never speaks for everyone.
	updateMarketplace := universeSource == engine.UniverseDefault

	run, windows, err := backtest.RunAndPersist(strategy, userID.(uuid.UUID), "user", universe, updateMarketplace, "equity")
	if err != nil {
		status := http.StatusInternalServerError
		// Both of these mean "we can't answer this", not "we broke" -- the
		// first because the data isn't deep enough yet, the second because
		// this harness is structurally unable to price a session-timed
		// strategy (see backtest.ErrNotBacktestable). Neither is a server
		// fault, and both carry a message written to be read by the user --
		// anything else reaching this point (e.g. a DB write failing inside
		// RunAndPersist) is a real internal error and must not be echoed
		// the same way.
		msg := "Unable to run this backtest right now. Please try again, or contact support if this continues."
		if errors.Is(err, backtest.ErrNoUsableHistory) || errors.Is(err, backtest.ErrNotBacktestable) {
			status = http.StatusUnprocessableEntity
			msg = err.Error()
		} else {
			zap.L().Error("backtest: unexpected error reaching the API boundary", zap.Error(err))
		}
		c.JSON(status, gin.H{"error": msg, "run": run})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"run": run, "windows": windows,
		"universe_source":     universeSource,
		"universe_size":       len(universe),
		"updated_marketplace": updateMarketplace,
	})
}

// RunFutures backtests a strategy over the continuous single-stock-futures
// universe (marketdata.FUTSymbols), sized in whole exchange lots against full
// contract value. Admin-only (platform_admin scope on the route) -- futures is
// pre-launch and its numbers must never touch the public marketplace card, so
// this always persists with updateMarketplace=false (RunAndPersist forces it
// for a "futures" instrument regardless).
func (h *BacktestHandler) RunFutures(c *gin.Context) {
	userID, _ := c.Get("user_id")
	strategyUUID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	var strategy models.Strategy
	if err := database.DB.First(&strategy, "id = ?", strategyUUID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	if !strategy.FuturesCapable() {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": strategy.Name + " is not enabled for single-stock futures. Turn on \"futures capable\" for it first."})
		return
	}
	if !engine.SymbolScoped(strategy.EngineKey) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": strategy.Name + " does not rank over a stock pool, so it has no meaning on single-stock futures."})
		return
	}

	run, windows, err := backtest.RunAndPersist(strategy, userID.(uuid.UUID), "admin-futures", marketdata.FUTSymbols, false, "futures")
	if err != nil {
		status := http.StatusInternalServerError
		msg := "Unable to run this futures backtest right now."
		if errors.Is(err, backtest.ErrNoUsableHistory) || errors.Is(err, backtest.ErrNotBacktestable) {
			status = http.StatusUnprocessableEntity
			msg = err.Error()
			if errors.Is(err, backtest.ErrNoUsableHistory) {
				msg = "No continuous futures history is stored yet -- run `cmd/futsync -full` first."
			}
		} else {
			zap.L().Error("futures backtest: unexpected error at the API boundary", zap.Error(err))
		}
		c.JSON(status, gin.H{"error": msg, "run": run})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"run": run, "windows": windows,
		"instrument":    "futures",
		"universe_size": len(marketdata.FUTSymbols),
	})
}

// History returns this strategy's past backtest runs, newest first, each
// with its walk-forward window breakdown nested in.
func (h *BacktestHandler) History(c *gin.Context) {
	userID, _ := c.Get("user_id")
	strategyID := c.Param("id")

	var strategy models.Strategy
	if err := database.DB.First(&strategy, "id = ?", strategyID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}
	if !strategyVisibleTo(strategy, userID.(uuid.UUID)) {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	var runs []models.BacktestRun
	if err := database.DB.Where("strategy_id = ?", strategyID).
		Order("created_at desc").Limit(20).Find(&runs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch backtest history"})
		return
	}

	type runWithWindows struct {
		models.BacktestRun
		Windows []models.BacktestWindowResult `json:"windows"`
	}
	out := make([]runWithWindows, 0, len(runs))
	for _, r := range runs {
		var windows []models.BacktestWindowResult
		database.DB.Where("backtest_run_id = ?", r.ID).Order("window_index asc").Find(&windows)
		out = append(out, runWithWindows{BacktestRun: r, Windows: windows})
	}

	c.JSON(http.StatusOK, out)
}

// ExampleTrades returns one strategy's admin-only explainer
// (engine.StrategyExplainers) plus its two hand-picked example trades --
// the most recent winning close and the most recent losing close,
// pre-computed and stored on models.StrategyExampleTrade by the canonical
// backtest sweep (see backtest.updateExampleTrades). Together, this is the
// data behind the admin Strategy Guide's "explain this strategy with real
// numbers and an example chart" view.
//
// Deliberately does NOT run a backtest itself -- the explainer is a
// constant-time map lookup and the examples are a two-row indexed query, so
// this is fast regardless of how expensive the underlying full-universe
// backtest is. That backtest already runs once a day for every public
// strategy (backtest.Scheduler) and on demand (POST
// /api/admin/backtests/recompute -> backtest.TriggerNow) -- this endpoint
// only ever reads what that produced, never triggers it, so opening a
// strategy in the guide can't pile up redundant full-universe runs the way
// an inline "compute on view" version of this endpoint used to.
//
// Admin-only (see routes.go's anyAdminScope on this route): unlike Run
// above, this exposes trade-level history and, for the MA-stack family, the
// exact parameters the platform owner asked to keep out of anything
// customer-facing (see engine.StrategyExplainers' own doc comment on why
// that's safe here specifically).
func (h *BacktestHandler) ExampleTrades(c *gin.Context) {
	strategyID := c.Param("id")
	strategyUUID, err := uuid.Parse(strategyID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy ID"})
		return
	}

	var strategy models.Strategy
	if err := database.DB.First(&strategy, "id = ?", strategyUUID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "strategy not found"})
		return
	}

	explainer, _ := engine.GetStrategyExplainer(strategy.EngineKey)

	var examples []models.StrategyExampleTrade
	database.DB.Where("strategy_id = ?", strategy.ID).Find(&examples)
	var win, loss *models.StrategyExampleTrade
	for i := range examples {
		switch examples[i].Kind {
		case "win":
			win = &examples[i]
		case "loss":
			loss = &examples[i]
		}
	}

	// Distinguishes "never swept yet" from "structurally can't be
	// backtested" (the three session-timed strategies, see
	// models.BacktestUnsupportedReason) -- the frontend shows a different
	// message for each: one is "an admin needs to run the sweep", the other
	// is "this will never have a backtest-derived example, here's why".
	unavailableReason := ""
	if win == nil && loss == nil {
		if why, refuse := models.BacktestUnsupportedReason(strategy.EngineKey); refuse {
			unavailableReason = why
		} else {
			unavailableReason = "No example trades computed yet for this strategy. Run the backtest sweep (System tab, or POST /api/admin/backtests/recompute) to generate one."
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"engine_key":                strategy.EngineKey,
		"explainer":                 explainer,
		"winning_trade":             win,
		"losing_trade":              loss,
		"capital":                   strategy.MinCapital,
		"trades_unavailable_reason": unavailableReason,
	})
}
