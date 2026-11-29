package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flowtrade/internal/database"
	"flowtrade/internal/ledger"
	"flowtrade/internal/marketdata"
	"flowtrade/internal/marketfeed"
	"flowtrade/internal/models"
	"flowtrade/internal/notify"
	"flowtrade/internal/ratelimit"
	"flowtrade/internal/risk"
	"flowtrade/internal/singleton"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// genericTradeReason is the customer-facing explanation for a filled
// order: which strategy, which direction, nothing else. The real,
// detailed target.Reason a strategy actually produced (which indicator,
// what threshold, what crossed what) still gets recorded in full on this
// automation's own models.StrategyDecision journal (see recordDecision) --
// an internal record no API currently exposes to anyone, customer or
// admin. Nothing about explainability is lost, only what reaches
// customer-visible Order.Reason, Trade.Explanation, in-app notifications,
// and emailed/downloadable reports -- all of which read from the SAME
// value written here, so genericizing it once at the point of creation
// fixes every one of those surfaces rather than needing each strategy's
// ~60-odd individual Reason strings redacted by hand.
func genericTradeReason(strategyName, side string) string {
	verb := "Buy"
	if side == "sell" {
		verb = "Sell"
	}
	return fmt.Sprintf("%s signal from %s.", verb, strategyName)
}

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
	s.logger.Info("Simulation runtime started")
}

// safeTick recovers a panic from one tick rather than leaving it to crash the
// whole process -- an unhandled panic in ANY goroutine terminates the entire
// Go program, not just this loop, and this runs every self-registered
// strategy (StrategyRegistry) unattended, for every user, every 8 seconds. A
// bad tick should cost one bad tick, not every user's API access and every
// other automation's trading along with it.
func (s *SimulationRuntime) safeTick() {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("simulation tick panicked, recovered", zap.Any("panic", r), zap.Stack("stack"))
			alertOnTickPanic("SimulationRuntime", r)
		}
	}()
	s.tick()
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

// intradayBarInterval mirrors handlers.executionPrice's own hardcoded
// preference (that function's doc comment explains why: during market hours
// the daily bar is a stale open-to-now aggregate while the intraday bar is
// minutes old) -- referencePrice below checks this same interval so an
// automated fill and a manual order for the same symbol at the same instant
// price against the same bar rather than two different ones.
const intradayBarInterval = "5min"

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
// buildUniverseCandles also reports which keys in the returned map were
// filled with GetAssetCandles' fabricated series rather than real stored
// bars -- see the asset-class loop below. referencePrice and priceLookup
// both need this: a candle series a strategy may use to compute a SIGNAL off
// of is not automatically a price that may SIZE OR FILL an order or mark a
// paper position's real P&L, and only the caller here knows which is which.
func buildUniverseCandles() (map[string][]marketdata.Candle, map[string]bool) {
	out := make(map[string][]marketdata.Candle, len(marketdata.NSESymbols)+len(marketdata.AssetClasses))
	synthetic := make(map[string]bool)

	// One batched query for the whole universe, not one per symbol -- see
	// marketfeed.LoadBarsForSymbols' own doc comment for why this stopped
	// being optional once the universe grew past ~500 symbols.
	tickers := make([]string, len(marketdata.NSESymbols))
	for i, sym := range marketdata.NSESymbols {
		tickers[i] = sym.Ticker
	}
	barsBySymbol, err := marketfeed.LoadBarsForSymbols(tickers, dailyBarInterval, 400)
	if err != nil {
		zap.L().Warn("engine: failed to batch-load stored bars for the universe", zap.Error(err))
	}

	var thin int
	for _, sym := range marketdata.NSESymbols {
		bars := barsBySymbol[sym.Ticker]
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
			synthetic[a.Key] = true
			continue
		}
		out[a.Key] = candlesFromBars(bars)
	}

	// Signal-only reference series (marketdata.ReferenceSeriesList) -- real
	// US index bars GlobalCueGap reads to know what happened overnight.
	//
	// NO synthetic fallback, unlike the asset-class loop directly above. That
	// loop tolerates one because its keys are fixed-weight portfolio sleeves,
	// where an empty leg silently zeroes out part of an allocation. A
	// reference series is the opposite case: it is an INPUT to a rule, never
	// a holding, so an absent one must make the strategy abstain rather than
	// hand it a random walk to infer a global market move from. Leaving the
	// key out of the map entirely is what produces that abstention -- see
	// GlobalCueGap's own handling of a missing/short series.
	for _, r := range marketdata.ReferenceSeriesList {
		bars, err := marketfeed.LoadBars(r.Key, dailyBarInterval, 400)
		if err != nil {
			zap.L().Debug("engine: failed to load stored bars for reference series",
				zap.String("reference", r.Key), zap.String("upstream", r.Upstream), zap.Error(err))
		}
		if len(bars) == 0 {
			continue
		}
		out[r.Key] = candlesFromBars(bars)
	}
	return out, synthetic
}

// PriceSourceStoredBar / PriceSourceSynthetic name where a fill price came
// from. Only the first is tradeable -- see referencePrice.
const (
	PriceSourceStoredBar = "stored_bar"
	PriceSourceSynthetic = "synthetic"
)

