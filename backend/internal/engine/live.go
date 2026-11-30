package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flowtrade/internal/broker"
	"flowtrade/internal/brokersession"
	"flowtrade/internal/database"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/protection"
	"flowtrade/internal/ratelimit"
	"flowtrade/internal/risk"
	"flowtrade/internal/singleton"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// liveTickInterval is deliberately much coarser than the 8s simulated tick
// (SimulationRuntime): each live tick can cost a real broker API call --
// one Positions fetch per automation, one PlaceOrder per approved signal --
// and this runtime is meant to respect a real vendor's rate limits and a
// genuinely deliberate trading cadence, not chase the simulated engine's
// compressed-time granularity.
const liveTickInterval = 60 * time.Second

// liveMaxConcurrentBrokerConnections bounds how many broker connections'
// worth of automations this runtime evaluates in parallel within one tick
// -- see evaluateAll's own doc comment for why connections (not
// automations) are the unit of concurrency here. Conservative on purpose:
// each in-flight group holds a DB connection for the duration of its
// broker round-trips, and DBMaxOpenConns is a small, shared budget (see
// config.Config.DBMaxOpenConns's own doc comment on the Supabase pooler
// ceiling) split across this process's other work (the 8s simulation tick,
// and every HTTP handler too under ROLE=monolith).
const liveMaxConcurrentBrokerConnections = 5

// LiveRuntime evaluates every "live" mode automation on its own ticker,
// isolated from SimulationRuntime's shared 8s loop -- a slow or failing
// broker call for one user's live automation must never delay every other
// user's paper/live-sim evaluation in the same tick (engine.go's tick() has
// no network calls at all and would otherwise share a goroutine with one
// that might block for seconds on a broker HTTP round-trip).
//
// Positions/cash for a live automation are never simulated locally --
// consistent with manual_trade.go's broker path (see its own doc comment:
// "real orders never touch Portfolio/Position/Trade"), this reads the
// broker's own Positions() every tick rather than maintaining a local
// Position table that could drift from what's actually true at the broker.
// The one thing kept locally is Trade rows (see place below) -- needed so
// risk.CheckRiskBudget's existing per-automation capital tracking works
// unmodified for live mode too, not a simulated fill.
type LiveRuntime struct {
	ticker *time.Ticker
	quit   chan struct{}
	logger *zap.Logger
}

func NewLiveRuntime(logger *zap.Logger) *LiveRuntime {
	return &LiveRuntime{logger: logger}
}

func (s *LiveRuntime) Start() {
	s.ticker = time.NewTicker(liveTickInterval)
	s.quit = make(chan struct{})

	go func() {
		// Ticks once immediately, same as SimulationRuntime.Start -- without
		// this, every boot/restart/cold-wake left real-money automations
		// unevaluated for a full liveTickInterval (60s) before the first
		// check ever ran, which is exactly backwards: reconcile.Scheduler
		// fires immediately on start for the identical reason ("a cold start
		// is exactly when drift is most likely"), and a live automation
		// going a minute without its stop-loss/exit logic running is a
		// bigger real-money gap than the reconciliation sweep it was
		// inconsistent with.
		s.safeTick()
		for {
			select {
			case <-s.ticker.C:
				s.safeTick()
			case <-s.quit:
				s.ticker.Stop()
				return
			}
		}
	}()
	s.logger.Info("Live trading runtime started", zap.Duration("tick_interval", liveTickInterval))
}

// safeTick recovers a panic from one tick rather than crashing the whole
// process -- see SimulationRuntime.safeTick's identical reasoning, doubly so
// here: a crash mid-tick on this path can leave a just-submitted broker order
// with no locally-recorded outcome.
func (s *LiveRuntime) safeTick() {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("live tick panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
			alertOnTickPanic("LiveRuntime", r)
		}
	}()
	s.tick()
}

func (s *LiveRuntime) Stop() {
	if s.quit != nil {
		close(s.quit)
		s.quit = nil
	}
}

func (s *LiveRuntime) tick() {
	// Acquired before any other work this tick -- see
	// (*SimulationRuntime).tick's identical guard in engine.go and
	// internal/singleton's own doc comment for why. Doubly important here:
	// this path places REAL broker orders, so two replicas racing this same
	// tick is not just wasted work, it's a real duplicate order (see also
	// findOrderByIdemKey's per-decision guard below, which protects against
	// a RETRY of the same decision -- this protects against two replicas
	// evaluating it concurrently in the first place).
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	guard, ok := singleton.TryAcquire(ctx, database.DB, singleton.LockLiveTick)
	if !ok {
		LiveTickMetrics.recordLockMiss()
		return // another replica has this tick
	}
	defer guard.Release(ctx)

	// See (*SimulationRuntime).tick's identical defer for why this covers
	// every return path below, not just the normal-completion one.
	tickStart := time.Now()
	var automations []models.Automation
	defer func() { LiveTickMetrics.record(time.Since(tickStart), len(automations)) }()

	// Suspended automations are included for the same reason the simulated
	// tick includes them (see engine.go): a drawdown suspension must not
	// disable exits. risk.Validate blocks their new entries; it can only do
	// that if they are still being evaluated.
	if err := database.DB.Preload("Strategy").
		Where("mode = ? AND status IN ?", "live",
			[]string{models.AutomationRunning, models.AutomationSuspended}).
		Find(&automations).Error; err != nil {
		s.logger.Error("live: failed to fetch running live automations", zap.Error(err))
		return
	}
	if len(automations) == 0 {
		return
	}

	universeCandles, syntheticCandles := buildUniverseCandles()
	now := time.Now()
	priceOf := priceLookup(universeCandles, syntheticCandles)

	// Same two gates the simulated tick checks before any strategy runs --
	// see engine.go's tick() for why these apply before per-automation
	// work starts, not per-signal.
	if ok, reason := checkDataGate(universeCandles, now); !ok {
		s.logger.Warn("live: data gate closed, skipping tick", zap.String("reason", reason))
		alertOnDataGateClosed(reason, now)
		return
	}
	if open, reason := risk.CheckMarketGate(now, universeCandles); !open {
		s.logger.Debug("live: market gate closed, skipping tick", zap.String("reason", reason))
		return
	}

	s.evaluateAll(automations, universeCandles, syntheticCandles, priceOf, now)
}

