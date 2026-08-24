package handlers

import (
	"errors"
	"flowtrade/internal/backtest"
	"flowtrade/internal/database"
	"flowtrade/internal/engine"
	"flowtrade/internal/models"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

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

	run, windows, err := backtest.RunAndPersist(strategy, userID.(uuid.UUID), "user", universe, updateMarketplace)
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

// exampleTradesCacheTTL bounds how long a cached example-trades run is
// reused before a fresh one replays it. Long on purpose: this exists so an
// admin browsing the Strategy Guide (opening one strategy after another, or
// re-opening the same one later) triggers ONE full-universe backtest per
// strategy, not one per view -- see ExampleTrades' own doc comment for why
// that recompute cost is real (loadUniverse alone is one sequential DB
// round trip per tracked symbol). A day is long enough that normal admin
// browsing never re-pays it, short enough that the example still reflects
// roughly current market data rather than going stale for months.
const exampleTradesCacheTTL = 24 * time.Hour

type exampleTradesCacheEntry struct {
	result     backtest.Result
	err        error
	computedAt time.Time
}

// exampleTradesCache is a per-replica, in-memory cache, deliberately not
// backed by a DB table -- same tradeoff internal/livemarket's quote/candle
// cache already makes (see that package's doc comment): correctness here
// only depends on avoiding a redundant recompute within one browsing
// session, not on every replica agreeing byte-for-byte, and persisting
// trade-level backtest output would need real schema (this app has no
// migration tool -- see CLAUDE.md) for data that's explicitly illustrative,
// not a system of record. A cold replica or a restart just recomputes once.
var exampleTradesCache = struct {
	mu      sync.Mutex
	entries map[string]exampleTradesCacheEntry
}{entries: make(map[string]exampleTradesCacheEntry)}

// exampleTradesCacheKey ties the cache entry to exactly the inputs that can
// change its output -- EngineKey (which Go func runs), Config (its tunable
// parameters), and MinCapital (position sizing) -- keyed off the strategy's
// own ID rather than just EngineKey so two rows sharing an EngineKey (a
// community strategy cloning a fixed one, say) never collide. Any admin
// edit to Config/MinCapital (UpdateMinCapital, etc.) naturally busts this:
// the key changes, so the old entry is simply never looked up again.
func exampleTradesCacheKey(strategy models.Strategy) string {
	return fmt.Sprintf("%s|%s|%s|%v", strategy.ID, strategy.EngineKey, strategy.Config, strategy.MinCapital)
}

// ExampleTrades returns one strategy's individual trades (real
// symbol/date/price/side, straight out of the simulation loop) plus its
// admin-only explainer (engine.StrategyExplainers) -- together, the data
// behind the admin Strategy Guide's "explain this strategy with real
// numbers and an example chart" view. The backtest itself only ever runs
// once per strategy per exampleTradesCacheTTL window (see the cache above)
// -- every other request for the same strategy, including a different
// ?symbol= selection, is served from the one cached run.
//
// Admin-only (see routes.go's anyAdminScope on this route): unlike Run
// above, this exposes trade-level history and, for the MA-stack family, the
// exact parameters the platform owner asked to keep out of anything
// customer-facing (see engine.StrategyExplainers' own doc comment on why
// that's safe here specifically).
//
// Deliberately does not persist to the database -- no new BacktestRun/
// BacktestWindowResult rows -- and requests only the full-period aggregate
// (Config.Windows defaults to 0), since an admin studying a strategy's
// mechanics needs one clean trade list to chart, not walk-forward windows.
// Runs over the full default universe (marketdata.NSESymbols), same as an
// unscoped user backtest -- an admin studying the strategy's OWN rules isn't
// trying to reproduce any one user's narrowed watchlist.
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

	key := exampleTradesCacheKey(strategy)
	exampleTradesCache.mu.Lock()
	cached, ok := exampleTradesCache.entries[key]
	if ok && time.Since(cached.computedAt) >= exampleTradesCacheTTL {
		ok = false
	}
	exampleTradesCache.mu.Unlock()

	result, err := cached.result, cached.err
	if !ok {
		result, err = backtest.Run(backtest.Config{
			EngineKey:          strategy.EngineKey,
			Capital:            strategy.MinCapital,
			StrategyConfigJSON: strategy.Config,
		})
		exampleTradesCache.mu.Lock()
		exampleTradesCache.entries[key] = exampleTradesCacheEntry{result: result, err: err, computedAt: time.Now()}
		exampleTradesCache.mu.Unlock()
	}
	if err != nil {
		// ErrNoUsableHistory and ErrNotBacktestable are "no example trades
		// available", not a request failure -- the written explainer is
		// still genuinely useful on its own (this is the only place a
		// session-timed strategy's exact numbers are documented at all), so
		// this returns 200 with an empty trade list and a reason rather than
		// an HTTP error. A plain apiRequest-style error response would have
		// discarded the explainer body along with everything else on a
		// non-2xx status -- see frontend http.ts's apiRequest, which only
		// reads `error`/`code` off a failed response.
		if errors.Is(err, backtest.ErrNoUsableHistory) || errors.Is(err, backtest.ErrNotBacktestable) {
			c.JSON(http.StatusOK, gin.H{
				"engine_key":                strategy.EngineKey,
				"explainer":                 explainer,
				"symbols":                   []struct{}{},
				"selected_symbol":           "",
				"trades":                    []backtest.Trade{},
				"assumptions":               []string{},
				"capital":                   strategy.MinCapital,
				"bars_available":            result.BarsAvailable,
				"trades_unavailable_reason": err.Error(),
			})
			return
		}
		zap.L().Error("admin example-trades: unexpected error reaching the API boundary", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Unable to generate example trades right now."})
		return
	}

	type symbolCount struct {
		Symbol string `json:"symbol"`
		Count  int    `json:"trade_count"`
	}
	counts := map[string]int{}
	for _, t := range result.Aggregate.Trades {
		counts[t.Symbol]++
	}
	symbols := make([]symbolCount, 0, len(counts))
	for sym, n := range counts {
		symbols = append(symbols, symbolCount{Symbol: sym, Count: n})
	}
	// Tie-broken by symbol name -- counts alone leave the order (and
	// therefore the default selectedSymbol below) to depend on `counts`'
	// map iteration order whenever two symbols traded the same number of
	// times, which is exactly the class of bug this session's cache/
	// determinism review just found and fixed in the strategies themselves
	// (see SectorRotation/PermanentPortfolio in strategies.go).
	sort.Slice(symbols, func(i, j int) bool {
		if symbols[i].Count != symbols[j].Count {
			return symbols[i].Count > symbols[j].Count
		}
		return symbols[i].Symbol < symbols[j].Symbol
	})

	// ?symbol= lets an admin pick which name's chart to look at; defaults to
	// whichever symbol traded most often, so there's always something to
	// show without a second round-trip.
	selectedSymbol := c.Query("symbol")
	if selectedSymbol == "" && len(symbols) > 0 {
		selectedSymbol = symbols[0].Symbol
	}

	var trades []backtest.Trade
	for _, t := range result.Aggregate.Trades {
		if t.Symbol == selectedSymbol {
			trades = append(trades, t)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"engine_key":      strategy.EngineKey,
		"explainer":       explainer,
		"symbols":         symbols,
		"selected_symbol": selectedSymbol,
		"trades":          trades,
		"assumptions":     result.Assumptions,
		"capital":         strategy.MinCapital,
		"bars_available":  result.BarsAvailable,
	})
}
