package handlers

import (
	"encoding/json"
	"errors"
	"flowtrade/internal/backtest"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/models"
	"math"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type BacktestHandler struct{}

// defaultWalkForwardWindows splits the available history into this many
// equal walk-forward slices alongside the full-period aggregate -- see
// backtest.Config.Windows. 3 is a compromise: with ~14 months of real
// history (see backtest package doc comment), more windows would leave too
// few trading days each to mean anything.
const defaultWalkForwardWindows = 3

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

	result, err := backtest.Run(backtest.Config{
		EngineKey:          strategy.EngineKey,
		Capital:            strategy.MinCapital,
		StrategyConfigJSON: strategy.Config,
		Windows:            defaultWalkForwardWindows,
		Universe:           universe,
	})
	if err != nil {
		run := models.BacktestRun{
			ID: uuid.New(), StrategyID: strategy.ID, RequestedByUserID: userID.(uuid.UUID),
			Status: "failed", ErrorMessage: err.Error(), Assumptions: "[]",
		}
		database.DB.Create(&run)

		status := http.StatusInternalServerError
		// Both of these mean "we can't answer this", not "we broke" -- the
		// first because the data isn't deep enough yet, the second because
		// this harness is structurally unable to price a session-timed
		// strategy (see backtest.ErrNotBacktestable). Neither is a server
		// fault, and both carry a message written to be read by the user.
		if errors.Is(err, backtest.ErrNoUsableHistory) || errors.Is(err, backtest.ErrNotBacktestable) {
			status = http.StatusUnprocessableEntity
		}
		c.JSON(status, gin.H{"error": err.Error(), "run": run})
		return
	}

	assumptionsJSON, _ := json.Marshal(result.Assumptions)
	run := models.BacktestRun{
		ID: uuid.New(), StrategyID: strategy.ID, RequestedByUserID: userID.(uuid.UUID),
		Status: "completed", BarsAvailable: result.BarsAvailable,
		StartDate: result.Aggregate.Start, EndDate: result.Aggregate.End,
		CAGRPct: result.Aggregate.CAGRPct, Sharpe: result.Aggregate.Sharpe,
		MaxDrawdownPct: result.Aggregate.MaxDrawdownPct, WinRatePct: result.Aggregate.WinRatePct,
		TotalTrades: result.Aggregate.TotalTrades, AvgHoldDays: result.Aggregate.AvgHoldDays,
		Assumptions: string(assumptionsJSON),
	}

	if err := database.DB.Create(&run).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save backtest run"})
		return
	}

	windows := make([]models.BacktestWindowResult, 0, len(result.Windows))
	for i, w := range result.Windows {
		row := models.BacktestWindowResult{
			ID: uuid.New(), BacktestRunID: run.ID, WindowIndex: i,
			WindowStart: w.Start, WindowEnd: w.End,
			CAGRPct: w.CAGRPct, Sharpe: w.Sharpe, MaxDrawdownPct: w.MaxDrawdownPct,
			WinRatePct: w.WinRatePct, TotalTrades: w.TotalTrades, AvgHoldDays: w.AvgHoldDays,
		}
		database.DB.Create(&row)
		windows = append(windows, row)
	}

	// Strategy.Stats is the PUBLIC marketplace card every user sees, so it is
	// only written by a CANONICAL run -- one over the full default universe.
	//
	// This handler runs the backtest over the caller's own resolved universe,
	// which is their watchlist when they have one. Writing that result to the
	// shared strategy row meant any user could redefine the headline
	// CAGR/Sharpe/max-drawdown every other user saw, simply by narrowing their
	// watchlist to three stocks and clicking "Run backtest" -- cross-tenant
	// data contamination on the numbers people use to choose what to deploy,
	// and trivially abusable. A user's own narrowed run is still saved and
	// still shown to them, via BacktestRun history on the strategy detail
	// page; it just no longer speaks for everyone.
	if universeSource == engine.UniverseDefault {
		statsPatch := map[string]interface{}{
			"backtest_status": "completed",
			"cagr":            round2(result.Aggregate.CAGRPct),
			"sharpe":          round2(result.Aggregate.Sharpe),
			"max_dd":          round2(result.Aggregate.MaxDrawdownPct),
			"win_rate":        round2(result.Aggregate.WinRatePct),
			"avg_hold_days":   round2(result.Aggregate.AvgHoldDays),
			"backtest_run_id": run.ID.String(),
			"universe_size":   len(universe),
		}
		statsJSON, _ := json.Marshal(statsPatch)
		database.DB.Model(&strategy).Update("stats", string(statsJSON))
	}

	c.JSON(http.StatusCreated, gin.H{
		"run": run, "windows": windows,
		"universe_source":     universeSource,
		"universe_size":       len(universe),
		"updated_marketplace": universeSource == engine.UniverseDefault,
	})
}

func round2(f float64) float64 {
	return math.Round(f*100) / 100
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