// evaluateAll runs evaluate for every automation this tick, bounded to at
// most liveMaxConcurrentBrokerConnections broker connections in flight at
// once -- previously this was a plain sequential loop, so one automation
// stuck on a slow/hung broker call (Resolve/Positions/PlaceOrder, all real
// network round-trips) delayed every other user's live automation for the
// rest of that 60s tick, worst case pushing some automations' evaluation
// past their own next tick entirely.
//
// The unit of concurrency is the broker CONNECTION, not the automation:
// automations sharing one connection run sequentially, in their original
// order, on a single goroutine. Two automations on the same connection
// evaluating concurrently would double the chance of a racy simultaneous
// session refresh (see brokersession.Resolve reading/writing one
// BrokerCredential row with no locking of its own) and place their orders
// through that connection in no particular order. Automations on
// different connections -- the common case, one broker connection per
// user -- are fully independent and this is where the actual fix lives.
// groupAutomationsByBrokerConnection partitions automations into
// per-connection groups, preserving each group's original relative order,
// and returns the group keys in first-seen order alongside the groups
// themselves. Split out from evaluateAll as a pure function (no DB, no
// broker, no goroutines) specifically so this partitioning -- the part of
// W4-04 a bug would be easy to get subtly wrong in (a dropped automation,
// a broken tie to the wrong connection) -- can be unit tested directly,
// unlike the concurrency dispatch around it which needs a real database to
// exercise end to end.
func groupAutomationsByBrokerConnection(automations []models.Automation) ([]uuid.UUID, map[uuid.UUID][]models.Automation) {
	groups := make(map[uuid.UUID][]models.Automation, len(automations))
	// order is the groups map's keys in first-seen order -- iterating the
	// map directly would dispatch groups in random order every tick, which
	// costs nothing functionally (every group still runs this tick either
	// way) but makes tick-to-tick log/trace comparisons needlessly noisy.
	order := make([]uuid.UUID, 0, len(automations))
	for _, auto := range automations {
		// An automation with no broker connection is a data inconsistency
		// evaluate's own defensive check below logs and bails out of
		// immediately (see its BrokerConnectionID nil check) -- it still
		// needs a group key so it doesn't collide with a real connection's
		// group, so it gets a one-off group keyed by its own ID.
		key := auto.ID
		if auto.BrokerConnectionID != nil {
			key = *auto.BrokerConnectionID
		}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], auto)
	}
	return order, groups
}

func (s *LiveRuntime) evaluateAll(automations []models.Automation, universeCandles map[string][]marketdata.Candle,
	syntheticCandles map[string]bool, priceOf func(string) float64, now time.Time) {
	order, groups := groupAutomationsByBrokerConnection(automations)

	sem := make(chan struct{}, liveMaxConcurrentBrokerConnections)
	var wg sync.WaitGroup
	for _, key := range order {
		group := groups[key]
		wg.Add(1)
		sem <- struct{}{}
		go func(group []models.Automation) {
			defer wg.Done()
			defer func() { <-sem }()
			for _, auto := range group {
				s.evaluateSafely(auto, universeCandles, syntheticCandles, priceOf, now)
			}
		}(group)
	}
	wg.Wait()
}

// evaluateSafely wraps evaluate with its own panic recovery so one
// automation's panic can't take the rest of this tick down with it.
// Before evaluateAll, the only recover() in this runtime was safeTick's,
// one level up -- which meant a single panicking automation aborted
// evaluation for every OTHER automation still queued in that tick's
// sequential loop too, not just itself.
func (s *LiveRuntime) evaluateSafely(auto models.Automation, universeCandles map[string][]marketdata.Candle,
	syntheticCandles map[string]bool, priceOf func(string) float64, now time.Time) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("live: automation evaluation panicked, recovered",
				zap.String("automation_id", auto.ID.String()), zap.Any("panic", r), zap.Stack("stack"))
			alertOnTickPanic("LiveRuntime", r)
		}
	}()
	s.evaluate(auto, universeCandles, syntheticCandles, priceOf, now)
}