// referencePrice returns the price a decision should be evaluated and filled
// against: the most recent real price for the symbol.
//
// candles is the DAILY series buildUniverseCandles loaded for signal
// generation -- strategies deliberately reason over daily bars only (see
// pacing.go's header), and that stays unchanged here. But the FILL price is
// a separate question from the signal, and this used to answer it by
// reading the same daily candle: during market hours that is a stale
// open-to-now aggregate, while handlers.executionPrice (the manual-order
// path) prefers the freshest intraday bar. Two paths pricing the identical
// symbol at the identical instant differently, purely because of which one
// happened to trade it, made recorded fills and any slippage measured
// against them incomparable across the two. Checked first here, and only
// used when it's actually fresher than the daily candle already in hand --
// a stale or gapped intraday feed must not win over a genuinely newer daily
// close.
//
// Falls back to the synthetic price only when there's genuinely no real bar
// at all (asset-class proxies on a cold boot) -- this replaces
// marketdata.PriceAtAny for the execution path, since that helper is the
// synthetic GBM generator and a fill booked against it has a fabricated
// price. Reports which happened so callers can refuse to trade on it -- see
// tradeablePrice.
//
// candlesAreSynthetic must be true when `candles` itself came from
// buildUniverseCandles' thin-history fallback (marketdata.GetAssetCandles),
// not real stored bars -- see that function's synthetic return value. Without
// this, the branch below that trusts candles[n-1].Close as a real daily close
// would just as happily trust a fabricated one and label it
// PriceSourceStoredBar, which is exactly the label tradeablePrice treats as
// safe to size a real order against. The real-intraday-bar check just below
// is tried regardless -- a genuinely fresh intraday print is strictly better
// than either a synthetic OR a real-but-stale daily close, so a thin-history
// asset class with a working live feed still prices off the real feed, not
// off its own signal-only synthetic filler.
func referencePrice(candles []marketdata.Candle, symbol string, now time.Time, candlesAreSynthetic bool) (price float64, source string, barTS *time.Time) {
	var dailyTS time.Time
	if !candlesAreSynthetic {
		if n := len(candles); n > 0 {
			dailyTS = time.UnixMilli(candles[n-1].Ts).UTC()
		}
	}

	// The broker/feed only ever stores bars under the real ticker (e.g.
	// "GILT5YBEES"), never this app's internal asset-class Key ("GILT") --
	// see marketdata.ResolveFeedSymbol's doc comment. Without this, this
	// check can never find an intraday bar for the two asset classes whose
	// Key differs from their FeedSymbol, and always falls through to the
	// (possibly synthetic) daily candle below.
	if bars, err := marketfeed.LoadBars(marketdata.ResolveFeedSymbol(symbol), intradayBarInterval, 1); err == nil && len(bars) > 0 {
		if bar := bars[len(bars)-1]; bar.Close > 0 && bar.TS.After(dailyTS) {
			ts := bar.TS
			return bar.Close, PriceSourceStoredBar, &ts
		}
	}

	if !candlesAreSynthetic {
		if n := len(candles); n > 0 {
			last := candles[n-1]
			return last.Close, PriceSourceStoredBar, &dailyTS
		}
	}
	return marketdata.PriceAtAny(symbol, now.UnixMilli()), PriceSourceSynthetic, nil
}

// dataFreshnessGraceMinutes is how long after today's 09:15 IST open a bar
// dated a PRIOR trading day is still accepted as tradeable, before today's
// own first bar has necessarily landed yet. marketfeed.Collector's poll
// cadence tops out at MarketFeedMaxIntervalSeconds (30 minutes under a
// tight call budget, see internal/config) -- 45 leaves headroom above that
// so a single slow poll cycle right at the open isn't mistaken for an
// outage. Once this window has passed, only a bar dated TODAY (IST
// calendar date) counts as fresh.
const dataFreshnessGraceMinutes = 45

// maxStaleBarAge is the absolute outer bound on how old a "real" bar may
// be before tradeablePrice refuses it outright, regardless of the grace
// window above. 5 days comfortably covers a weekend plus one adjacent
// market holiday (see risk.IsMarketHoliday) without special-casing the
// calendar -- this exists specifically so dataFreshnessGraceMinutes'
// "not today, but it's early" allowance can never be satisfied by a bar
// that is actually days or weeks old, which is the literal failure mode
// this whole check exists to catch (a collector that has silently stopped
// updating).
const maxStaleBarAge = 5 * 24 * time.Hour

// barIsFresh reports whether a bar timestamped barTS counts as fresh at
// `now` -- dated today (IST calendar date), or dated the prior trading day
// and still within dataFreshnessGraceMinutes of today's open. Shared by
// tradeablePrice (the per-symbol, per-fill guard) and checkDataGate (the
// whole-universe, once-per-tick guard) so the two can't quietly define
// "fresh" two different ways. See tradeablePrice's own doc comment for why
// a flat age cutoff alone is wrong across the overnight gap.
//
// Doesn't itself enforce maxStaleBarAge -- callers needing that absolute
// ceiling combine it separately (tradeablePrice does, since a single stale
// symbol sizing a single order is the higher-stakes case; checkDataGate's
// whole-universe threshold has no comparable need, since a feed that's
// been dead long enough to matter fails FAR short of covering half the
// universe with even a same-day bar, let alone within the grace window).
func barIsFresh(barTS, now time.Time) bool {
	if istDate(barTS).Equal(istDate(now)) {
		return true
	}
	return minutesIntoSession(now) >= 0 && minutesIntoSession(now) < dataFreshnessGraceMinutes
}

