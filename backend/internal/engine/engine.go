package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"ruleforge/internal/database"
	"ruleforge/internal/marketdata"
	"ruleforge/internal/marketfeed"
	"ruleforge/internal/models"
	"ruleforge/internal/notify"
	"ruleforge/internal/risk"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm/clause"
)

type SimulationRuntime struct {
	ticker *time.Ticker
	quit   chan struct{}
	logger *zap.Logger
}

func NewSimulationRuntime(logger *zap.Logger) *SimulationRuntime {
	return &SimulationRuntime{
		logger: logger,
	}
}

func (s *SimulationRuntime) Start() {
	s.ticker = time.NewTicker(8 * time.Second)
	s.quit = make(chan struct{})

	go func() {
		s.tick()
		for {
			select {
			case <-s.ticker.C:
				s.tick()
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	s.logger.Info("Simulation runtime started")
}

func (s *SimulationRuntime) Stop() {
	if s.quit != nil {
		close(s.quit)
		s.quit = nil
	}
	s.logger.Info("Simulation runtime stopped")
}

// dailyBarInterval matches the granularity marketfeed.Collector stores daily
// bars under (see its "1day" call in Collector.collectOnce).
const dailyBarInterval = "1day"

// minCandlesForSignal is only the logging threshold below, not a hard gate --
// every strategy and risk check already enforces its own minimum lookback
// (e.g. Momentum12_1 wants 260, risk.CheckVolatility wants 30) and simply
// abstains on a short slice. This just decides when a thin symbol is worth
// a log line.
const minCandlesForSignal = 200

// buildUniverseCandles fetches ~400 daily bars for every NSE symbol and every
// asset-class proxy ONCE per tick, shared across every automation evaluated
// in that tick -- both by the Strategy Engine (signal generation) and the
// Risk Engine (correlation/volatility checks), so neither recomputes the
// same candle series independently.
//
// NSE symbols read from marketfeed's stored bars (internal/marketfeed),
// which the background collector keeps current against Yahoo. Deliberately
// no synthetic fallback here: a strategy evaluated against a fabricated
// random walk is worse than one that sees too little history and abstains,
// which is exactly what happens on a short/empty slice since every
// strategy and risk check above already guards its own minimum length. The
// only consequence of thin data is silence (no signal) until the collector
// catches up -- expected for the first tick or two after a cold boot,
// before its startup backfill pass finishes.
//
// Asset-class proxies (AssetDomesticEquity, AssetGold, ...) read the real
// NSE-listed ETF backing each one (marketdata.AssetClass.FeedSymbol), keyed
// back under the asset Key that strategies and stored positions use. They
// fall back to the synthetic generator ONLY when no real bars exist yet,
// since those keys are load-bearing for PermanentPortfolio's fixed weights
// -- an empty slice there would silently zero out a leg of the portfolio
// rather than make the strategy abstain.
func buildUniverseCandles() map[string][]marketdata.Candle {
	out := make(map[string][]marketdata.Candle, len(marketdata.NSESymbols)+len(marketdata.AssetClasses))

	var thin int
	for _, sym := range marketdata.NSESymbols {
		bars, err := marketfeed.LoadBars(sym.Ticker, dailyBarInterval, 400)
		if err != nil {
			zap.L().Debug("engine: failed to load stored bars for symbol",
				zap.String("symbol", sym.Ticker), zap.Error(err))
		}
		if len(bars) < minCandlesForSignal {
			thin++
		}
		out[sym.Ticker] = candlesFromBars(bars)
	}
	if thin > 0 {
		zap.L().Warn("engine: symbols with thin real history this tick -- strategies needing more will abstain until the collector catches up",
			zap.Int("thin_symbols", thin), zap.Int("universe", len(marketdata.NSESymbols)))
	}

	for _, a := range marketdata.AssetClasses {
		// Already loaded above -- true today only for AssetGold, whose Key
		// ("GOLDBEES") deliberately matches an NSESymbols ticker (see that
		// var's doc comment). Skipping here matters, not just saves a
		// redundant fetch: the NSESymbols loop already gave this key
		// correct STOCK semantics (abstain on thin history, never fabricate
		// a series for an individual name -- see checkDataGate's own
		// reasoning). Falling through to this loop's synthetic-fallback
		// branch below would silently overwrite that with a random walk
		// the moment real history is thin, which is exactly the failure
		// mode the stock path exists to avoid -- it's just normally only a
		// risk for the fixed-allocation sleeves this loop is meant for,
		// where an empty leg is worse than a plausible one.
		if _, loaded := out[a.Key]; loaded {
			continue
		}
		bars, err := marketfeed.LoadBars(a.FeedSymbol, dailyBarInterval, 400)
		if err != nil {
			zap.L().Debug("engine: failed to load stored bars for asset class",
				zap.String("asset", a.Key), zap.String("feed_symbol", a.FeedSymbol), zap.Error(err))
		}
		if len(bars) < minCandlesForSignal {
			zap.L().Warn("engine: asset class has thin real history, falling back to synthetic series",
				zap.String("asset", a.Key), zap.String("feed_symbol", a.FeedSymbol),
				zap.Int("bars", len(bars)))
			out[a.Key] = marketdata.GetAssetCandles(a.Key, 400, dayMs)
			continue
		}
		out[a.Key] = candlesFromBars(bars)
	}
	return out
}

// referencePrice returns the price a decision should be evaluated and filled
// against: the most recent real close for the symbol.
//
// This replaces marketdata.PriceAtAny for the execution path. That helper is
// the synthetic GBM generator, so while candles came from a feed, every fill
// was still being booked at a fabricated price -- which makes recorded P&L,
// and any slippage measured against it, meaningless. Falls back to the
// synthetic price only when there's genuinely no bar (asset-class proxies on
// a cold boot), and reports which happened so the journal can say so.
func referencePrice(candles []marketdata.Candle, symbol string, now time.Time) (price float64, source string, barTS *time.Time) {
	if n := len(candles); n > 0 {
		last := candles[n-1]
		ts := time.UnixMilli(last.Ts).UTC()
		return last.Close, "stored_bar", &ts
	}
	return marketdata.PriceAtAny(symbol, now.UnixMilli()), "synthetic", nil
}

// idempotencyKey builds a deterministic key for an engine-originated order.
// now is the tick's shared timestamp (set once at the top of tick(), see
// (*SimulationRuntime).tick), so two orders for the same
// automation+symbol+side within the same tick collide on this key by
// construction -- the ON CONFLICT DO NOTHING on Create() then makes the
// second one a no-op instead of a duplicate fill.
func idempotencyKey(scope string, automationID uuid.UUID, symbol, side string, now time.Time) string {
	return fmt.Sprintf("%s:%s:%s:%s:%d", scope, automationID, symbol, side, now.UnixNano())
}

// recordDecision appends one trade-journal row. Best-effort by design: a
// journal write must never be the reason a tick fails, so an error here is
// logged and swallowed rather than aborting the automation.
func recordDecision(d models.StrategyDecision) {
	if d.Features == "" {
		d.Features = "{}"
	}
	if err := database.DB.Create(&d).Error; err != nil {
		zap.L().Error("engine: failed to write strategy decision journal row",
			zap.String("symbol", d.Symbol), zap.String("outcome", d.Outcome), zap.Error(err))
	}
}

func featuresJSON(f map[string]float64) string {
	if len(f) == 0 {
		return "{}"
	}
	b, err := json.Marshal(f)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// candlesFromBars converts stored bars (oldest-first, see
// marketfeed.LoadBars) into the candle shape strategies and risk checks
// already operate on.
func candlesFromBars(bars []models.MarketBar) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, len(bars))
	for _, b := range bars {
		out = append(out, marketdata.Candle{
			Ts:     b.TS.UnixMilli(),
			Open:   b.Open,
			High:   b.High,
			Low:    b.Low,
			Close:  b.Close,
			Volume: b.Volume,
		})
	}
	return out
}

// checkDataGate reports whether enough of the stock universe has real history
// to evaluate strategies against this tick.
//
// This exists because "no data" and "no signal" are indistinguishable to a
// ranking strategy, and the two must NOT produce the same orders. Momentum12_1
// (and MagicFormula, PiotroskiFScoreStrategy, SectorRotation,
// LowVolatilityFactor -- all the same shape) skip any symbol whose candle slice
// is too short, then emit TargetWeight: 0 for every currently-held symbol that
// didn't make the cut. With a healthy feed that's the intended rebalance-out.
// With an empty or stale feed, EVERY symbol is skipped, so the strategy emits a
// zero weight for the entire portfolio -- i.e. a data outage silently becomes a
// full liquidation, which the Risk Engine would happily approve because
// selling to cash reduces exposure on every axis it checks.
//
// So the gate belongs here, before any strategy runs, rather than in each
// strategy: the safe response to "I can't see the market" is to do nothing at
// all, not to trade on the absence of information.
func checkDataGate(universeCandles map[string][]marketdata.Candle) (ok bool, reason string) {
	total := len(marketdata.NSESymbols)
	if total == 0 {
		return true, ""
	}

	usable := 0
	for _, sym := range marketdata.NSESymbols {
		if len(universeCandles[sym.Ticker]) >= minCandlesForSignal {
			usable++
		}
	}

	// Half is a deliberately loose bar: individual thin symbols are normal
	// (a newly listed stock, one vendor gap) and each strategy already skips
	// those on its own. Losing half the universe at once is not a market
	// condition, it's a broken feed.
	if usable*2 < total {
		return false, fmt.Sprintf(
			"only %d of %d symbols have at least %d daily bars -- treating this as a data outage rather than a signal",
			usable, total, minCandlesForSignal)
	}
	return true, ""
}

func loadRiskSettings(userID uuid.UUID) models.RiskSetting {
	var rs models.RiskSetting
	if err := database.DB.Where("user_id = ?", userID).First(&rs).Error; err != nil {
		return risk.DefaultRiskSetting(userID, risk.ProfileBalanced)
	}
	return rs
}

func loadOrCreatePortfolio(auto models.Automation) (models.Portfolio, error) {
	var portfolio models.Portfolio
	if err := database.DB.Where("user_id = ? AND mode = ?", auto.UserID, auto.Mode).First(&portfolio).Error; err != nil {
		portfolio = models.Portfolio{
			ID:          uuid.New(),
			UserID:      auto.UserID,
			Mode:        auto.Mode,
			Cash:        auto.Capital,
			EquityValue: 0,
		}
		if err := database.DB.Create(&portfolio).Error; err != nil {
			return portfolio, err
		}
	}
	return portfolio, nil
}

func (s *SimulationRuntime) tick() {
	var automations []models.Automation
	// mode != 'live' matters, not just filters noise: LiveRuntime (live.go)
	// separately evaluates every "live" automation on its own 60s loop and
	// places REAL broker orders for it. Without this exclusion, a "live"
	// automation was ALSO picked up here and given a fabricated fill at the
	// reference price every ~8s -- writing fake Position/Portfolio/Trade
	// rows under the same mode="live" that risk.CheckRiskBudget's deployed-
	// capital sum (internal/risk/budget.go) reads from indiscriminately.
	// That mixes phantom simulated trades into the same figure real order
	// sizing depends on, and populates a local Portfolio row for "live"
	// that has nothing to do with the broker's actual account -- exactly
	// what LiveRuntime's own doc comment says must never happen ("Positions
	// /cash for a live automation are never simulated locally"). paper and
	// live_sim both stay on this simulated path; only real-money "live" is
	// LiveRuntime's exclusively.
	if err := database.DB.Preload("Strategy").Where("status = ? AND mode != ?", "running", "live").Find(&automations).Error; err != nil {
		s.logger.Error("Failed to fetch running automations", zap.Error(err))
		return
	}
	if len(automations) == 0 {
		return
	}

	universeCandles := buildUniverseCandles()
	now := time.Now()

	// Data gate, checked before the market gate: if the feed is broken there's
	// nothing meaningful to evaluate, and letting strategies run on an empty
	// universe would liquidate live portfolios (see checkDataGate).
	if ok, reason := checkDataGate(universeCandles); !ok {
		ids := make([]uuid.UUID, len(automations))
		for i, a := range automations {
			ids[i] = a.ID
		}
		database.DB.Model(&models.Automation{}).Where("id IN ?", ids).Update("last_tick_at", now)
		s.logger.Warn("data gate closed, skipping tick", zap.String("reason", reason))
		return
	}

	// Section 12.2 Steps 1-2, run ONCE per tick, before any strategy is asked
	// to generate a signal at all -- see internal/risk/market.go for why
	// this is checked here rather than inside risk.Validate().
	if open, reason := risk.CheckMarketGate(now, universeCandles); !open {
		ids := make([]uuid.UUID, len(automations))
		for i, a := range automations {
			ids[i] = a.ID
		}
		database.DB.Model(&models.Automation{}).Where("id IN ?", ids).Update("last_tick_at", now)
		s.logger.Debug("market gate closed, skipping tick", zap.String("reason", reason))
		return
	}

	for _, auto := range automations {
		stratFn, ok := StrategyRegistry[auto.Strategy.EngineKey]
		if !ok {
			s.logger.Warn("no engine implementation registered for strategy",
				zap.String("strategyId", auto.StrategyID.String()),
				zap.String("engineKey", auto.Strategy.EngineKey))
			database.DB.Model(&auto).Update("last_tick_at", now)
			continue
		}

		cfg := ParseStrategyConfig(auto.Strategy.Config)

		// Pacing gate, checked before any work is done for this automation --
		// including before its universe and portfolio are read. Strategies
		// decide from daily bars, so evaluating one every 8 seconds cannot
		// surface new information; it only manufactures orders. See
		// pacing.go's defaultMinDecisionMinutes. Note this leaves LastTickAt
		// untouched on a skip, so it means "last evaluated", not "last seen
		// by the loop".
		if !dueForEvaluation(auto, cfg, now) {
			continue
		}

		riskSettings := loadRiskSettings(auto.UserID)
		risk.ApplyRiskConfigOverrides(&riskSettings, auto.RiskConfig)

		// Section 12.2 Step 5's trigger, computed ONCE per automation per
		// tick (not once per signal) -- see internal/risk/gates.go.
		suspended, suspendReason := risk.CheckAndUpdateSuspension(auto, riskSettings)

		portfolio, err := loadOrCreatePortfolio(auto)
		if err != nil {
			s.logger.Error("failed to load/create portfolio", zap.Error(err))
			continue
		}

		var positions []models.Position
		database.DB.Where("portfolio_id = ?", portfolio.ID).Find(&positions)
		posMap := make(map[string]models.Position, len(positions))
		for _, p := range positions {
			posMap[p.Symbol] = p
		}

		// The stocks this automation is allowed to consider, which is not the
		// same thing as the ones it will trade -- see ResolveUniverse. The
		// full index is still what's passed to the Risk Engine below, because
		// its sector/correlation checks must classify positions the user has
		// since removed from their watchlist, not silently exclude them.
		universe, universeSource := ResolveUniverse(auto.UserID)

		ctx := StrategyContext{
			Universe:         universe,
			Candles:          universeCandles,
			CurrentPositions: posMap,
			Config:           cfg,
			Capital:          auto.Capital,
			Now:              now,
		}
		result := stratFn(ctx)

		if result.RebalanceIntervalMinutes > 0 && auto.LastRebalanceAt != nil {
			if now.Sub(*auto.LastRebalanceAt) < time.Duration(result.RebalanceIntervalMinutes)*time.Minute {
				database.DB.Model(&auto).Update("last_tick_at", now)
				continue
			}
		}
		if len(result.Targets) == 0 {
			database.DB.Model(&auto).Update("last_tick_at", now)
			continue
		}

		// Funding gate. Evaluated once per automation per evaluation, before
		// any entry signal is pushed at the Risk Engine, so an account that
		// has run out of money goes quiet instead of generating a rejection
		// per symbol per evaluation. Exits are unaffected -- see
		// checkEntryFunding.
		entriesAllowed, haltReason := checkEntryFunding(auto, portfolio, riskSettings)
		applyEntryHalt(&auto, !entriesAllowed, haltReason, now)

		// Exits first: cash they free is available to entries in the same
		// pass, and an exit must never lose its slot to an entry cap.
		exits, entries := splitTargets(result.Targets, posMap)
		ordered := exits
		entryStart := len(exits)
		if entriesAllowed {
			cooling := symbolsInCooldown(auto.ID, symbolCooldown(cfg), now)
			entryCap := maxNewEntries(cfg)
			opened := 0
			for _, e := range entries {
				_, held := posMap[e.Symbol]
				if !held {
					if cooling[e.Symbol] {
						continue // traded too recently -- see defaultSymbolCooldownMinutes
					}
					if entryCap > 0 && opened >= entryCap {
						break // build into the rest on later evaluations
					}
					opened++
				}
				ordered = append(ordered, e)
			}
		}

		actedThisTick := false

		for i, target := range ordered {
			// Re-checked per entry, not just once above: fills earlier in this
			// same pass have already moved portfolio.Cash. Without this, an
			// automation that runs out of money halfway down its candidate
			// list would push every remaining name at the Risk Engine only to
			// have each rejected for the same reason. Exits (everything before
			// entryStart) are never subject to it.
			if i >= entryStart {
				if ok, reason := checkEntryFunding(auto, portfolio, riskSettings); !ok {
					applyEntryHalt(&auto, true, reason, now)
					break
				}
			}

			signal := risk.Signal{
				Symbol:            target.Symbol,
				PreliminaryWeight: target.TargetWeight,
				StopLossPrice:     target.StopLossPrice,
				Reason:            target.Reason,
				TriggeredRule:     target.TriggeredRule,
			}
			req := risk.EvalRequest{
				Automation:       auto,
				RiskSettings:     riskSettings,
				Portfolio:        portfolio,
				CurrentPositions: posMap,
				UniverseCandles:  universeCandles,
				Now:              now,
				Signal:           signal,
				Suspended:        suspended,
				SuspendReason:    suspendReason,
			}

			// Every signal passes through the Risk Engine before it can
			// become an order -- this is the entire point of this
			// integration. engine.go performs no risk calculations itself.
			decision := risk.Validate(req, marketdata.NSESymbols)

			symbolCandles := universeCandles[target.Symbol]
			price, priceSource, barTS := referencePrice(symbolCandles, target.Symbol, now)

			journal := models.StrategyDecision{
				ID: uuid.New(), UserID: auto.UserID, AutomationID: auto.ID,
				EngineKey: auto.Strategy.EngineKey, Mode: auto.Mode, Symbol: target.Symbol,
				TargetWeight: target.TargetWeight, TriggeredRule: target.TriggeredRule,
				Reason: target.Reason, ReferencePrice: price, BarTS: barTS,
				BarCount: len(symbolCandles), Features: featuresJSON(target.Features),
			}

			if !decision.Approved {
				riskEvalJSON, _ := json.Marshal(decision)
				guessSide := "buy"
				if pos, ok := posMap[target.Symbol]; ok && price > 0 && target.TargetWeight*auto.Capital < pos.Qty*price {
					guessSide = "sell"
				}
				rejected := models.Order{
					ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: auto.Mode,
					Symbol: target.Symbol, Side: guessSide, OrderType: "market", Qty: 0,
					Status: "rejected", Reason: decision.Reason, RiskEval: string(riskEvalJSON),
					// Day-bucketed, not per-nanosecond: a standing condition
					// records one rejection, not one per evaluation. See
					// pacing.go's rejectionKey.
					IdempotencyKey: rejectionKey(auto.ID, target.Symbol, guessSide, target.TriggeredRule, now),
				}
				res := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&rejected)

				journal.Outcome = "rejected"
				journal.RiskReason = decision.Reason
				if res.RowsAffected > 0 {
					// Only link when a row was actually written -- with the
					// day-bucketed key above, a repeat rejection collides and
					// inserts nothing, and pointing the journal at an ID that
					// was never persisted would be worse than leaving it null.
					journal.OrderID = &rejected.ID
				}
				recordDecision(journal)
				continue
			}
			if decision.FinalSide == "" || decision.FinalQty <= 0 {
				// Approved no-op (already at target / below minimum increment).
				// Journalled anyway: "the strategy wanted this and it changed
				// nothing" is a different fact from "it never fired".
				journal.Outcome = "noop"
				recordDecision(journal)
				continue
			}

			actedThisTick = true
			if price <= 0 {
				journal.Outcome = "noop"
				journal.RiskReason = "no usable reference price"
				recordDecision(journal)
				continue
			}

			riskEvalJSON, _ := json.Marshal(decision)
			order := models.Order{
				ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: auto.Mode,
				Symbol: target.Symbol, Side: decision.FinalSide, OrderType: "market", Qty: decision.FinalQty,
				StopPrice: target.StopLossPrice, AlgoID: decision.AlgoID, Status: "filled",
				Reason: target.Reason, RiskEval: string(riskEvalJSON),
				IdempotencyKey: idempotencyKey("engine-fill", auto.ID, target.Symbol, decision.FinalSide, now),
			}
			createResult := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
			if createResult.RowsAffected == 0 {
				// Same automation+symbol+side already filled this tick --
				// either a duplicate target from the strategy or a retried
				// tick. Do not double-fill the portfolio.
				journal.Outcome = "noop"
				journal.RiskReason = "duplicate signal this tick, already actioned"
				recordDecision(journal)
				continue
			}

			pos, isHeld := posMap[target.Symbol]
			var pnl float64
			if decision.FinalSide == "buy" {
				if isHeld {
					newQty := pos.Qty + decision.FinalQty
					newAvg := (pos.Qty*pos.AvgCost + decision.FinalQty*price) / newQty
					pos.Qty, pos.AvgCost = newQty, newAvg
					database.DB.Save(&pos)
					posMap[target.Symbol] = pos
				} else {
					newPos := models.Position{
						ID: uuid.New(), PortfolioID: portfolio.ID, UserID: auto.UserID,
						Symbol: target.Symbol, Qty: decision.FinalQty, AvgCost: price,
					}
					database.DB.Create(&newPos)
					posMap[target.Symbol] = newPos
				}
				portfolio.Cash -= decision.FinalQty * price
				portfolio.EquityValue += decision.FinalQty * price
			} else {
				pnl = (price - pos.AvgCost) * decision.FinalQty
				newQty := pos.Qty - decision.FinalQty
				if newQty <= 0.0001 {
					database.DB.Delete(&pos)
					delete(posMap, target.Symbol)
				} else {
					pos.Qty = newQty
					database.DB.Save(&pos)
					posMap[target.Symbol] = pos
				}
				portfolio.Cash += decision.FinalQty * price
				portfolio.EquityValue = math.Max(0, portfolio.EquityValue-decision.FinalQty*pos.AvgCost)
			}
			database.DB.Save(&portfolio)

			explanation, _ := json.Marshal(map[string]interface{}{
				"strategy":       auto.Strategy.Name,
				"reason":         target.Reason,
				"triggeredRule":  target.TriggeredRule,
				"sizingModel":    decision.SizingModel,
				"sizingReason":   decision.SizingReason,
				"algoId":         decision.AlgoID,
				"riskStages":     decision.Stages,
				"universeSource": universeSource,
				"universeSize":   len(universe),
				"executionTs":    time.Now().Format(time.RFC3339),
			})
			// IntendedPrice equals Price here because this engine fills at the
			// reference price by construction -- there is no order book to slip
			// against. They are stored separately so that when fills start
			// coming back from a real broker, the gap becomes measurable
			// without a schema change or a break in the journal's history.
			database.DB.Create(&models.Trade{
				ID: uuid.New(), UserID: auto.UserID, OrderID: &order.ID, AutomationID: &auto.ID, Mode: auto.Mode,
				Symbol: target.Symbol, Side: decision.FinalSide, Qty: decision.FinalQty,
				Price: price, IntendedPrice: price, PriceSource: priceSource, PnL: pnl,
				Explanation: string(explanation),
			})

			journal.Outcome = "filled"
			journal.OrderID = &order.ID
			recordDecision(journal)

			title := fmt.Sprintf("Bought %.0f %s @ Rs.%.2f", decision.FinalQty, target.Symbol, price)
			if decision.FinalSide == "sell" {
				title = fmt.Sprintf("Sold %.0f %s @ Rs.%.2f", decision.FinalQty, target.Symbol, price)
			}
			meta, _ := json.Marshal(map[string]interface{}{"symbol": target.Symbol, "pnl": pnl})
			notify.Create(auto.UserID, "trade_executed", title,
				fmt.Sprintf("%s -- %s", auto.Strategy.Name, target.Reason), string(meta))
		}

		updates := map[string]interface{}{"last_tick_at": now}
		if actedThisTick {
			updates["last_rebalance_at"] = now
		}
		database.DB.Model(&auto).Updates(updates)

		if rand.Float64() < 0.5 {
			var pfs []models.Portfolio
			database.DB.Where("user_id = ?", auto.UserID).Find(&pfs)
			for _, p := range pfs {
				database.DB.Create(&models.PortfolioHistory{
					ID: uuid.New(), UserID: p.UserID, Mode: p.Mode, Equity: p.Cash + p.EquityValue,
				})
			}
		}
	}
}