func (s *LiveRuntime) evaluate(auto models.Automation, universeCandles map[string][]marketdata.Candle,
	syntheticCandles map[string]bool, priceOf func(string) float64, now time.Time) {
	stratFn, ok := StrategyRegistry[auto.Strategy.EngineKey]
	if !ok {
		s.logger.Warn("live: no engine implementation registered for strategy",
			zap.String("automation_id", auto.ID.String()), zap.String("engineKey", auto.Strategy.EngineKey))
		database.DB.Model(&auto).Update("last_tick_at", now)
		return
	}
	cfg := ParseStrategyConfig(auto.Strategy.Config)

	// Single-stock futures are paper-only in this stage. automation.go's
	// Create/UpdateConfig already reject futures+live, so a "futures"
	// automation should never reach the live runtime -- this guard is
	// belt-and-braces for the Stage 4 sequencing, not a live futures path.
	if auto.InstrumentType == "futures" {
		s.logger.Warn("live: a futures automation reached the live runtime -- skipping (futures live trading is not enabled)",
			zap.String("automation_id", auto.ID.String()))
		database.DB.Model(&auto).Update("last_tick_at", now)
		return
	}

	// Pacing gate -- identical rule to the simulated path (see engine.go's
	// tick and pacing.go). Applied before the broker session is resolved, so
	// a paced-out automation costs no vendor API calls at all.
	if !dueForEvaluation(auto, cfg, now) {
		return
	}

	if auto.BrokerConnectionID == nil {
		// Should be unreachable -- automation.go's Create requires a
		// broker connection for mode "live" -- but a defensive check here
		// costs nothing and turns a nil-pointer panic into a log line.
		s.logger.Error("live: automation has no broker connection", zap.String("automation_id", auto.ID.String()))
		return
	}

	var conn models.BrokerConnection
	if err := database.DB.Where("id = ?", *auto.BrokerConnectionID).First(&conn).Error; err != nil {
		// The connection this automation routes through is gone (disconnected
		// while the automation was left running). Suspend it rather than
		// logging the same error every 60 seconds forever with the user never
		// told: an automation that cannot reach a broker is not "running".
		s.logger.Error("live: broker connection missing, suspending automation",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
		s.suspend(auto, "The broker connection this automation traded through has been removed. Reconnect the broker and resume it, or stop it and close any open positions from your broker account.")
		return
	}

	// AutoTradingEnabled is the user's own switch for "may this connection be
	// used for unattended, automated real-money order flow". It defaults off,
	// is exposed in the UI as a toggle on the broker card, and until now was
	// WRITTEN BY THE API AND READ BY NOTHING -- this runtime placed real
	// orders through the connection regardless of its state. A safety control
	// that appears to disarm automated trading and doesn't is worse than not
	// offering one, so it is enforced here, before any order is contemplated.
	if !conn.AutoTradingEnabled {
		s.logger.Info("live: automated trading is disabled for this broker connection, skipping",
			zap.String("automation_id", auto.ID.String()),
			zap.String("broker_connection_id", conn.ID.String()))
		if auto.EntriesHaltedAt == nil {
			notify.Create(auto.UserID, "automation_paused",
				fmt.Sprintf("%s: automated trading is off for this broker", auto.Strategy.Name),
				"This automation is deployed live, but \"Allow automated trading\" is switched off for the broker connection it uses. Turn it on from the Brokers page to let it place orders.", "")
		}
		applyEntryHalt(&auto, true,
			"Automated trading is switched off for this broker connection -- enable it on the Brokers page.", now)
		database.DB.Model(&auto).Update("last_tick_at", now)
		return
	}

	b, ok := broker.Get(conn.Broker)
	if !ok {
		s.logger.Error("live: no adapter registered for broker", zap.String("broker", conn.Broker))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	session, err := brokersession.Resolve(ctx, conn)
	if err != nil {
		// A lapsed hosted-login session is routine (daily 6 AM IST expiry,
		// see motilaloswal.next6AMIST) -- best-effort skip, not an error
		// worth alarming on every tick until the user reconnects.
		s.logger.Warn("live: session unavailable, skipping this automation this tick",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
		database.DB.Model(&auto).Update("last_tick_at", now)
		return
	}

	riskSettings, err := loadRiskSettings(auto.UserID)
	if err != nil {
		s.logger.Error("live: failed to load risk settings; skipping automation to fail closed",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
		return
	}
	risk.ApplyRiskConfigOverrides(&riskSettings, auto.RiskConfig)
	suspended, suspendReason := risk.CheckAndUpdateSuspension(auto, riskSettings, priceOf)

	posMap, portfolio, err := s.liveState(ctx, b, session, auto)
	if err != nil {
		s.logger.Warn("live: failed to read broker state, skipping this automation this tick",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
		database.DB.Model(&auto).Update("last_tick_at", now)
		return
	}

	// Funding gate, evaluated here rather than after stratFn below, so its
	// RESUME half actually fires -- see engine.go's matching call site for
	// why: both early-returns further down (no rebalance due, no targets
	// this tick) used to skip straight past the old, later call site,
	// leaving EntriesHaltedReason/-At stuck even after the broker balance or
	// this automation's capital recovered. On this path portfolio.Cash is
	// the smaller of the broker's real available cash and this automation's
	// undeployed capital slice (see liveState), so "insufficient balance"
	// here means the same thing a user would see in their broker app.
	entriesAllowed, haltReason := checkEntryFunding(auto, portfolio, riskSettings)
	applyEntryHalt(&auto, !entriesAllowed, haltReason, now)

	// Same universe rule the simulated path uses -- a strategy deployed live
	// trades the stocks the user actually added, not the whole index. See
	// ResolveUniverse. The Risk Engine still receives the full index below
	// for sector/correlation classification.
	universe, universeSource := ResolveUniverse(auto.UserID, auto.UniverseMode, automationSymbols(auto.Symbols))

	// Same per-automation timeframe resampling the simulated path applies
	// (see engine.go's candlesForTimeframe) -- "1day"/empty is the identity,
	// so a live automation that never opted into a coarser timeframe reads
	// universeCandles unchanged. priceOf above deliberately stays on raw
	// daily data regardless: a real fill always executes at today's actual
	// price, never a resampled weekly/monthly aggregate's close.
	sctx := StrategyContext{
		Universe: universe, Candles: ResampleForTimeframe(universeCandles, auto.Timeframe, auto.CustomTimeframeDays),
		CurrentPositions: posMap, Exitable: exitableSymbols(auto.ID, posMap),
		Config: cfg, Capital: auto.Capital, Now: now,
	}
	result := stratFn(sctx)

	// Per-lot forced stop-loss (added 2026-09-12) -- see engine.go's
	// matching call site and risk.ForcedLotStopLossExits' own doc comment.
	// Live is exactly where this matters most (real money), so it must not
	// be a simulated-path-only control. ForcedLotTakeProfitExits (added
	// 2026-09-21) is its profit-side mirror.
	stopLossExits := risk.ForcedLotStopLossExits(auto.ID, riskSettings, priceOf)
	for _, fe := range stopLossExits {
		if targetsSymbol(result.Targets, fe.Symbol) {
			continue
		}
		result.Targets = append(result.Targets, TargetPosition{
			Symbol: fe.Symbol, TargetWeight: 0,
			Reason:        fmt.Sprintf("%s: forced exit -- down %.1f%% from its average cost, past the %.1f%% per-position stop-loss", fe.Symbol, fe.MovePct, riskSettings.LotStopLossPct),
			TriggeredRule: "lot_stop_loss",
		})
	}
	takeProfitExits := risk.ForcedLotTakeProfitExits(auto.ID, riskSettings, priceOf)
	for _, fe := range takeProfitExits {
		if targetsSymbol(result.Targets, fe.Symbol) {
			continue
		}
		result.Targets = append(result.Targets, TargetPosition{
			Symbol: fe.Symbol, TargetWeight: 0,
			Reason:        fmt.Sprintf("%s: forced exit -- up %.1f%% from its average cost, past the %.1f%% per-position take-profit", fe.Symbol, fe.MovePct, riskSettings.LotTakeProfitPct),
			TriggeredRule: "lot_take_profit",
		})
	}
	forcedExitCount := len(stopLossExits) + len(takeProfitExits)

	if forcedExitCount == 0 && result.RebalanceIntervalMinutes > 0 && auto.LastRebalanceAt != nil {
		if now.Sub(*auto.LastRebalanceAt) < time.Duration(result.RebalanceIntervalMinutes)*time.Minute {
			database.DB.Model(&auto).Update("last_tick_at", now)
			return
		}
	}
	if len(result.Targets) == 0 {
		database.DB.Model(&auto).Update("last_tick_at", now)
		return
	}

	// See orderTargets' own doc comment (funding.go) for why entries are
	// gated on !suspended as well as entriesAllowed -- the 2026-09-17 fix
	// for a real alert-storm bug.
	cooling := symbolsInCooldown(auto.ID, symbolCooldown(cfg), now)
	ordered, entryStart := orderTargets(result.Targets, posMap, entriesAllowed, suspended, cooling, maxNewEntries(cfg))

	actedThisTick := false
	for i, target := range ordered {
		// Re-checked per entry. Unlike the simulated path the broker's cash
		// figure won't have moved yet (a live order is only ACCEPTED
		// synchronously, not filled -- see place), but the automation's own
		// capital slice has: CheckRiskBudget reads the Trade rows place()
		// writes on submission, so earlier entries in this same pass are
		// already counted against it.
		if i >= entryStart {
			if ok, reason := checkEntryFunding(auto, portfolio, riskSettings); !ok {
				applyEntryHalt(&auto, true, reason, now)
				break
			}
		}

		symbolCandles := universeCandles[target.Symbol]
		price, priceSource, barTS := referencePrice(symbolCandles, target.Symbol, now, syntheticCandles[target.Symbol])
		journal := models.StrategyDecision{
			ID: uuid.New(), UserID: auto.UserID, AutomationID: auto.ID,
			EngineKey: auto.Strategy.EngineKey, Mode: auto.Mode, Symbol: target.Symbol,
			TargetWeight: target.TargetWeight, TriggeredRule: target.TriggeredRule,
			Reason: target.Reason, ReferencePrice: price, BarTS: barTS,
			BarCount: len(symbolCandles), Features: featuresJSON(target.Features),
		}
		pending, pendingErr := unresolvedLiveOrder(auto.ID, target.Symbol)
		if pendingErr != nil || pending {
			journal.Outcome = "noop"
			if pendingErr != nil {
				journal.RiskReason = "unable to verify whether a previous live order is still pending; no new order was sent"
				s.logger.Error("live: could not verify prior order state; skipping new order",
					zap.String("automation_id", auto.ID.String()), zap.String("symbol", target.Symbol), zap.Error(pendingErr))
			} else {
				journal.RiskReason = "a previous broker order for this symbol is unresolved; waiting for reconciliation before sending another order"
			}
			recordDecision(journal)
			continue
		}

		signal := risk.Signal{
			Symbol: target.Symbol, PreliminaryWeight: target.TargetWeight,
			StopLossPrice: target.StopLossPrice, Reason: target.Reason, TriggeredRule: target.TriggeredRule,
		}
		req := risk.EvalRequest{
			Automation: auto, RiskSettings: riskSettings, Portfolio: portfolio,
			CurrentPositions: posMap, UniverseCandles: universeCandles, Now: now,
			Signal: signal, Suspended: suspended, SuspendReason: suspendReason,
		}

		// Every signal passes through the Risk Engine before it can become
		// a real order -- the exact same gate paper/live-sim automations go
		// through (see engine.go's tick()), never bypassed on the live
		// path. No code here calls broker.PlaceOrder except through the
		// result of this call.
		decision := risk.Validate(req, marketdata.NSESymbols)

		if !decision.Approved {
			journal.Outcome = "rejected"
			journal.RiskReason = decision.Reason
			recordDecision(journal)
			continue
		}
		if decision.FinalSide == "" || decision.FinalQty <= 0 {
			journal.Outcome = "noop"
			recordDecision(journal)
			continue
		}
		// This matters more here than anywhere else in the codebase: on this
		// path `price` decides the SIZE of an order that spends real money.
		// A synthetic price is a seeded random walk off a hardcoded 2024 base
		// price, so trading against one means a PRNG picked the quantity. The
		// tick-level data gate only proves the universe as a whole is
		// healthy; this is the per-symbol guard. See tradeablePrice.
		if !tradeablePrice(price, priceSource, barTS, now, target.Symbol) {
			journal.Outcome = "noop"
			journal.RiskReason = fmt.Sprintf(
				"no fresh real market price for %s (price source %q) -- refusing to size a real order against a synthetic or stale series",
				target.Symbol, priceSource)
			recordDecision(journal)
			s.logger.Warn("live: skipping order, no real market price for symbol",
				zap.String("automation_id", auto.ID.String()), zap.String("symbol", target.Symbol))
			continue
		}

		// A strategy-driven exit and this position's resting broker-side
		// protective stop (see placeProtectiveStop) must never both be live
		// at once -- if the stop triggered independently while this market
		// exit also went out, the position would be sold twice. Cancel the
		// stop first; if that can't be confirmed, defer the exit rather than
		// risk it, since liveState() re-reads the broker fresh every tick
		// and simply retries.
		if decision.FinalSide == "sell" {
			if !s.cancelProtectiveStop(ctx, b, session, auto, target.Symbol) {
				journal.Outcome = "noop"
				journal.RiskReason = "deferred exit: could not confirm the protective stop was cancelled first"
				recordDecision(journal)
				continue
			}
		}

		actedThisTick = true
		s.place(ctx, b, session, auto, conn, target, decision, price, universeSource, posMap, &journal, now)
	}

	updates := map[string]interface{}{"last_tick_at": now}
	if actedThisTick {
		updates["last_rebalance_at"] = now
	}
	database.DB.Model(&auto).Updates(updates)
}

// liveState builds the (CurrentPositions, Portfolio) inputs the Strategy
// and Risk Engines need, entirely from the broker and this automation's own
// order history -- see LiveRuntime's own doc comment for why no local
// Position/Portfolio table backs this. Positions are filtered to symbols
// THIS automation has ever placed an order for (via the local Order table,
// the same trackedSymbols pattern reconcile.go uses for the same reason) --
// a broker connection can carry other activity (manual trades, another
// automation), and this automation must not see or size against positions
// it didn't create.
func (s *LiveRuntime) liveState(ctx context.Context, b broker.Broker, session broker.Session, auto models.Automation) (map[string]models.Position, models.Portfolio, error) {
	tracked := liveTrackedSymbols(auto.ID)

	positions, err := b.Positions(ctx, session)
	if err != nil {
		return nil, models.Portfolio{}, fmt.Errorf("fetching broker positions: %w", err)
	}

	posMap := make(map[string]models.Position, len(positions))
	var equityValue float64
	for _, p := range positions {
		// The broker reports the real ticker (e.g. "GILT5YBEES"); tracked and
		// every other map in this package are keyed by this app's internal
		// asset-class Key ("GILT") -- see marketdata.KeyForFeedSymbol's doc
		// comment. Without this translation, an asset-class sleeve's broker
		// position would never match `tracked` and this automation would
		// treat a real, filled position as empty forever.
		symbol := marketdata.KeyForFeedSymbol(p.Symbol)
		if p.Qty == 0 || !tracked[symbol] {
			continue
		}
		posMap[symbol] = models.Position{Symbol: symbol, Qty: p.Qty, AvgCost: p.AvgPrice}
		ltp := p.LTP
		if ltp <= 0 {
			ltp = p.AvgPrice
		}
		equityValue += p.Qty * ltp
	}

	// CheckRiskBudget only reads req.Automation (Capital and ID) -- calling
	// it here just for the deployed-capital figure, ahead of the full
	// Validate() pipeline each target goes through later, is safe and
	// avoids reimplementing its Trade-scan logic a second time.
	_, remaining, _ := risk.CheckRiskBudget(risk.EvalRequest{Automation: auto})
	if remaining < 0 {
		remaining = 0
	}

	// Cash is the SMALLER of the automation's undeployed slice and the money
	// actually sitting at the broker. Using the slice alone (as this did
	// before) meant a live automation sized and gated against capital that
	// might not exist in the account at all -- the strategy and risk stages
	// would approve an order the broker then rejects for insufficient funds,
	// which is precisely the failure the funding gate exists to pre-empt. A
	// broker that can't report a balance (stub adapters, ErrNotImplemented)
	// falls back to the slice, i.e. the old behaviour, rather than blocking
	// the automation on a missing feature.
	cash := remaining
	if bal, err := b.Balance(ctx, session); err != nil {
		zap.L().Debug("live: broker balance unavailable, gating on the automation's capital slice only",
			zap.String("automation_id", auto.ID.String()), zap.Error(err))
	} else if bal.AvailableCash < cash {
		cash = bal.AvailableCash
	}
	if cash < 0 {
		cash = 0
	}

	return posMap, models.Portfolio{Cash: cash, EquityValue: equityValue}, nil
}

// suspend halts an automation that cannot safely continue, recording a
// reason the user can actually read. Used for conditions the automation
// can't resolve on its own (a deleted broker connection), as distinct from
// the funding halt, which lifts by itself once the balance recovers.
func (s *LiveRuntime) suspend(auto models.Automation, reason string) {
	if auto.Status == models.AutomationSuspended {
		return // already suspended; don't re-notify every tick
	}
	database.DB.Model(&models.Automation{}).Where("id = ?", auto.ID).
		Updates(map[string]any{"status": models.AutomationSuspended, "suspended_reason": reason})
	notify.Create(auto.UserID, "strategy_paused",
		fmt.Sprintf("%s: suspended", auto.Strategy.Name), reason, "")
}

// liveTrackedSymbols mirrors reconcile.go's trackedSymbols, scoped to one
// automation instead of one broker connection.
func liveTrackedSymbols(automationID uuid.UUID) map[string]bool {
	var symbols []string
	database.DB.Model(&models.Order{}).
		Where("automation_id = ?", automationID).
		Distinct().Pluck("symbol", &symbols)

	out := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		out[sym] = true
	}
	return out
}

// unresolvedLiveOrder blocks a new action for a symbol while a prior broker
// order still has a non-terminal or unknown local status. Reconciliation is
// the authority that resolves accepted submissions; when the DB or state is
// uncertain, the live engine must not infer that the order is finished.
func unresolvedLiveOrder(automationID uuid.UUID, symbol string) (bool, error) {
	if database.DB == nil {
		return false, fmt.Errorf("database unavailable while checking pending live orders")
	}
	terminal := []string{"rejected", "cancel", "cancelled", "canceled", "expired", "error", "traded", "filled", "complete", "completed", "executed"}
	var order models.Order
	// A normal resting protective stop is not an unresolved strategy order: it
	// must coexist with the position it protects. But an intent whose stop
	// submission may still be in flight (or whose outcome is unknown) must
	// block another action. Otherwise a new buy can increase exposure while
	// the prior entry has no confirmed protective coverage.
	err := database.DB.Where("automation_id = ? AND symbol = ? AND mode = ?", automationID, symbol, "live").
		Where("(purpose <> ? AND ((broker_order_id <> '' AND LOWER(status) NOT IN ?) OR LOWER(status) IN ?)) OR (purpose = ? AND LOWER(status) IN ?)",
			"protective_stop", terminal, []string{"submitting", "submission_unknown"}, "protective_stop",
			[]string{"protection_submitting", "protection_submission_unknown", "protection_resize_preflight", "protection_resize_submitting", "protection_resize_pending", "protection_resize_unknown"}).
		Order("created_at desc").First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load pending live order for %s: %w", symbol, err)
	}
	return true, nil
}

// createLiveOrderIntent persists a durable idempotency record before any
// external broker call. A collision means another attempt already owns this
// decision; a database error prevents the order from being sent.
func createLiveOrderIntent(order models.Order) (models.Order, bool, error) {
	if database.DB == nil {
		return models.Order{}, false, fmt.Errorf("database unavailable while persisting live order intent")
	}
	created := database.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&order)
	if created.Error != nil {
		return models.Order{}, false, fmt.Errorf("persist live order intent: %w", created.Error)
	}
	if created.RowsAffected > 0 {
		return order, true, nil
	}
	var existing models.Order
	if err := database.DB.Where("idempotency_key = ?", order.IdempotencyKey).First(&existing).Error; err != nil {
		return models.Order{}, false, fmt.Errorf("resolve duplicate live order intent: %w", err)
	}
	return existing, false, nil
}

// place submits one approved signal to the real broker and records the
// outcome. Mirrors engine.go's simulated fill recording as closely as the
// two paths' realities allow -- see the Trade-booking comment below for
// where they genuinely differ.
func (s *LiveRuntime) place(ctx context.Context, b broker.Broker, session broker.Session, auto models.Automation,
	conn models.BrokerConnection, target TargetPosition, decision risk.Decision, price float64,
	universeSource string, posMap map[string]models.Position, journal *models.StrategyDecision, now time.Time) {

	// The broker only knows the real NSE ticker (e.g. "GILT5YBEES"), never
	// this app's internal asset-class Key ("GILT") -- see
	// marketdata.ResolveFeedSymbol's doc comment. Everything else on this
	// path (Order.Symbol below, posMap, Trade.Symbol) deliberately keeps
	// using target.Symbol so this app's own bookkeeping stays keyed by the
	// stable internal Key regardless of which real fund backs it.
	orderReq := broker.OrderRequest{
		Symbol: marketdata.ResolveFeedSymbol(target.Symbol), Side: decision.FinalSide, Qty: decision.FinalQty,
		OrderType: "market", Product: "DELIVERY", AlgoID: decision.AlgoID,
	}
	idemKey := idempotencyKey("engine-live", auto.ID, target.Symbol, decision.FinalSide, now)
	riskEvalJSON, _ := json.Marshal(decision)

	order := models.Order{
		ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: "live",
		Symbol: target.Symbol, Side: decision.FinalSide, OrderType: "market", Qty: decision.FinalQty,
		StopPrice: target.StopLossPrice, AlgoID: decision.AlgoID, Status: "submitting", RiskEval: string(riskEvalJSON),
		BrokerConnectionID: &conn.ID, IdempotencyKey: idemKey,
	}
	order, created, err := createLiveOrderIntent(order)
	if err != nil {
		s.logger.Error("live: could not persist order intent; broker order was not sent",
			zap.String("automation_id", auto.ID.String()), zap.String("symbol", target.Symbol), zap.Error(err))
		journal.Outcome = "rejected"
		journal.RiskReason = "order intent could not be persisted; no broker order was sent"
		recordDecision(*journal)
		return
	}
	if !created {
		journal.Outcome = "noop"
		journal.RiskReason = "duplicate signal, durable order intent already exists"
		journal.OrderID = &order.ID
		recordDecision(*journal)
		return
	}

	result, err := b.PlaceOrder(ctx, session, orderReq)
	broker.RecordOrderPlaced(conn.Broker, err == nil)
	if err != nil {
		order.Status = "submission_unknown"
		order.Reason = err.Error()
		if saveErr := database.DB.Save(&order).Error; saveErr != nil {
			s.logger.Error("live: broker submission failed and intent state could not be updated", zap.Error(saveErr))
		}

		journal.Outcome = "uncertain"
		journal.RiskReason = "broker submission outcome uncertain: " + err.Error()
		journal.OrderID = &order.ID
		recordDecision(*journal)

		notify.Create(auto.UserID, "trade_rejected",
			fmt.Sprintf("Live order status needs review: %s %s", decision.FinalSide, target.Symbol),
			fmt.Sprintf("The broker call returned an error after FlowTrade persisted order intent. The outcome may be uncertain, so FlowTrade will block another order for this symbol until it is resolved. Check the broker order book. Error: %s", err.Error()), "")
		return
	}

	if result.BrokerOrderID == "" {
		order.Status = "submission_unknown"
		order.Reason = "broker accepted order request without returning an order ID"
		if saveErr := database.DB.Save(&order).Error; saveErr != nil {
			s.logger.Error("live: broker omitted order ID and unresolved state could not be saved", zap.String("order_id", order.ID.String()), zap.Error(saveErr))
		}
		notify.Create(auto.UserID, "trade_rejected",
			fmt.Sprintf("Live order status needs review: %s %s", decision.FinalSide, target.Symbol),
			"The broker response omitted its order ID. FlowTrade has blocked repeat orders for this symbol; check the broker order book manually.", "")
		journal.Outcome = "uncertain"
		journal.RiskReason = "broker response omitted order ID"
		journal.OrderID = &order.ID
		recordDecision(*journal)
		return
	}
	order.BrokerOrderID = result.BrokerOrderID
	order.Status = result.Status
	order.Reason = result.Reason
	if order.Status == "" {
		order.Status = "submitted"
	}
	if err := database.DB.Save(&order).Error; err != nil {
		s.logger.Error("live: broker accepted order but local acknowledgement could not be saved", zap.String("order_id", order.ID.String()), zap.Error(err))
		notify.Create(auto.UserID, "trade_rejected",
			fmt.Sprintf("Live order status needs review: %s %s", decision.FinalSide, target.Symbol),
			"The broker accepted the order but FlowTrade could not save its broker order ID. FlowTrade has blocked repeat orders for this symbol; check the broker order book manually.", "")
		journal.Outcome = "uncertain"
		journal.RiskReason = "broker accepted order but local acknowledgement could not be saved"
		journal.OrderID = &order.ID
		recordDecision(*journal)
		return
	}

	pos, isHeld := posMap[target.Symbol]
	var pnl float64
	if decision.FinalSide == "sell" && isHeld {
		// pos.AvgCost here is the BROKER's own reported average cost for
		// this symbol -- one connection can carry more than one of the
		// user's automations (or manual trades), and the broker reports one
		// blended position, not a per-automation lot. Correcting to this
		// automation's own attributed P&L for the same reason and via the
		// same reconstruction as engine.go's simulated fill path -- see
		// attributedRealizedPnL's doc comment.
		pnl = attributedRealizedPnL(auto.ID, target.Symbol, decision.FinalQty, price, (price-pos.AvgCost)*decision.FinalQty)
		// Same allocation adjustment engine.go's simulated fill path makes
		// -- see risk.CreditAutomationCapital's doc comment. Booked against
		// the same provisional (submission-price) PnL this Trade row
		// carries; see the doc comment further below on how reconciliation
		// corrects this row if the real fill differs.
		if err := risk.CreditAutomationCapital(auto.ID, pnl); err != nil {
			s.logger.Warn("failed to credit automation capital from realized P&L",
				zap.String("automation_id", auto.ID.String()), zap.Error(err))
		}
	}

	// Booked at submission, not confirmed fill: MO's placeorder confirms
	// ACCEPTANCE synchronously (result.Status, e.g. "submitted"), not
	// execution -- FilledQty/AvgPrice only become known later via the order
	// book (see internal/reconcile). Price here is the same reference
	// price the sizing decision used, explicitly labeled "broker_submitted"
	// so it reads as a provisional estimate rather than a confirmed fill.
	// This app's CheckRiskBudget (per-automation capital tracking) reads
	// Trade rows, so a live automation needs one to participate in that
	// same gate paper/live-sim automations already do -- see liveState.
	// Corrected later by reconcile.reconcileTrade against the broker's real
	// order book -- Order.Status, and this Trade row's own price/PnL if
	// the real fill differs, if the order never filled at all, or if only
	// PART of it filled before the rest was cancelled/rejected (see
	// reconcile.reconcilePartialFillThenCancelled).
	explanation, _ := json.Marshal(map[string]interface{}{
		"strategy":       auto.Strategy.Name,
		"reason":         genericTradeReason(auto.Strategy.Name, decision.FinalSide),
		"universeSource": universeSource,
		"brokerOrderId":  result.BrokerOrderID,
		"executionTs":    time.Now().Format(time.RFC3339),
	})
	database.DB.Create(&models.Trade{
		ID: uuid.New(), UserID: auto.UserID, OrderID: &order.ID, AutomationID: &auto.ID, Mode: "live",
		Symbol: target.Symbol, Side: decision.FinalSide, Qty: decision.FinalQty,
		Price: price, IntendedPrice: price, PriceSource: "broker_submitted", PnL: pnl,
		Explanation: string(explanation),
	})

	if decision.FinalSide == "buy" && target.StopLossPrice != nil && *target.StopLossPrice > 0 {
		s.placeProtectiveStop(ctx, b, session, auto, conn, order, target)
	}

	// Keep this tick's in-memory position view consistent for any later
	// target in the same tick (mirrors engine.go's simulated tick loop) --
	// the NEXT tick re-fetches from the broker regardless (see liveState),
	// this only avoids a same-tick sell-then-buy seeing stale numbers.
	if decision.FinalSide == "buy" {
		if isHeld {
			newQty := pos.Qty + decision.FinalQty
			newAvg := (pos.Qty*pos.AvgCost + decision.FinalQty*price) / newQty
			posMap[target.Symbol] = models.Position{Symbol: target.Symbol, Qty: newQty, AvgCost: newAvg}
		} else {
			posMap[target.Symbol] = models.Position{Symbol: target.Symbol, Qty: decision.FinalQty, AvgCost: price}
		}
	} else {
		newQty := pos.Qty - decision.FinalQty
		if newQty <= 0.0001 {
			delete(posMap, target.Symbol)
		} else {
			pos.Qty = newQty
			posMap[target.Symbol] = pos
		}
	}

	journal.Outcome = "filled"
	journal.OrderID = &order.ID
	recordDecision(*journal)

	title := fmt.Sprintf("Live: bought %.0f %s @ Rs.%.2f (submitted)", decision.FinalQty, target.Symbol, price)
	if decision.FinalSide == "sell" {
		title = fmt.Sprintf("Live: sold %.0f %s @ Rs.%.2f (submitted)", decision.FinalQty, target.Symbol, price)
	}
	notify.Create(auto.UserID, "trade_executed", title,
		fmt.Sprintf("%s -- broker order %s", genericTradeReason(auto.Strategy.Name, decision.FinalSide), result.BrokerOrderID), "")
}

// protectiveStopDoneStatuses treats anything NOT in this "known done" set as
// still resting -- the same conservative approach as
// api/handlers/order.go's terminalStatuses/isTerminalStatus and
// reconcile.go's didNotFillStatuses/filledStatuses, duplicated here rather
// than imported: this package doesn't otherwise depend on api/handlers, and
// importing internal/reconcile from internal/engine would invert the
// dependency direction reconcile already has on nothing in this package.
var protectiveStopDoneStatuses = map[string]bool{
	"rejected": true, "cancel": true, "cancelled": true, "canceled": true,
	"expired": true, "error": true, "traded": true, "filled": true,
	"complete": true, "completed": true, "executed": true,
}

// placeProtectiveStop submits a real broker-side STOPLOSS order guarding
// the position entry just bought -- what makes a live exit survive the app
// itself being down. Without it, every stop-loss is purely this process
// re-evaluating on its own next tick (see docs/legal/risk-disclosure.md's
// disclosure of exactly that). This closes the gap for a NEW position only;
// a position opened before this shipped has no retroactive protection.
//
// The stop quantity is read from the broker order book after submission and
// is limited to the confirmed filled quantity. The submission response alone
// is not evidence of a fill. If the broker cannot confirm a fill yet, do not
// submit a sell stop for the still-unfilled quantity; alert so the accepted
// entry can be checked and protected once it fills.
//
// Best-effort and non-blocking: a failed protective-stop placement does not
// roll back or reject the entry that already happened -- the position is
// real either way, and there's no code path to undo a broker fill. Logged
// at Error and notified loudly instead, since a filled entry with no
// resting stop is a live, real-money gap the user needs to know about
// immediately, not something silently retried.
//
// The STOPLOSS branch of the adapter this calls (resolveOrder in
// motilaloswal/trading.go) is NOT annotated "verified live" the way the
// plain MARKET branch is. FlowTrade's decision.AlgoID is a local audit ID
// and is deliberately not sent as MO's exchange-issued algoid. Do not trust
// this in production before a real sandbox order confirms stop-limit
// semantics and reconciliation behavior.
func (s *LiveRuntime) placeProtectiveStop(ctx context.Context, b broker.Broker, session broker.Session,
	auto models.Automation, conn models.BrokerConnection, entryOrder models.Order, target TargetPosition) {
	orders, err := b.OrderBook(ctx, session)
	if err != nil {
		s.logger.Error("live: entry was accepted but its fill could not be verified; protective stop was not submitted",
			zap.String("automation_id", auto.ID.String()), zap.String("symbol", target.Symbol),
			zap.String("entry_order_id", entryOrder.ID.String()), zap.Error(err))
		notify.Create(auto.UserID, "trade_rejected",
			fmt.Sprintf("Protective stop pending fill confirmation: %s", target.Symbol),
			fmt.Sprintf("The broker accepted your %.0f-share %s entry, but FlowTrade could not verify its filled quantity. No protective stop was sent because the unfilled remainder must not be sold. Check the broker order and position before relying on this automation.", entryOrder.Qty, target.Symbol), "")
		return
	}
	filledQty, fillErr := confirmedOrderFillQty(orders, entryOrder.BrokerOrderID, entryOrder.Qty)
	if fillErr != nil {
		s.logger.Error("live: entry was accepted but its fill quantity was not confirmed; protective stop was not submitted",
			zap.String("automation_id", auto.ID.String()), zap.String("symbol", target.Symbol),
			zap.String("entry_order_id", entryOrder.ID.String()), zap.Error(fillErr))
		notify.Create(auto.UserID, "trade_rejected",
			fmt.Sprintf("Protective stop pending fill confirmation: %s", target.Symbol),
			fmt.Sprintf("The broker accepted your %.0f-share %s entry, but FlowTrade could not verify a safe filled quantity (%s). No protective stop was sent. Check the broker order and position before relying on this automation.", entryOrder.Qty, target.Symbol, fillErr.Error()), "")
		return
	}

	stopPrice := *target.StopLossPrice
	stopOrder, submitted, err := protection.Ensure(ctx, b, session, conn, entryOrder, filledQty)
	if err != nil {
		s.logger.Error("live: entry filled but its protective stop could not be placed -- position is UNPROTECTED",
			zap.String("automation_id", auto.ID.String()), zap.String("symbol", target.Symbol),
			zap.String("entry_order_id", entryOrder.ID.String()), zap.Error(err))
		notify.Create(auto.UserID, "trade_rejected",
			fmt.Sprintf("Protective stop failed for %s -- position is unprotected", target.Symbol),
			fmt.Sprintf("Your %.0f %s just bought filled, but FlowTrade could not confirm a protective stop at the broker: %s. Check the broker order book and position manually before relying on this automation.",
				filledQty, target.Symbol, err.Error()), "")
		return
	}
	if submitted {
		notify.Create(auto.UserID, "trade_executed",
			fmt.Sprintf("Protective stop placed: %s @ Rs.%.2f", target.Symbol, stopPrice),
			fmt.Sprintf("%s -- broker order %s", auto.Strategy.Name, stopOrder.BrokerOrderID), "")
	}
}

// confirmedOrderFillQty extracts a safe quantity for a protective sell stop.
// A broker's synchronous place-order acknowledgement is not a fill; only a
// positive, finite quantity reported for the exact entry order can be covered.
func confirmedOrderFillQty(orders []broker.OrderResult, brokerOrderID string, submittedQty float64) (float64, error) {
	if brokerOrderID == "" || submittedQty <= 0 || math.IsNaN(submittedQty) || math.IsInf(submittedQty, 0) {
		return 0, fmt.Errorf("entry order identity or submitted quantity is invalid")
	}
	for _, order := range orders {
		if order.BrokerOrderID != brokerOrderID {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(order.Status))
		switch status {
		case "confirm", "partial", "traded", "filled", "complete", "completed", "executed", "cancel", "cancelled", "canceled":
		default:
			return 0, fmt.Errorf("entry order status %q does not confirm an executable fill", order.Status)
		}
		if order.FilledQty <= 0 || math.IsNaN(order.FilledQty) || math.IsInf(order.FilledQty, 0) {
			return 0, fmt.Errorf("broker reports no positive finite filled quantity")
		}
		if order.FilledQty > submittedQty {
			return 0, fmt.Errorf("broker filled quantity %.4f exceeds submitted quantity %.4f", order.FilledQty, submittedQty)
		}
		return order.FilledQty, nil
	}
	return 0, fmt.Errorf("entry order %s was not found in the broker order book", brokerOrderID)
}

// cancelProtectiveStop cancels every resting broker-side stop guarding auto's
// current position in symbol before a normal strategy exit is submitted.
// Returns false (meaning: skip this tick's exit, try again next tick) if any
// stop exists but its cancellation couldn't be confirmed -- see the comment
// at this function's call site for why deferring is safe here.
//
// Cancels ALL non-terminal protective_stop orders for this (automation,
// symbol), not just the most recently placed one. Scaling into a position --
// two buys, each carrying its own stop-loss via placeProtectiveStop -- leaves
// TWO resting stops at the broker. This used to select only the newest
// (ORDER BY created_at DESC, LIMIT 1 via First()), so a normal strategy exit
// cancelled one and left the other resting: an orphaned broker-side sell
// order against a position this same exit was about to close by market order
// too. If that orphan triggered on its own afterward, it's a naked short on
// a long-only platform, unattended.
func (s *LiveRuntime) cancelProtectiveStop(ctx context.Context, b broker.Broker, session broker.Session,
	auto models.Automation, symbol string) bool {

	var stops []models.Order
	if err := database.DB.Where("automation_id = ? AND symbol = ? AND purpose = ?", auto.ID, symbol, "protective_stop").
		Order("created_at desc").Find(&stops).Error; err != nil {
		s.logger.Warn("live: failed to load protective stops before strategy exit -- skipping this exit attempt to avoid an uncancelled stop",
			zap.String("automation_id", auto.ID.String()), zap.String("symbol", symbol), zap.Error(err))
		return false
	}

	allConfirmed := true
	// Fetched lazily and at most once per call, only if a cancel actually
	// fails -- the common case (cancel succeeds first try) never needs this
	// extra broker call. nil means "couldn't fetch" (fail safe: treat every
	// order as still resting rather than guess it's gone); a non-nil map
	// with a false membership result means the broker's CURRENT order book
	// genuinely doesn't list this order at all.
	var brokerOrderIDs map[string]bool
	orderBookFetched := false
	stillRestingAtBroker := func(brokerOrderID string) bool {
		if !orderBookFetched {
			orderBookFetched = true
			if brokerOrders, err := b.OrderBook(ctx, session); err == nil {
				brokerOrderIDs = make(map[string]bool, len(brokerOrders))
				for _, bo := range brokerOrders {
					brokerOrderIDs[bo.BrokerOrderID] = true
				}
			} else {
				s.logger.Warn("live: could not fetch the order book to check a stuck protective-stop cancel -- assuming it's still resting",
					zap.String("automation_id", auto.ID.String()), zap.String("symbol", symbol), zap.Error(err))
			}
		}
		if brokerOrderIDs == nil {
			return true
		}
		return brokerOrderIDs[brokerOrderID]
	}

	for _, stop := range stops {
		if protectiveStopDoneStatuses[strings.ToLower(stop.Status)] {
			continue // already resolved (filled/cancelled/etc) -- reconcile already accounted for it
		}
		if stop.BrokerOrderID == "" {
			continue
		}

		if err := b.CancelOrder(ctx, session, stop.BrokerOrderID); err != nil {
			// A cancel failure has two very different causes that, until
			// 2026-09-17, were treated identically: a genuinely stuck
			// broker-side cancel (worth retrying and alerting on), and an
			// order that has simply aged out of the broker's own order book
			// -- already resolved there one way or another, just no longer
			// listed, which makes every future cancel attempt fail FOREVER
			// since there's nothing left at the broker to cancel. The
			// second case was the actual root cause of the 2026-09-16 alert
			// storm (see the rate-limit fix's own commit for how that
			// symptom was first found): one protective stop had aged out of
			// MO's order book, so this retried and failed every tick for
			// the rest of the trading day with no way to ever self-heal.
			// Checking the order book here breaks that permanently-stuck
			// loop instead of just muting its alert.
			if !stillRestingAtBroker(stop.BrokerOrderID) {
				s.logger.Info("live: a protective stop's cancel failed but it's no longer in the broker's order book -- treating it as no longer resting and proceeding",
					zap.String("automation_id", auto.ID.String()), zap.String("symbol", symbol),
					zap.String("stop_order_id", stop.ID.String()), zap.Error(err))
				key := fmt.Sprintf("live-stop-aged-out-%s-%s", auto.ID, symbol)
				if allowed, _ := ratelimit.FixedWindowAllow(database.DB, key, 1, 15*time.Minute); allowed {
					notify.Create(auto.UserID, "trade_executed",
						fmt.Sprintf("A protective stop for %s had already left the broker's order book", symbol),
						"FlowTrade tried to cancel this position's protective stop before a strategy exit, but the broker no longer lists it as resting -- it likely already resolved there (filled or cancelled) before this app's records caught up. Proceeding with the exit since there's nothing left to conflict with; please verify this position and its stop in your broker's own app.", "")
				}
				continue // resolved as far as this function's job is concerned -- don't hold allConfirmed false for it
			}

			s.logger.Warn("live: could not cancel a protective stop before strategy exit -- skipping this exit attempt to avoid double-selling",
				zap.String("automation_id", auto.ID.String()), zap.String("symbol", symbol),
				zap.String("stop_order_id", stop.ID.String()), zap.Error(err))
			// Rate-limited, unlike a one-off rejection: this path retries
			// EVERY liveTickInterval (60s) for as long as the underlying
			// cancel keeps failing (a genuinely stuck broker session, not
			// just an aged-out order -- that case is handled above), and
			// until 2026-09-16 had no dedup at all: a persistent cancel
			// failure on one held position notified once a minute for the
			// rest of the trading day. Same 15-minute window/shape as
			// alertOnDataGateClosed and alertOnTickPanic -- one notification
			// per stuck (automation, symbol) per window, not one per tick.
			key := fmt.Sprintf("live-stop-cancel-failed-%s-%s", auto.ID, symbol)
			if allowed, _ := ratelimit.FixedWindowAllow(database.DB, key, 1, 15*time.Minute); allowed {
				notify.Create(auto.UserID, "trade_rejected",
					fmt.Sprintf("Couldn't cancel a protective stop for %s before exiting", symbol),
					"Your strategy wants to exit this position, but FlowTrade couldn't confirm every broker-side protective stop was cancelled first. Skipping this attempt rather than risking a double sell -- it will keep retrying.", "")
			}
			allConfirmed = false
			continue // still try to cancel any other resting stop rather than stopping at the first failure
		}
		database.DB.Model(&models.Order{}).Where("id = ?", stop.ID).Update("status", "cancelled")
	}
	return allConfirmed
}
