package handlers

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"ruleforge/internal/backtest"
	"ruleforge/internal/database"
	"ruleforge/internal/engine"
	"ruleforge/internal/models"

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

// Run triggers a backtest for a strategy and returns immediately with the
// completed result -- synchronous rather than a background job, since
// replaying ~300 daily bars through a strategy function takes well under a
// second (no ML, no network calls once the bars are loaded). Available to
// any authenticated user, not admin-gated: deciding which of the 10
// strategies to actually deploy is exactly what this answers, for anyone
// about to make that choice.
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
	// see engine.ResolveUniverse.
	universe, _ := engine.ResolveUniverse(userID.(uuid.UUID))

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
		if errors.Is(err, backtest.ErrNoUsableHistory) {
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

	// Update Strategy.Stats -- the marketplace UI already reads
	// stats.cagr/sharpe/max_dd/win_rate/avg_hold_days and treats their
	// absence as "not backtested yet" (see marketplace.tsx, marketplace/$id.tsx).
	// pct() on the frontend expects whole percents (18.4, not 0.184).
	statsPatch := map[string]interface{}{
		"backtest_status": "completed",
		"cagr":            round2(result.Aggregate.CAGRPct),
		"sharpe":          round2(result.Aggregate.Sharpe),
		"max_dd":          round2(result.Aggregate.MaxDrawdownPct),
		"win_rate":        round2(result.Aggregate.WinRatePct),
		"avg_hold_days":   round2(result.Aggregate.AvgHoldDays),
		"backtest_run_id": run.ID.String(),
	}
	statsJSON, _ := json.Marshal(statsPatch)
	database.DB.Model(&strategy).Update("stats", string(statsJSON))

	c.JSON(http.StatusCreated, gin.H{"run": run, "windows": windows})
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