// tradeablePrice reports whether a reference price may be acted on.
//
// A synthetic price is a seeded random walk anchored to a hardcoded 2024 base
// price. It is fine for keeping a chart from being blank on a cold boot and
// completely unfit to size an order against: quantity is notional/price, so
// an invented price produces an invented quantity, which on the live path is
// a real order for real money whose size was decided by a PRNG. The data gate
// (checkDataGate) only guarantees the universe as a WHOLE is healthy; an
// individual symbol can still be missing, and this is the per-symbol guard
// for that case.
//
// barTS additionally bounds how OLD an otherwise-real bar may be. Before
// this, a real stored bar was accepted at any age -- checkDataGate only
// proves that MOST of the universe still has *some* history, which stays
// true for months after a feed genuinely stops updating (the bar count
// never drops), so a dead collector previously meant silently filling
// every order against whatever real price happened to be stored last,
// however stale, with no symptom anywhere. barTS is nil only for a
// synthetic price (source != PriceSourceStoredBar already fails above in
// that case) or, if it's ever non-nil on a stored-bar price without a
// timestamp, that's a contract violation in referencePrice and is treated
// as "unknown age, refuse" rather than trusted.
//
// A bar dated TODAY (IST calendar date) always passes, at any time of day
// -- same-day intraday staleness (the collector merely running behind
// schedule during an otherwise-live session) is a materially smaller risk
// than the multi-day dead-feed case this exists to catch, and is out of
// scope here on purpose. A bar dated any earlier day passes only within
// dataFreshnessGraceMinutes of today's open (today's own first bar hasn't
// necessarily landed yet) and only if it's within maxStaleBarAge -- both
// conditions must hold, so the grace window can never be satisfied by a
// bar that is actually old, only by yesterday's genuinely-real close.
func tradeablePrice(price float64, source string, barTS *time.Time, now time.Time, symbol string) bool {
	if price <= 0 || source != PriceSourceStoredBar || barTS == nil {
		return false
	}
	age := now.Sub(*barTS)
	if age < 0 {
		return false
	}
	// Single-stock futures ride NSE's end-of-day F&O bhavcopy, which is only
	// published ~19:00 IST -- so a "-FUT" bar is NEVER same-IST-day fresh
	// during a session, and barIsFresh's "dated today" test can't apply. The
	// futures data gate (checkFuturesDataGate) does the universe-wide health
	// check; here we just bound how stale one contract's last settlement may
	// be. See marketfeed's futures pipeline.
	if marketdata.IsFuturesSymbol(symbol) {
		return age <= futuresMaxBarAge
	}
	if age > maxStaleBarAge {
		return false
	}
	return barIsFresh(*barTS, now)
}

// TradeablePrice exposes the same freshness rule used by automated live
// execution to other broker-order entry points. Exposure-increasing manual
// live orders must not make risk decisions from a stale stored close either.
func TradeablePrice(price float64, source string, barTS *time.Time, now time.Time, symbol string) bool {
	return tradeablePrice(price, source, barTS, now, symbol)
}

// priceLookup builds the symbol->price function the ledger and the risk
// engine's mark-to-market paths need, backed by the candles already loaded
// for this tick so it costs no extra queries.
//
// Returns 0 -- "no real price known" -- for anything buildUniverseCandles
// marked synthetic, same as a symbol missing from universeCandles entirely.
// ledger.revalue already treats 0 as "hold at cost" rather than marking to a
// fabricated number, and risk.CheckAndUpdateSuspension's drawdown calc reads
// this same function -- neither a paper account's equity curve nor its
// auto-suspension decision should be driven by a seeded random walk.
func priceLookup(universeCandles map[string][]marketdata.Candle, synthetic map[string]bool) func(string) float64 {
	return func(symbol string) float64 {
		if synthetic[symbol] {
			return 0
		}
		candles, ok := universeCandles[symbol]
		if !ok || len(candles) == 0 {
			return 0
		}
		return candles[len(candles)-1].Close
	}
}

