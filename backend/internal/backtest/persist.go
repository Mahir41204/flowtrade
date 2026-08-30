package backtest

import (
	"encoding/json"
	"flowtrade/internal/config"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"math"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

// DefaultWalkForwardWindows splits the available history into this many
// equal walk-forward slices alongside the full-period aggregate -- see
// Config.Windows. 3 is a compromise: with ~14 months of real history (see
// this package's doc comment), more windows would leave too few trading
// days each to mean anything. Shared by every RunAndPersist caller
// (handlers.BacktestHandler.Run and Scheduler.sweep) so they can never size
// windows differently from each other.
const DefaultWalkForwardWindows = 3

// RunAndPersist executes a backtest for one strategy and records the
// outcome (or failure) as a new BacktestRun + BacktestWindowResult rows --
// the single write path both the user-facing endpoint
// (handlers.BacktestHandler.Run) and the scheduled canonical sweep
// (Scheduler.sweep) go through, so the two can never drift apart in what
// they persist.
//
// updateMarketplace controls whether this run also overwrites
// strategy.Stats -- the public marketplace card every user sees. This must
// only ever be true for a run over the full canonical universe: see
// handlers.BacktestHandler.Run's own doc comment on why a user's narrowed
// watchlist run must never speak for everyone. requestedBy is uuid.Nil for
// a non-user-triggered run (scheduled or admin-initiated) -- see
// models.BacktestRun.TriggeredBy's own doc comment for why that's a valid,
// NOT NULL value rather than requiring a schema change.
//
// universe empty/nil resolves to the full tracked universe (marketdata.NSESymbols),
// same default Config.Universe itself applies -- resolved here rather than
// left to that default so the universe_size written onto strategy.Stats
// reflects what was actually used, not zero.
func RunAndPersist(strategy models.Strategy, requestedBy uuid.UUID, triggeredBy string, universe []marketdata.Symbol, updateMarketplace bool, instrument string) (models.BacktestRun, []models.BacktestWindowResult, error) {
	if instrument == "" {
		instrument = "equity"
	}
	futures := instrument == "futures"
	if len(universe) == 0 {
		if futures {
			universe = marketdata.FUTSymbols
		} else {
			universe = marketdata.NSESymbols
		}
	}
	// A futures run is admin-triggered only and must NEVER speak for the
	// public marketplace card / Strategy Guide examples.
	if futures {
		updateMarketplace = false
	}

	result, err := Run(Config{
		EngineKey:          strategy.EngineKey,
		Capital:            strategy.MinCapital,
		StrategyConfigJSON: strategy.Config,
		Windows:            DefaultWalkForwardWindows,
		Universe:           universe,
		Instrument:         instrument,
		RollOffsetDays:     config.AppConfig.FuturesRollOffsetDays,
	})
	if err != nil {
		run := models.BacktestRun{
			ID: uuid.New(), StrategyID: strategy.ID, RequestedByUserID: requestedBy,
			TriggeredBy: triggeredBy, Status: "failed", ErrorMessage: err.Error(), Assumptions: "[]",
			Instrument: instrument,
		}
		database.DB.Create(&run)
		return run, nil, err
	}

	assumptionsJSON, _ := json.Marshal(result.Assumptions)
	run := models.BacktestRun{
		ID: uuid.New(), StrategyID: strategy.ID, RequestedByUserID: requestedBy,
		TriggeredBy: triggeredBy, Status: "completed", BarsAvailable: result.BarsAvailable,
		StartDate: result.Aggregate.Start, EndDate: result.Aggregate.End,
		CAGRPct: result.Aggregate.CAGRPct, Sharpe: result.Aggregate.Sharpe,
		MaxDrawdownPct: result.Aggregate.MaxDrawdownPct, WinRatePct: result.Aggregate.WinRatePct,
		TotalTrades: result.Aggregate.TotalTrades, AvgHoldDays: result.Aggregate.AvgHoldDays,
		Assumptions: string(assumptionsJSON),
		Instrument:  instrument,
	}
	if err := database.DB.Create(&run).Error; err != nil {
		return run, nil, err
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

	if updateMarketplace {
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
		database.DB.Model(&models.Strategy{}).Where("id = ?", strategy.ID).Update("stats", string(statsJSON))

		// Same gate as the marketplace stats above -- only a canonical
		// (full-universe) run gets to speak for what "a real trade from this
		// strategy" looks like on the admin Strategy Guide. A user's own
		// narrowed-watchlist run must never overwrite that with an
		// unrepresentative example, for the identical reason it never
		// overwrites Strategy.Stats.
		updateExampleTrades(strategy.ID, result.Aggregate.Trades)
	}

	return run, windows, nil
}

func round2(f float64) float64 {
	return math.Round(f*100) / 100
}

// updateExampleTrades finds the most recent winning close and the most
// recent losing close in a canonical sweep's own trade list, and upserts
// them as this strategy's admin Strategy Guide examples -- see
// models.StrategyExampleTrade's own doc comment. "Most recent" rather than
// "largest" or "longest-held": the point is showing what this strategy
// looks like trading NOW, not cherry-picking its best/worst historical
// moment. Either or both can end up nil (a very young strategy with no
// closed losing trade yet, say) -- upsertOne no-ops on nil rather than
// writing a zero-value row.
func updateExampleTrades(strategyID uuid.UUID, trades []Trade) {
	var win, loss *Trade
	for i := range trades {
		t := &trades[i]
		if t.Side != "sell" {
			continue
		}
		if t.PnL > 0 && (win == nil || t.Date.After(win.Date)) {
			win = t
		}
		if t.PnL < 0 && (loss == nil || t.Date.After(loss.Date)) {
			loss = t
		}
	}

	upsertOne := func(kind string, t *Trade) {
		if t == nil {
			return
		}
		pnlPct := 0.0
		if t.EntryPrice > 0 {
			pnlPct = (t.Price - t.EntryPrice) / t.EntryPrice * 100
		}
		row := models.StrategyExampleTrade{
			ID: uuid.New(), StrategyID: strategyID, Kind: kind, Symbol: t.Symbol,
			EntryDate: t.EntryDate, EntryPrice: t.EntryPrice,
			ExitDate: t.Date, ExitPrice: t.Price,
			Qty: t.Qty, PnL: t.PnL, PnLPct: pnlPct, HoldDays: t.HoldDays,
			ComputedAt: time.Now(),
		}
		err := database.DB.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "strategy_id"}, {Name: "kind"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"symbol", "entry_date", "entry_price", "exit_date", "exit_price",
				"qty", "pn_l", "pn_l_pct", "hold_days", "computed_at",
			}),
		}).Create(&row).Error
		if err != nil {
			zap.L().Error("updateExampleTrades: failed to upsert example trade",
				zap.String("strategy_id", strategyID.String()), zap.String("kind", kind), zap.Error(err))
		}
	}
	upsertOne("win", win)
	upsertOne("loss", loss)
}