// idempotencyKey builds a deterministic key for an engine-originated order.
// now is the tick's shared timestamp (set once at the top of tick(), see
// (*SimulationRuntime).tick), so two orders for the same
// automation+symbol+side within the same tick collide on this key by
// construction -- the ON CONFLICT DO NOTHING on Create() then makes the
// second one a no-op instead of a duplicate fill.
//
// Truncated to the calendar minute rather than keyed on now.UnixNano(): a
// nanosecond timestamp is unique to the tick that generated it, which is
// exactly wrong for cross-process/cross-retry dedupe -- the SAME process
// retrying after a crash gets a DIFFERENT nanosecond `now` on the retry, so
// the key never collides even when the underlying decision is the one this
// same automation already acted on moments earlier. This is defense in
// depth alongside internal/singleton's advisory lock (see tick()'s own
// guard above), which stops two REPLICAS from evaluating the same
// automation concurrently in the first place but can't by itself protect
// against a single replica retrying its own just-completed tick after a
// mid-tick crash and restart. Minute granularity loses no real dedupe
// power here:
// pacing.go's dueForEvaluation floors every automation to at least
// defaultMinDecisionMinutes (15) between evaluations, so two genuinely
// different decisions for the same automation+symbol+side are always more
// than a minute apart and still produce distinct keys. What collides now
// that didn't before is exactly the case that matters -- a retry of the
// SAME decision within the SAME minute, on this process or another one.
func idempotencyKey(scope string, automationID uuid.UUID, symbol, side string, now time.Time) string {
	return fmt.Sprintf("%s:%s:%s:%s:%d", scope, automationID, symbol, side, now.Truncate(time.Minute).Unix())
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
//
// Bar COUNT alone -- the only thing this checked before -- proves the
// universe has history, not that the feed is still ALIVE: a collector that
// silently stopped updating leaves every symbol's stored bar count exactly
// where it was, so this gate stayed open indefinitely through a real,
// multi-day outage. The second half of this function closes that gap by
// also requiring most of the universe's NEWEST bar to be fresh (see
// barIsFresh) -- the same half-of-universe threshold the count check uses,
// for the same "individual thin/stale symbols are normal, losing half at
// once is a broken feed" reasoning.
func checkDataGate(universeCandles map[string][]marketdata.Candle, now time.Time) (ok bool, reason string) {
	total := len(marketdata.NSESymbols)
	if total == 0 {
		return true, ""
	}

	usable, fresh := 0, 0
	for _, sym := range marketdata.NSESymbols {
		candles := universeCandles[sym.Ticker]
		if len(candles) < minCandlesForSignal {
			continue
		}
		usable++
		newest := time.UnixMilli(candles[len(candles)-1].Ts).UTC()
		if barIsFresh(newest, now) {
			fresh++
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
	if fresh*2 < total {
		return false, fmt.Sprintf(
			"only %d of %d symbols have a bar dated today (or yesterday within the post-open grace window) -- treating this as a stalled feed rather than a signal",
			fresh, total)
	}
	return true, ""
}

// alertOnDataGateClosed raises a platform-wide, critical OpsAlert the
// FIRST time checkDataGate closes DURING MARKET HOURS within a 15-minute
// window, then stays quiet for the rest of that window -- see
// alertOnTickPanic's identical ratelimit.FixedWindowAllow dedupe shape and
// reasoning, reused here for the same "don't flood the alerts table with
// one row per tick" concern (every 8s for SimulationRuntime).
//
// Gated on risk.IsMarketOpen, not just "the gate is closed": the data
// gate is checked every tick regardless of session state, and a closed
// gate OUTSIDE market hours is completely normal -- marketfeed.Collector
// only polls 09:15-15:30 IST, so every night and weekend the freshest bar
// is naturally hours or days old by the time this next runs, which is by
// design, not an outage. Alerting on that would page someone every single
// night. A closed gate WHILE the market should be open is the genuinely
// abnormal case this exists to catch.
func alertOnDataGateClosed(reason string, now time.Time) {
	open, _ := risk.IsMarketOpen(now)
	if !open {
		return
	}
	allowed, _ := ratelimit.FixedWindowAllow(database.DB, "opsalert-data-gate-closed", 1, 15*time.Minute)
	if !allowed {
		return
	}
	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityCritical, Source: models.AlertSourceDataFeed,
		Title: "Market-data feed closed the data gate during market hours",
		Body:  reason,
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		zap.L().Error("engine: failed to raise data-gate OpsAlert", zap.Error(err))
	}
}

// alertOnTickPanic raises a platform-wide, critical OpsAlert the FIRST
// time a named runtime's tick panics within a 15-minute window, then stays
// quiet for the rest of that window even if it panics again on the very
// next cycle -- reuses internal/ratelimit's shared Postgres counter as a
// dedupe gate (limit=1 per window), the same pattern
// handlers.alertOnEmailDeliveryFailure uses. Before this, a recovered
// panic (see (*SimulationRuntime).safeTick/(*LiveRuntime).safeTick) was
// ONLY a zap.Error log line -- something serious enough to crash a
// strategy or risk evaluation mid-tick had no symptom an operator would
// see without going looking for it.
func alertOnTickPanic(runtimeName string, r any) {
	allowed, _ := ratelimit.FixedWindowAllow(database.DB, "opsalert-tick-panic-"+runtimeName, 1, 15*time.Minute)
	if !allowed {
		return
	}
	alert := models.OpsAlert{
		ID: uuid.New(), Severity: models.AlertSeverityCritical, Source: models.AlertSourceEngineTickPanic,
		Title: runtimeName + " tick panicked and recovered",
		Body:  fmt.Sprintf("%v", r),
	}
	if err := database.DB.Create(&alert).Error; err != nil {
		zap.L().Error("engine: failed to raise tick-panic OpsAlert", zap.Error(err))
	}
}

func loadRiskSettings(userID uuid.UUID) (models.RiskSetting, error) {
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
	// Acquired before any other work this tick, including the automations
	// query below: a replica that doesn't hold this lock has nothing to do
	// this tick, so it shouldn't spend a DB round-trip finding that out.
	// See internal/singleton's own doc comment for why this is the fix for
	// running more than one replica of this process at once -- without it,
	// two replicas evaluate every automation and can each fill the same
	// signal independently.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	guard, ok := singleton.TryAcquire(ctx, database.DB, singleton.LockSimulationTick)
	if !ok {
		SimulationTickMetrics.recordLockMiss()
		return // another replica has this tick
	}
	defer guard.Release(ctx)

	// Recorded via defer so every return path below (the automations query
	// failing, the data/market gates closing, or a normal completion)
	// still reports -- see tickMetrics' own doc comment. automations is
	// captured by reference: whatever it holds at the time this actually
	// runs (possibly still nil, on an early return before the query below)
	// is what gets reported.
	tickStart := time.Now()
	var automations []models.Automation
	defer func() { SimulationTickMetrics.record(time.Since(tickStart), len(automations)) }()

	// status IN (running, suspended) rather than just running: a SUSPENDED
	// automation must keep being evaluated. Suspension is a drawdown circuit
	// breaker, and risk.Validate already blocks every new entry for a
	// suspended automation while letting exits through -- but only if the
	// automation is still ticking. Filtering it out of the loop entirely (the
	// previous behaviour) froze a drawn-down book with its stop-losses and
	// rebalance-outs disabled, turning the control that fires BECAUSE the
	// automation is losing money into the reason it can't stop losing it.
	// "paused" and "stopped" are genuine user-initiated halts and stay excluded.
	//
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
	// /cash for a live automation are never simulated locally"). paper
	// stays on this simulated path; only real-money "live" is LiveRuntime's
	// exclusively.
	if err := database.DB.Preload("Strategy").
		Where("status IN ? AND mode != ?",
			[]string{models.AutomationRunning, models.AutomationSuspended}, "live").
		Find(&automations).Error; err != nil {
		s.logger.Error("Failed to fetch running automations", zap.Error(err))
		return
	}

	universeCandles, syntheticCandles := buildUniverseCandles()
	now := time.Now()
	equityPriceOf := priceLookup(universeCandles, syntheticCandles)

	// Single-stock futures automations rank over a separate universe
	// (marketdata.FUTSymbols) with its own candle set and data gate. Built
	// once per tick, only when at least one futures automation is in this
	// batch -- ticks with none pay nothing. The shared paper Portfolio can
	// hold both equity and "-FUT" positions, so the ledger's price lookup
	// must resolve both (combinePriceOf).
	var futuresCandles map[string][]marketdata.Candle
	var futuresGateOK bool
	var futuresGateReason string
	var futuresGateChecked bool
	anyFutures := false
	for _, a := range automations {
		if a.InstrumentType == "futures" {
			anyFutures = true
			break
		}
	}
	if anyFutures {
		futuresCandles = buildFuturesUniverseCandles()
	}
	priceOf := combinePriceOf(equityPriceOf, func() func(string) float64 {
		if futuresCandles == nil {
			return nil
		}
		return futuresPriceOf(futuresCandles)
	}())

	// Per-timeframe candle sets are resampled from universeCandles lazily,
	// at most once per (timeframe, customDays) pair actually in use THIS
	// tick, and reused across every automation sharing that pair -- most
	// ticks only ever see "1day" (the default), which resolves to
	// universeCandles itself with no resampling work at all (see
	// ResampleForTimeframe). priceOf above deliberately stays on the raw
	// daily universeCandles regardless: a fill always executes at today's
	// real price, never a resampled weekly/monthly aggregate's close, the
	// same way trading off a weekly chart on a real platform still fills at
	// today's price.
	candlesByTimeframe := map[string]map[string][]marketdata.Candle{}
	candlesForTimeframe := func(timeframe string, customDays int) map[string][]marketdata.Candle {
		key := fmt.Sprintf("%s|%d", timeframe, customDays)
		if cached, ok := candlesByTimeframe[key]; ok {
			return cached
		}
		resampled := ResampleForTimeframe(universeCandles, timeframe, customDays)
		candlesByTimeframe[key] = resampled
		return resampled
	}

	// Resting manual orders are worked FIRST, and unconditionally -- before
	// the early return for "no automations", before the data and market
	// gates. A user's limit order must be able to trigger (and, after the
	// close, to expire) whether or not they happen to have any automation
	// deployed, which is exactly the case those gates and that early return
	// would otherwise skip. The worker applies its own market-open check for
	// fills; expiry is deliberately outside it.
	s.workRestingOrders(priceOf, now)

	if len(automations) == 0 {
		return
	}

	// Users whose equity should be snapshotted at the end of this tick --
	// a set, so a user running several automations is recorded once.
	snapshotUsers := make(map[uuid.UUID]struct{}, len(automations))

	// Data gate, checked before the market gate: if the feed is broken there's
	// nothing meaningful to evaluate, and letting strategies run on an empty
	// universe would liquidate live portfolios (see checkDataGate).
	if ok, reason := checkDataGate(universeCandles, now); !ok {
		ids := make([]uuid.UUID, len(automations))
		for i, a := range automations {
			ids[i] = a.ID
		}
		database.DB.Model(&models.Automation{}).Where("id IN ?", ids).Update("last_tick_at", now)
		s.logger.Warn("data gate closed, skipping tick", zap.String("reason", reason))
		alertOnDataGateClosed(reason, now)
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

		riskSettings, err := loadRiskSettings(auto.UserID)
		if err != nil {
			s.logger.Error("failed to load risk settings; skipping automation to fail closed", zap.String("automation_id", auto.ID.String()), zap.Error(err))
			continue
		}
		risk.ApplyRiskConfigOverrides(&riskSettings, auto.RiskConfig)

		// Section 12.2 Step 5's trigger, computed ONCE per automation per
		// tick (not once per signal) -- see internal/risk/gates.go. priceOf
		// lets it value the automation's open book, so the drawdown it
		// measures includes unrealized losses rather than only realized ones.
		suspended, suspendReason := risk.CheckAndUpdateSuspension(auto, riskSettings, priceOf)

		portfolio, err := loadOrCreatePortfolio(auto)
		if err != nil {
			s.logger.Error("failed to load/create portfolio", zap.Error(err))
			continue
		}

		// Mark the book to market BEFORE any risk check reads it. Every limit
		// in the engine is a percentage of portfolio value, and portfolio
		// value was previously cash plus COST BASIS -- a number that only
		// moved when something was traded. So the single-position cap, the
		// sector cap, the cash-reserve floor, the allocation ceiling and the
		// sizing model's equity base were all being computed against a
		// portfolio value that ignored every market move since the position
		// was opened.
		if err := ledger.Revalue(portfolio.ID, priceOf); err != nil {
			s.logger.Warn("failed to mark portfolio to market, evaluating against last known valuation",
				zap.String("portfolio_id", portfolio.ID.String()), zap.Error(err))
		} else if refreshed, err := reloadPortfolio(portfolio.ID); err == nil {
			portfolio = refreshed
		}

		// Funding gate, evaluated here -- right after the portfolio is fresh --
		// rather than after stratFn below, so its RESUME half actually fires.
		// Both early-returns further down (no rebalance due, no targets this
		// tick) used to skip straight past the old, later call site, which
		// left EntriesHaltedReason/-At stuck forever on an automation whose
		// strategy had nothing new to say: it was fully invested already, so
		// every evaluation after a deposit kept exiting before ever
		// re-checking whether funding had recovered. See checkEntryFunding
		// for the halt reasons and applyEntryHalt for why calling it on every
		// evaluation (not just a state change) is safe -- it only writes when
		// the halted/reason actually changes.
		entriesAllowed, haltReason := checkEntryFunding(auto, portfolio, riskSettings)
		applyEntryHalt(&auto, !entriesAllowed, haltReason, now)

		var positions []models.Position
		database.DB.Where("portfolio_id = ?", portfolio.ID).Find(&positions)
		posMap := make(map[string]models.Position, len(positions))
		for _, p := range positions {
			posMap[p.Symbol] = p
		}

		// Instrument split. A "futures" automation ranks over the continuous
		// "-FUT" universe, reads the futures candle map, is classified by the
		// Risk Engine against marketdata.FUTSymbols, and is subject to its own
		// data gate. Everything else is equity, exactly as before.
		isFutures := auto.InstrumentType == "futures"
		autoUniverseCandles := universeCandles
		riskUniverse := marketdata.NSESymbols
		if isFutures {
			if !futuresGateChecked {
				futuresGateOK, futuresGateReason = checkFuturesDataGate(futuresCandles, now)
				futuresGateChecked = true
			}
			if !futuresGateOK {
				database.DB.Model(&auto).Update("last_tick_at", now)
				s.logger.Debug("futures data gate closed, skipping automation",
					zap.String("automation_id", auto.ID.String()), zap.String("reason", futuresGateReason))
				continue
			}
			autoUniverseCandles = futuresCandles
			riskUniverse = marketdata.FUTSymbols
		}

		// The stocks this automation is allowed to consider, which is not the
		// same thing as the ones it will trade -- see ResolveUniverse. The
		// full index is still what's passed to the Risk Engine below, because
		// its sector/correlation checks must classify positions the user has
		// since removed from their watchlist, not silently exclude them.
		var universe []marketdata.Symbol
		var universeSource string
		if isFutures {
			universe, universeSource = ResolveFuturesUniverse(auto.UserID, auto.UniverseMode, automationSymbols(auto.Symbols))
		} else {
			universe, universeSource = ResolveUniverse(auto.UserID, auto.UniverseMode, automationSymbols(auto.Symbols))
		}

		autoCandles := candlesForTimeframe(auto.Timeframe, auto.CustomTimeframeDays)
		if isFutures {
			autoCandles = ResampleForTimeframe(autoUniverseCandles, auto.Timeframe, auto.CustomTimeframeDays)
		}
		ctx := StrategyContext{
			Universe:         universe,
			Candles:          autoCandles,
			CurrentPositions: posMap,
			Exitable:         exitableSymbols(auto.ID, posMap),
			Config:           cfg,
			Capital:          auto.Capital,
			Now:              now,
		}
		result := stratFn(ctx)

		// Per-lot forced stop-loss (added 2026-09-12) -- checked every tick
		// regardless of the strategy's own rebalance cadence or whether it
		// proposed anything at all this tick, since a safety stop must
		// never wait on a strategy's own pacing. See
		// risk.ForcedLotStopLossExits' doc comment; skipped entirely (nil)
		// when LotStopLossPct is 0/disabled, which is every automation that
		// hasn't opted in. ForcedLotTakeProfitExits (added 2026-09-21) is its
		// profit-side mirror -- same posture, opposite direction.
		stopLossExits := risk.ForcedLotStopLossExits(auto.ID, riskSettings, priceOf)
		for _, fe := range stopLossExits {
			if targetsSymbol(result.Targets, fe.Symbol) {
				continue // strategy already has its own opinion on this symbol this tick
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
				continue
			}
		}
		if len(result.Targets) == 0 {
			database.DB.Model(&auto).Update("last_tick_at", now)
			continue
		}

		// Exits first: cash they free is available to entries in the same
		// pass, and an exit must never lose its slot to an entry cap. See
		// orderTargets' own doc comment (funding.go) for why entries are
		// ALSO gated on !suspended -- the 2026-09-17 fix for a real
		// alert-storm bug, shared with live.go's identical call site.
		cooling := symbolsInCooldown(auto.ID, symbolCooldown(cfg), now)
		ordered, entryStart := orderTargets(result.Targets, posMap, entriesAllowed, suspended, cooling, maxNewEntries(cfg))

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
				UniverseCandles:  autoUniverseCandles,
				Now:              now,
				Signal:           signal,
				Suspended:        suspended,
				SuspendReason:    suspendReason,
			}

			// Every signal passes through the Risk Engine before it can
			// become an order -- this is the entire point of this
			// integration. engine.go performs no risk calculations itself.
			// For a futures signal risk.Validate resolves the exchange lot
			// via marketdata.LotSizeFor(Signal.Symbol) and floors the
			// quantity to a whole lot.
			decision := risk.Validate(req, riskUniverse)

			symbolCandles := autoUniverseCandles[target.Symbol]
			// No synthetic fallback for a "-FUT" series -- referencePrice
			// treats it as non-synthetic and either finds a real stored bar
			// or reports no tradeable price.
			price, priceSource, barTS := referencePrice(symbolCandles, target.Symbol, now, !isFutures && syntheticCandles[target.Symbol])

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

			// A synthetic price is a seeded random walk, not a market price --
			// filling against it would book a position whose size and P&L are
			// both fiction. Refuse rather than trade on it; the collector will
			// have real bars for this symbol shortly. See tradeablePrice.
			if !tradeablePrice(price, priceSource, barTS, now, target.Symbol) {
				journal.Outcome = "noop"
				journal.RiskReason = fmt.Sprintf(
					"no fresh real market price for %s yet (price source %q) -- skipping rather than trading against a synthetic or stale series",
					target.Symbol, priceSource)
				recordDecision(journal)
				continue
			}

			actedThisTick = true
			riskEvalJSON, _ := json.Marshal(decision)
			instrumentType := "equity"
			lotSize := 1.0
			if isFutures {
				instrumentType = "futures"
				lotSize = marketdata.LotSizeFor(target.Symbol)
			}
			order := models.Order{
				ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: auto.Mode,
				Symbol: target.Symbol, Side: decision.FinalSide, OrderType: "market", Qty: decision.FinalQty,
				InstrumentType: instrumentType, LotSize: lotSize,
				StopPrice: target.StopLossPrice, AlgoID: decision.AlgoID, Status: "filled",
				Reason: genericTradeReason(auto.Strategy.Name, decision.FinalSide), RiskEval: string(riskEvalJSON),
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

			// One atomic, row-locked transaction: position, cash, and the
			// marked-to-market valuation move together or not at all. This
			// replaces the hand-rolled read-modify-write that used to live
			// here, which raced with the manual-trade handler doing the same
			// thing to the same row -- see internal/ledger.
			fill, err := ledger.ApplyFill(ledger.Fill{
				UserID: auto.UserID, Mode: auto.Mode, Symbol: target.Symbol,
				Side: decision.FinalSide, Qty: decision.FinalQty, Price: price,
				InstrumentType: instrumentType, LotSize: lotSize,
				PriceOf: priceOf,
			})
			if err != nil {
				// The order row is already written; mark it rejected so the
				// order book doesn't claim a fill that never happened.
				database.DB.Model(&models.Order{}).Where("id = ?", order.ID).
					Updates(map[string]any{"status": "rejected", "reason": err.Error()})
				journal.Outcome = "rejected"
				journal.RiskReason = "ledger: " + err.Error()
				journal.OrderID = &order.ID
				recordDecision(journal)
				s.logger.Warn("failed to apply simulated fill",
					zap.String("automation_id", auto.ID.String()),
					zap.String("symbol", target.Symbol), zap.Error(err))
				continue
			}
			pnl := fill.RealizedPnL
			if decision.FinalSide == "sell" {
				// Correct the shared ledger's blended-cost figure to this
				// automation's own attributed P&L -- see
				// attributedRealizedPnL's doc comment.
				pnl = attributedRealizedPnL(auto.ID, target.Symbol, decision.FinalQty, price, pnl)
				// Move that attributed P&L into the automation's own
				// allocation -- see risk.CreditAutomationCapital's doc
				// comment for why this is a different number from
				// DeployedCapital and must not be confused with it.
				if err := risk.CreditAutomationCapital(auto.ID, pnl); err != nil {
					s.logger.Warn("failed to credit automation capital from realized P&L",
						zap.String("automation_id", auto.ID.String()), zap.Error(err))
				}
			}
			portfolio = fill.Portfolio
			if fill.PositionClosed {
				delete(posMap, target.Symbol)
			} else {
				posMap[target.Symbol] = fill.Position
			}

			explanation, _ := json.Marshal(map[string]interface{}{
				"strategy":       auto.Strategy.Name,
				"reason":         genericTradeReason(auto.Strategy.Name, decision.FinalSide),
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
				InstrumentType: instrumentType, LotSize: lotSize,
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
				genericTradeReason(auto.Strategy.Name, decision.FinalSide), string(meta))
		}

		updates := map[string]interface{}{"last_tick_at": now}
		if actedThisTick {
			updates["last_rebalance_at"] = now
		}
		database.DB.Model(&auto).Updates(updates)

		snapshotUsers[auto.UserID] = struct{}{}
	}

	// Equity snapshots, once per user per tick at most.
	//
	// This used to be `if rand.Float64() < 0.5` INSIDE the per-automation
	// loop, writing a row for every one of that user's portfolios each time
	// it fired. So a user running three automations got roughly 1.5 duplicate
	// snapshots per portfolio per tick and a user running none got nothing at
	// all -- the density of their own equity curve was a function of how many
	// automations they happened to be running, and the drawdown chart drawn
	// from it inherited that. Now it's deterministic and deduplicated, and
	// rate-limited by wall clock rather than chance.
	for userID := range snapshotUsers {
		snapshotEquity(userID, priceOf, now)
	}
}

// minSnapshotInterval is how often a portfolio's equity is recorded. The
// simulated runtime ticks every 8 seconds; at that rate an unthrottled
// snapshot would add ~10,800 rows per portfolio per trading day to a table
// whose only consumers are a chart and the drawdown baseline. Five minutes
// matches the collector's own intraday bar granularity, which is the finest
// resolution the underlying prices actually change at.
const minSnapshotInterval = 5 * time.Minute

// snapshotEquity records one equity point per portfolio for this user,
// skipping any portfolio already snapshotted within minSnapshotInterval.
func snapshotEquity(userID uuid.UUID, priceOf func(string) float64, now time.Time) {
	var portfolios []models.Portfolio
	if err := database.DB.Where("user_id = ?", userID).Find(&portfolios).Error; err != nil {
		return
	}

	for _, p := range portfolios {
		// Revalue first so the snapshot is a mark-to-market number. A
		// portfolio belonging to a mode with no automation running this tick
		// would otherwise be recorded at whatever valuation it last had.
		if err := ledger.Revalue(p.ID, priceOf); err == nil {
			if refreshed, err := reloadPortfolio(p.ID); err == nil {
				p = refreshed
			}
		}

		var last models.PortfolioHistory
		if err := database.DB.Where("user_id = ? AND mode = ?", userID, p.Mode).
			Order("ts desc").First(&last).Error; err == nil {
			if now.Sub(last.TS) < minSnapshotInterval {
				continue
			}
		}

		database.DB.Create(&models.PortfolioHistory{
			ID: uuid.New(), UserID: userID, Mode: p.Mode, Equity: p.TotalValue(), TS: now,
		})
	}
}

// reloadPortfolio re-reads a portfolio row after an out-of-band update (e.g.
// ledger.Revalue), so the in-memory copy the tick reasons about matches what
// was just written.
func reloadPortfolio(id uuid.UUID) (models.Portfolio, error) {
	var p models.Portfolio
	err := database.DB.First(&p, "id = ?", id).Error
	return p, err
}

// exitableSymbols is the set of symbols a strategy is allowed to CLOSE, as
// opposed to the universe it may open new positions in.
//
// The two are not the same set, and conflating them stranded positions. Every
// strategy's exit-cleanup loop was guarded by "is this symbol in my
// universe", and the universe is the user's watchlist (see ResolveUniverse).
// Remove a stock from the watchlist -- one unconfirmed click on a page framed
// as "the stocks you're tracking" -- and any open position in it instantly
// stopped being eligible for its own strategy's exit logic: no stop-loss, no
// rebalance-out, nothing. It sat there permanently, unmanaged and
// unmentioned.
//
// A symbol is exitable if the automation currently holds it, whether or not
// it is still in the universe. It is NOT enough to be held by the portfolio
// generally: positions are shared per (portfolio, symbol), so an automation
// must not liquidate a sleeve another automation opened. Membership is
// therefore intersected with the symbols this automation has itself traded.
func exitableSymbols(automationID uuid.UUID, held map[string]models.Position) map[string]bool {
	out := make(map[string]bool, len(held))
	if len(held) == 0 {
		return out
	}
	for symbol := range risk.HeldLots(automationID) {
		if _, stillHeld := held[symbol]; stillHeld {
			out[symbol] = true
		}
	}
	return out
}

// attributedRealizedPnL returns what THIS automation should be credited or
// blamed for on a sell, computed from its OWN reconstructed average buy
// price (risk.HeldLots) rather than whatever blended figure the caller
// already computed against a shared position.
//
// Positions are shared per (portfolio, symbol) by design (see this file's
// checkDataGate/exitableSymbols neighbors and CLAUDE.md's ledger-ownership
// note) -- a symbol two automations both hold is ONE row with one blended
// average cost. ledger.ApplyFill's RealizedPnL, and live.go's own
// broker-position-based calc, both compute a sell's P&L against that shared
// blended cost and the caller then stamps it onto a Trade tagged with
// whichever automation happens to be selling -- attributing gains or losses
// to an automation regardless of whether ITS OWN buys are what actually
// built the cost basis being closed. HeldLots already exists to reconstruct
// one automation's own lots from its own trade history for exactly this
// kind of per-automation accounting (the risk budget and drawdown checks
// already rely on it); this applies that same reconstruction to the number
// that ends up on the Trade row.
//
// Called BEFORE this sell's own Trade row is inserted, so HeldLots' query
// over automation_id's trade history reflects every PRIOR trade only, never
// double-counting the sell being recorded right now.
//
// Falls back to `fallback` (the caller's own blended figure) when this
// automation has no lot on file for the symbol -- shouldn't happen given the
// exitable-symbols/liveTrackedSymbols guards upstream, but degrading to the
// previous behavior is safer than fabricating a number from nothing.
func attributedRealizedPnL(automationID uuid.UUID, symbol string, qty, price, fallback float64) float64 {
	lot, held := risk.HeldLots(automationID)[symbol]
	if !held || lot.Qty <= 0 {
		return fallback
	}
	return (price - lot.AvgBuyPrice) * qty
}
