package database

import (
	"encoding/json"
	"flowtrade/internal/models"

	"go.uber.org/zap"
)

// seedStrategy describes one of the thirty-three marketplace strategies for the
// initial DB seed. Config carries every user-tunable parameter the engine
// (internal/engine/strategies.go) actually reads -- nothing here is
// decorative. Stats is deliberately left as {"backtest_status":"pending"}
// rather than a fabricated CAGR/Sharpe/MaxDD: a real backtest engine
// (internal/backtest) exists and populates this field for real once someone
// runs it against the default universe (see backtest.go's handler), but the
// seed itself never hand-types a placeholder performance figure onto a
// marketplace card.
type seedStrategy struct {
	Name            string
	EngineKey       string
	Category        string
	Description     string
	LongDescription string
	Config          map[string]interface{}
	RiskLevel       string
	HoldingPeriod   string
	MinCapital      float64
	// DataQuality is models.DataQualityReal unless the strategy's inputs
	// include generated data. Empty means real. See
	// models.Strategy.DataQuality -- a "simulated_fundamentals" strategy is
	// refused in any mode but paper.
	DataQuality string
	// StartPrivate seeds this strategy with IsPublic=false on first creation
	// -- for a strategy that's real, tested code but has zero LIVE trade
	// history yet (see e.g. flowtrade_conviction_breakout_new_strategy and
	// flowtrade_strategy_hunt memories, 2026-09-14) and should earn a real
	// paper-trading track record before ordinary users can find and deploy
	// it. Only affects the row's state on CREATE -- an existing row's
	// is_public is never touched by re-seeding (see the update branch
	// below), so flipping this later does nothing; unhide via a direct
	// admin action instead. Every strategy before this field existed
	// defaults to false here (zero value) but that's moot: they all already
	// have rows, so this only ever applies to a strategy seeded for the
	// first time from here on.
	StartPrivate bool
}

var seedStrategies = []seedStrategy{
	{
		Name:            "Momentum Rotation",
		EngineKey:       "momentum_12_1",
		Category:        "Momentum",
		Description:     "Buys the market's current leaders, rotates out when they lose their edge.",
		LongDescription: "Continually identifies which stocks are already leading the market and holds them, rotating out the moment they start losing ground to the rest of the field. Performs best when strength tends to persist, and gives back more in choppy, directionless markets. Rebalances periodically rather than reacting to every daily move.",
		Config: map[string]interface{}{
			"holdings": 8, "trendFilter": true, "maxSingleWeight": 0.20, "rebalanceMinutes": 43200,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Trend Guardian",
		EngineKey:       "trend_200sma",
		Category:        "Trend Following",
		Description:     "Stays invested while the market trends up, steps aside when it turns down.",
		LongDescription: "A long-term trend-timing approach: stays fully invested in the broad domestic market while the underlying trend is intact, and moves to a defensive/cash position once that trend breaks down. Designed to sit out prolonged downturns rather than ride them out, at the cost of lagging a market that whipsaws sideways.",
		Config: map[string]interface{}{
			"smaLength": 200, "rebalanceMinutes": 43200,
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "Quick Rebound",
		EngineKey:       "rsi2_mean_reversion",
		Category:        "Mean Reversion",
		Description:     "Buys sharp, short-lived dips in stocks that are otherwise trending up.",
		LongDescription: "Looks for sudden, short-lived pullbacks in stocks whose longer-term trend is still intact, buying the dip and exiting once the bounce plays out. A high-frequency approach by design -- it trades often, so transaction costs and taxes matter more here than for a strategy that holds for months. Review the cost impact before activating.",
		Config: map[string]interface{}{
			"rsiEntry": 10, "rsiExit": 70, "positionSize": 0.08, "maxPositions": 6,
		},
		RiskLevel: "medium", HoldingPeriod: "intraday", MinCapital: 5000,
	},
	{
		Name:            "Breakout Rider",
		EngineKey:       "donchian_breakout",
		Category:        "Breakout",
		Description:     "Buys new highs, cuts losses fast, lets winners run.",
		LongDescription: "Buys stocks pushing to fresh highs and gets out quickly if the move fails, using a volatility-based stop rather than a fixed price level. Position sizing accounts for how far away that stop sits -- a tighter setup gets a larger position, a wider one gets smaller; see your account risk settings for the risk-per-trade percentage this uses. Historically wins on a minority of trades but the winners run large enough to carry the rest -- read that trade-off before activating.",
		Config: map[string]interface{}{
			"entryChannel": 20, "exitChannel": 10, "atrStopMultiple": 2.0, "maxSingleWeight": 0.15, "sizingModel": "atr",
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Magic Formula",
		EngineKey:       "magic_formula",
		Category:        "Value",
		Description:     "Buys statistically cheap businesses that are also good at making money.",
		LongDescription: "Ranks businesses on how cheap they are relative to their own earnings power and how efficiently they turn capital into profit, buying the best-ranked combination and rebalancing annually. PAPER MODE ONLY: the financial-statement data this strategy ranks on is generated for demonstration purposes, not sourced from real company filings -- it must not be used to allocate real money until a live fundamentals feed is connected.",
		Config: map[string]interface{}{
			"holdings": 10, "rebalanceMinutes": 525600,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 5000,
		DataQuality: models.DataQualitySimulatedFundamentals,
	},
	{
		Name:            "Quality Value Screen",
		EngineKey:       "piotroski_fscore",
		Category:        "Quality",
		Description:     "Buys cheap stocks that are provably getting healthier, not just cheap.",
		LongDescription: "Within the cheapest segment of the market by valuation, screens further for businesses showing real signs of financial improvement -- not just a low price, evidence the company itself is getting healthier. PAPER MODE ONLY: the financial-health inputs are generated for demonstration purposes, not sourced from real filings -- it must not be used to allocate real money until a live fundamentals feed is connected.",
		Config: map[string]interface{}{
			"minFScore": 8, "rebalanceMinutes": 525600,
		},
		RiskLevel: "medium-high", HoldingPeriod: "position", MinCapital: 5000,
		DataQuality: models.DataQualitySimulatedFundamentals,
	},
	{
		Name:            "Sector Leader Rotation",
		EngineKey:       "sector_rotation",
		Category:        "Sector Rotation",
		Description:     "Holds the market's 2-3 strongest sectors, rotates out when leadership changes.",
		LongDescription: "Continually tracks which sectors of the market are leading and holds a concentrated position in the strongest ones, spread across their constituent stocks, rotating out as leadership shifts elsewhere. Works best when sector trends persist for a while; loses its edge in markets where leadership changes hands too quickly to capture.",
		Config: map[string]interface{}{
			"sectorsHeld": 3, "rebalanceMinutes": 43200,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Calm Compounder",
		EngineKey:       "low_volatility",
		Category:        "Volatility",
		Description:     "Holds the market's steadiest large-caps, built for smoother returns, not the fastest ones.",
		LongDescription: "Holds the calmest, steadiest names in the tracked universe rather than the fastest-moving ones, sized so the shakier holdings get smaller positions and the steadier ones get larger. Built to compound quietly with a smoother ride, not to chase the biggest gains -- it will typically lag in a sharp bull run and hold up better in a rough one.",
		Config: map[string]interface{}{
			"holdings": 10, "inverseVolWeighting": true, "rebalanceMinutes": 131040, "sizingModel": "fixed_fractional",
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "Dual Momentum Allocator",
		EngineKey:       "dual_momentum_gem",
		Category:        "ETF Rotation",
		Description:     "Holds whichever market is winning, and steps entirely to safety when nothing is.",
		LongDescription: "Compares how domestic and international equity markets have been performing and holds whichever currently has the upper hand, moving entirely into a safety asset if neither market is convincingly beating cash. A built-in switch designed to sidestep prolonged downturns in both markets at once.",
		Config: map[string]interface{}{
			"rebalanceMinutes": 43200,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "All-Weather Core",
		EngineKey:       "permanent_portfolio",
		Category:        "Portfolio Allocation",
		Description:     "One-quarter each in stocks, bonds, gold, and cash; rebalanced automatically, built to handle any economic season.",
		LongDescription: "A fixed, equal split across domestic equity, long-duration government bonds, gold, and cash, automatically rebalanced back to target whenever any one piece drifts too far from its share. No market timing or stock-picking involved -- the entire approach is choosing not to guess.",
		Config: map[string]interface{}{
			"rebalanceBandPct": 5.0, "rebalanceMinutes": 131040,
		},
		RiskLevel: "very-low", HoldingPeriod: "position", MinCapital: 5000,
	},
	// -------------------------------------------------------------------
	// Second batch (11-20). All price/volume-based, deliberately -- see
	// internal/engine/strategies2.go's package doc comment for why none
	// of these touch marketdata.FundamentalsMap (it's simulated data).
	// -------------------------------------------------------------------
	{
		Name:            "Golden Crossover",
		EngineKey:       "golden_cross_50_200",
		Category:        "Trend Following",
		Description:     "Buys stocks whose trend has just turned decisively upward, using one of the oldest and most widely trusted trend-confirmation signals in trading.",
		LongDescription: "Enters once a stock's trend has clearly turned upward and exits on the equivalent reversal, applied individually across the tracked universe rather than to a single index. A confirmation-style signal -- it trades later than a raw breakout would, trading some speed for fewer false starts.",
		Config: map[string]interface{}{
			"fastLength": 50, "slowLength": 200, "positionSize": 0.10, "rebalanceMinutes": 1440,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "Momentum Shift",
		EngineKey:       "macd_crossover",
		Category:        "Momentum",
		Description:     "Buys stocks the moment their underlying momentum turns upward, reacting to a shift in the rate of change rather than price alone.",
		LongDescription: "Reacts to a change in the RATE at which a stock's price is moving, rather than its price level or a simple moving-average relationship -- which means it can signal earlier than a plain trend-following crossover on the same stock, at the cost of reacting to more short-lived wobbles too.",
		Config: map[string]interface{}{
			"fastPeriod": 12, "slowPeriod": 26, "signalPeriod": 9, "positionSize": 0.10, "rebalanceMinutes": 1440,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Band Snapback",
		EngineKey:       "bollinger_mean_reversion",
		Category:        "Mean Reversion",
		Description:     "Buys a statistically stretched dip in stocks that are otherwise still trending up.",
		LongDescription: "Buys a stock after an unusually sharp short-term pullback, but only while its longer-term trend remains intact, exiting once the bounce plays out. What counts as 'stretched' scales with each stock's own typical volatility, rather than using one fixed threshold for every stock.",
		Config: map[string]interface{}{
			"period": 20, "stdDev": 2.0, "positionSize": 0.08, "maxPositions": 6, "trendFilterLength": 50,
		},
		RiskLevel: "medium", HoldingPeriod: "intraday", MinCapital: 5000,
	},
	{
		Name:            "New High Club",
		EngineKey:       "fifty_two_week_high",
		Category:        "Momentum",
		Description:     "Buys stocks trading near a fresh high-water mark -- strength close to a new high has tended to keep going, not reverse.",
		LongDescription: "Buys any stock trading close to its own recent high-water mark rather than ranking stocks against each other by how far they've already run -- every name that clears the bar is bought, not just the single best performer. Exits once a stock has fallen meaningfully away from that high again.",
		Config: map[string]interface{}{
			"lookbackDays": 252, "entryWithinPct": 5.0, "exitBelowPct": 15.0, "positionSize": 0.10, "maxPositions": 8, "rebalanceMinutes": 43200,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Triple Trend Confirm",
		EngineKey:       "triple_ma_alignment",
		Category:        "Trend Following",
		Description:     "Only buys once multiple independent trend readings all agree -- a slower, more heavily confirmed entry than a single signal would give.",
		LongDescription: "Requires several independent measures of trend direction to all agree before entering, a much stricter confirmation filter than relying on any single signal. Trades less often and enters later than a simpler trend approach, in exchange for filtering out more false starts.",
		Config: map[string]interface{}{
			"shortLength": 10, "midLength": 30, "longLength": 100, "positionSize": 0.10, "rebalanceMinutes": 1440,
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "Contrarian Rotation",
		EngineKey:       "short_term_reversal",
		Category:        "Mean Reversion",
		Description:     "Buys this week's worst performers across the universe, betting on a short-term bounce.",
		LongDescription: "Takes the opposite side of very recent, short-horizon weakness -- buying names that have lagged badly over a short recent stretch, on the view that sharp short-term drops tend to partially reverse. No trend filter at all, so it will also catch names in genuine, deeper trouble; a purely contrarian, high-turnover approach.",
		Config: map[string]interface{}{
			"lookbackDays": 5, "holdings": 6, "minHistory": 260, "rebalanceMinutes": 10080,
		},
		RiskLevel: "high", HoldingPeriod: "intraday", MinCapital: 5000,
	},
	{
		Name:            "Volatility Throttle",
		EngineKey:       "volatility_targeted_allocation",
		Category:        "Volatility",
		Description:     "Holds more equity when markets are calm, less when they're turbulent -- exposure scales with risk, not a fixed split.",
		LongDescription: "Continuously adjusts how much of the portfolio sits in equity versus cash based on how turbulent the market currently is -- more exposure in calm conditions, less as things get choppier, scaled smoothly rather than as an on/off switch.",
		Config: map[string]interface{}{
			"targetVolPct": 15.0, "volLookbackDays": 20, "maxEquityWeight": 1.0, "rebalanceMinutes": 10080,
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "Volatility Breakout",
		EngineKey:       "atr_channel_breakout",
		Category:        "Breakout",
		Description:     "Buys a breakout above a volatility-adjusted range, rather than a fixed price band.",
		LongDescription: "Buys once price clears a range that widens or narrows with the stock's own recent volatility, rather than a fixed price level -- so what counts as a breakout adjusts to how wild the stock has been trading lately, not just its highest recent print.",
		Config: map[string]interface{}{
			"smaLength": 20, "atrLength": 20, "atrMultiple": 2.0, "positionSize": 0.10, "sizingModel": "atr",
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Hot Streak",
		EngineKey:       "consecutive_up_streak",
		Category:        "Momentum",
		Description:     "Buys stocks showing a clear burst of short-term momentum within an already-established uptrend.",
		LongDescription: "Looks for a short, sharp burst of momentum in stocks that are already in a longer-term uptrend, entering while that burst is underway and exiting the moment it stalls. A pure short-horizon momentum signal, distinct from anything based on price level or a moving-average relationship.",
		Config: map[string]interface{}{
			"minStreakDays": 4, "positionSize": 0.08, "maxPositions": 6, "trendFilterLength": 100,
		},
		RiskLevel: "high", HoldingPeriod: "intraday", MinCapital: 5000,
	},
	{
		Name:            "Confirmed Breakout",
		EngineKey:       "volume_confirmed_breakout",
		Category:        "Breakout",
		Description:     "Buys new highs, but only when trading volume backs up the move -- skips breakouts nobody shows up for.",
		LongDescription: "Buys stocks pushing to a fresh high, but only when the move is accompanied by real trading participation, not thin volume -- a classical filter against breakouts that fail because nobody actually showed up to buy.",
		Config: map[string]interface{}{
			"breakoutLength": 20, "volumeMultiple": 1.5, "exitLength": 10, "positionSize": 0.10,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	// -------------------------------------------------------------------
	// Third batch (21-22). Built from an actual research pass (30y of
	// Yahoo-sourced GC=F/SI=F, cross-checked against real GOLDBEES/
	// SILVERBEES history) rather than assumed technique -- see
	// internal/engine/gold_silver_vol_target.go's package doc comment for
	// what was tried, what didn't hold up (binary trend filters, gold/silver
	// ratio rotation), and what did (volatility targeting).
	// -------------------------------------------------------------------
	{
		Name:            "Gold Vol-Target",
		EngineKey:       "gold_vol_target",
		Category:        "Volatility",
		Description:     "Holds more gold when it's calm, less when it's turbulent -- no leverage, the rest sits in cash.",
		LongDescription: "Adjusts long-only gold exposure based on how turbulent the metal has recently been trading, scaling down in choppy stretches and back up once things settle -- never using leverage, with the unallocated portion sitting in cash. Tested against 26 years of real gold price history across five separate multi-year market regimes rather than a single window, and came out ahead of simply buying and holding gold outright on both return-for-risk and worst-case drawdown.",
		Config: map[string]interface{}{
			"targetVolPct": 13.0, "volLookbackDays": 60, "maxWeight": 1.0, "rebalanceBandPct": 7.5, "rebalanceMinutes": 10080,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 5000,
	},
	{
		Name:            "Silver Vol-Target",
		EngineKey:       "silver_vol_target",
		Category:        "Volatility",
		Description:     "Same volatility-targeting mechanism as Gold Vol-Target, tuned to silver's naturally higher, spikier volatility.",
		LongDescription: "Same approach as Gold Vol-Target, tuned to silver's naturally higher and spikier volatility. Modestly improves on simply buying and holding silver on a return-for-risk basis, but silver's own sharp, fast crashes (a single-session double-digit drop is on record, and a multi-day plunge of similar size happened as recently as early 2026) mean the worst-case drawdown stays large regardless -- no version of this approach changes that. Size an allocation here smaller than gold, or skip it, if that isn't a drawdown you're comfortable holding through.",
		Config: map[string]interface{}{
			"targetVolPct": 22.0, "volLookbackDays": 60, "maxWeight": 1.0, "rebalanceBandPct": 7.5, "rebalanceMinutes": 10080,
		},
		RiskLevel: "high", HoldingPeriod: "position", MinCapital: 5000,
	},
	// -------------------------------------------------------------------
	// Fourth batch (23-25) -- session-timed strategies. Unlike everything
	// above, these care what TIME of day it is, not just what the price
	// series says. See internal/engine/session_strategies.go's header for
	// the execution constraint that bounds all three: the engine can only
	// act 09:15-15:30 IST, so neither the 09:00-09:15 pre-open auction nor
	// the 15:40-16:00 post-close session is reachable, and each strategy
	// works around that differently. Every LongDescription below states its
	// own version of that limit -- a user deciding whether to deploy one of
	// these needs to know it before they click, not after.
	// -------------------------------------------------------------------
	{
		Name:            "Pre-Open Gap Fade",
		EngineKey:       "preopen_gap_fade",
		Category:        "Mean Reversion",
		Description:     "Buys stocks that the pre-open auction priced sharply below yesterday's close, once they start recovering.",
		LongDescription: "NSE's pre-open auction sets each day's opening price before continuous trading begins, so an unusually large gap down at that price is a real, considered move -- not just noise. This looks for exactly that kind of gap, waits for confirmation that selling has actually stopped before entering, and only holds while the stock remains in a solid longer-term uptrend. It targets closing the gap itself, with a tight stop and a hard flatten before the session ends -- it never holds overnight. TWO LIMITS TO KNOW: this app cannot place orders during the pre-open auction itself, so it reacts to what that auction produced rather than participating directly in it; and it only trades gaps DOWN, since fading a gap up would mean shorting, which this platform does not do.",
		Config: map[string]interface{}{
			"minGapDownPct": 0.75, "maxGapDownPct": 3.0,
			"entryFromMinutes": 30, "entryToMinutes": 75, "flattenAfterMinutes": 355,
			"stopBelowOpenPct": 1.0, "positionSize": 0.08, "maxPositions": 4,
			"trendFilterLength": 100, "sizingModel": "atr",
			// 5 rather than the 15-minute default: the entry window is only
			// 45 minutes wide, and a 15-minute floor would give it three
			// chances to see a setup that resolves in minutes.
			"minDecisionMinutes": 5,
			// The default 60-minute symbol cooldown would block a re-entry
			// after a stop-out, which is fine, but it also outlives the whole
			// trade. 0 lets the strategy's own rules govern instead.
			"symbolCooldownMinutes": 0,
		},
		RiskLevel: "high", HoldingPeriod: "intraday", MinCapital: 200000,
	},
	{
		Name:            "Overnight Drift",
		EngineKey:       "overnight_drift",
		Category:        "Session Timing",
		Description:     "Holds the Nifty index only across the overnight gap -- in near the close, out near the next open, flat all day.",
		LongDescription: "A well-documented pattern in Indian and global equity markets: returns have tended to accrue while the market is closed rather than during the trading session itself, with the usual explanation being that major news lands overnight and holding across that gap is compensated risk-taking. This buys a Nifty 50 ETF into the close and sells it again the next morning, every session, with a trend filter so it isn't carrying full overnight exposure through a bear market. READ BEFORE DEPLOYING: this can only act within the exchange's regular session hours, not the exact close-to-open window the published research measures, and NSE's own closing price is a short volume-weighted average rather than the literal last trade -- both matter here. Most importantly, the underlying edge is only a few basis points a day while this trades every single session, so brokerage, STT, and slippage on a daily round trip can plausibly exceed the entire edge on a small account. Paper-trade it and compare against your broker's actual costs before committing real money.",
		Config: map[string]interface{}{
			"symbol": "NIFTYBEES", "equityWeight": 1.0,
			"entryFromMinutes": 355, "entryToMinutes": 375,
			"requireUptrend": true, "trendFilterLength": 200,
			// The entry window is 20 minutes wide and the morning exit wants
			// to fire as soon as the collector has today's bar -- a 15-minute
			// floor would routinely miss both.
			"minDecisionMinutes": 5,
			// Must be 0: this strategy re-enters the same symbol every single
			// afternoon, and any cooldown at all would skip days.
			"symbolCooldownMinutes": 0,
		},
		RiskLevel: "medium", HoldingPeriod: "intraday", MinCapital: 50000,
	},
	{
		Name:            "Global Cue Follow-Through",
		EngineKey:       "global_cue_gap",
		Category:        "Session Timing",
		Description:     "Buys the Nifty when a strong overnight move in US markets was only partly priced into India's opening auction.",
		LongDescription: "Global markets often move significantly while India is closed, and by the time trading opens locally, only part of that overnight move has usually been absorbed into the opening price -- this trades the gap between what happened globally and what actually got priced in locally, not the overnight move itself. IMPORTANT DATA LIMITATION: the specific offshore contract professional traders watch for this signal isn't available from any data source this app has access to, so this reads the completed overnight US market session as a proxy instead -- a close, but not exact, stand-in that misses some of the information the real offshore contract would carry. Being long-only, it also only acts on the upside half of this effect -- a negative overnight cue means standing aside, never selling short.",
		Config: map[string]interface{}{
			"symbol": "NIFTYBEES", "referenceSeries": "US500", "equityWeight": 1.0,
			"minCuePct": 0.5, "transmissionFloor": 0.5,
			"entryFromMinutes": 10, "entryToMinutes": 60, "flattenAfterMinutes": 355,
			"minDecisionMinutes": 5, "symbolCooldownMinutes": 0,
		},
		RiskLevel: "high", HoldingPeriod: "intraday", MinCapital: 100000,
	},
	// -------------------------------------------------------------------
	// Fifth batch (26-30) -- added after a plain-language discussion with
	// the platform owner about what else was worth trying. See
	// internal/engine/strategies3.go's header for the long-only redesigns
	// two of these needed (no shorting on this platform at all).
	// -------------------------------------------------------------------
	{
		Name:            "Squeeze Release",
		EngineKey:       "bollinger_keltner_squeeze",
		Category:        "Volatility",
		Description:     "Waits for a stretch of unusually low volatility, then buys the breakout once that calm period ends.",
		LongDescription: "Identifies stretches where a stock's trading range has compressed to an unusually tight band -- historically a precursor to a bigger move -- and buys the moment that compression releases in the upward direction. A volatility-pattern approach rather than a trend or momentum one: it's watching for a change in behavior, not a price level.",
		Config: map[string]interface{}{
			"bbPeriod": 20, "bbStdDev": 2.0, "kcPeriod": 20, "kcMultiple": 1.5,
			"positionSize": 0.08, "maxPositions": 6,
		},
		RiskLevel: "medium", HoldingPeriod: "swing", MinCapital: 8000,
	},
	{
		Name:            "Turn-of-Month Effect",
		EngineKey:       "turn_of_month",
		Category:        "Seasonality",
		Description:     "Holds the Nifty only around specific points in the calendar month, sitting in cash the rest of the time.",
		LongDescription: "A calendar-based approach: holds a Nifty 50 ETF only during specific recurring windows tied to the structure of the trading month, and sits entirely in cash otherwise. Based on a documented pattern of returns clustering around certain points in the monthly calendar, replicated across multiple markets including India -- a single broad-market position, not a stock-picking strategy.",
		Config: map[string]interface{}{
			"daysBeforeMonthEnd": 2, "daysAfterMonthStart": 3, "positionSize": 0.9,
		},
		RiskLevel: "low", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "IT Pair Rotation",
		EngineKey:       "pairs_relative_rotation",
		Category:        "Mean Reversion",
		Description:     "Rotates between two large, historically correlated Indian IT stocks based on which one is temporarily cheap relative to the other.",
		LongDescription: "Classic pairs trading looks for two historically co-moving stocks and bets their relative pricing will snap back toward its normal relationship, usually by going long the cheap one and short the expensive one. This platform permits no short positions at all, so this is a long-only version: it holds its full allocation in whichever of two large, historically correlated Indian IT-sector stocks is currently cheap relative to the other, and moves to cash once that relationship has normalized. Never both names at once, never short.",
		Config: map[string]interface{}{
			"legA": "TCS", "legB": "INFY", "lookbackDays": 60,
			"entryZ": 1.5, "exitZ": 0.3, "positionSize": 0.9,
		},
		RiskLevel: "medium", HoldingPeriod: "swing", MinCapital: 25000,
	},
	{
		Name:            "ADX Trend Gate",
		EngineKey:       "adx_trend_gate",
		Category:        "Trend Following",
		Description:     "Only takes a trend-following entry when a separate trend-strength check confirms the market is genuinely trending, not just chopping sideways.",
		LongDescription: "A raw trend-following signal trades every crossover it sees, including the false ones a directionless, choppy market throws off regularly. This adds an independent check for whether the market is genuinely trending before acting on a trend signal at all -- a stricter filter that enters later and skips more setups than a plain trend-following approach, in exchange for avoiding more of the whipsaw trades a choppy market produces.",
		Config: map[string]interface{}{
			"adxPeriod": 14, "adxThreshold": 25, "trendSMALength": 50,
			"positionSize": 0.08, "maxPositions": 8,
		},
		RiskLevel: "medium", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Turtle Soup Reversal",
		EngineKey:       "turtle_soup_reversal",
		Category:        "Breakout",
		Description:     "Buys a failed breakdown -- a sharp new low that quickly reverses back above the level it broke, often a sign of a shake-out rather than a real move lower.",
		LongDescription: "Looks for the specific pattern where a stock breaks sharply to a fresh low and then reverses back above that level within a day or two -- often a sign that the breakdown swept out defensive sell orders sitting just below the range rather than starting a genuine decline, and this kind of failed move tends to reverse hard. The classic version of this pattern also fades failed breakouts to the upside by selling short; only the buy-the-failed-breakdown half exists here, since this platform permits no short positions.",
		Config: map[string]interface{}{
			"lookbackDays": 20, "atrStopMultiple": 1.5,
			"positionSize": 0.08, "maxPositions": 6,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	// -------------------------------------------------------------------
	// Sixth batch (31-33) -- three variants of the same trend-alignment
	// idea, described directly by the platform owner and held back from
	// the marketplace for a full backtest-and-review pass (both daily and
	// weekly bars, both real, both against production data) before
	// shipping. See internal/engine/strategies4.go's own header for that
	// review and for why the exact periods/thresholds behind these three
	// stay out of every field below -- described by shape, not by number,
	// same treatment every other strategy's description already got.
	// -------------------------------------------------------------------
	{
		Name:            "Trend-Confirmed Breakout",
		EngineKey:       "ma_stack_range_breakout",
		Category:        "Breakout",
		Description:     "Waits for several trend signals to align, then buys only once price actually breaks out above the range that formed while that trend was building.",
		LongDescription: "Requires multiple independent readings of trend direction to align bullish, confirms the move with real trading volume, and only then buys once price breaks above the high of the range that built up while the trend was forming -- a deliberately patient, multiply-confirmed entry. Trades less often and later than a plain breakout signal would, in exchange for skipping setups that align but never actually follow through. Exits on a trend reversal or a volatility-based stop, whichever comes first.",
		Config: map[string]interface{}{
			"fastLength": 8, "midLength": 34, "slowLength": 50, "rangeDays": 5, "entryWindowDays": 5,
			"volumeMultiple": 2.0, "volumeLookback": 20, "atrStopMultiple": 2.0,
			"positionSize": 0.12, "maxPositions": 8,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Direct Trend Entry",
		EngineKey:       "ma_stack_direct_entry",
		Category:        "Trend Following",
		Description:     "Holds a bullish trend alignment, then buys whenever price is trading in a defined zone around those trend averages -- pulled back into them, above the fastest, or only just beneath it.",
		LongDescription: "Requires several trend readings to line up bullish, then enters directly whenever price sits in a band around those averages, rather than waiting for a breakout or a volume surge to confirm the move -- so it takes far more entries than the breakout or reversal versions of the same trend idea. Stays in the trade while the alignment and a short trailing average both hold; exits when the fastest trend average rolls back under the next one, or price closes below that trailing average.",
		Config: map[string]interface{}{
			"fastLength": 8, "midLength": 34, "slowLength": 50,
			"pullbackTolerancePct": 1.0, "exitAverageLength": 20,
			"positionSize": 0.12, "maxPositions": 8,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	{
		Name:            "Trend Turnaround",
		EngineKey:       "ma_stack_reversal_longonly",
		Category:        "Trend Following",
		Description:     "Looks for stocks recently in a clear downtrend that have just flipped back to bullish trend alignment -- a reversal play, not a fresh breakout.",
		LongDescription: "Specifically looks for a stock that was recently in a genuine bearish trend stretch and has just flipped back to a bullish trend alignment with real volume behind it -- distinguishing a true turnaround from an ordinary bullish signal with no prior downtrend behind it. Since this platform doesn't take short positions, the bearish leg is never traded directly; only the long recovery is. Exits on a trend reversal or a volatility-based stop, whichever comes first.",
		Config: map[string]interface{}{
			"fastLength": 8, "midLength": 34, "slowLength": 50, "bearishLookbackDays": 60,
			"volumeMultiple": 2.0, "volumeLookback": 20, "atrStopMultiple": 2.0,
			"positionSize": 0.12, "maxPositions": 8,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000,
	},
	// The five strategies below (2026-09-14) came out of the marketplace-wide
	// loss review that hid five long-running underperformers on 2026-09-20
	// (see flowtrade_remaining_eight_strategies_review_2026-09-13 and
	// flowtrade_strategy_hunt_2026-09-14). Each is backtested against real
	// NSE history -- see internal/engine/strategies6.go and strategies7.go
	// for the full methodology, every number below, and what was tried and
	// rejected. All five start private (StartPrivate: true): real, tested
	// code, but zero LIVE trade history -- they earn a public listing by
	// running clean in paper first, the bar this platform should have held
	// every strategy to before its first launch.
	{
		Name:            "Conviction Breakout",
		EngineKey:       "conviction_breakout",
		Category:        "Breakout",
		Description:     "Buys a fresh price high only when volume and volatility-adjusted extension both agree it's a real move, not a thin one.",
		LongDescription: "Enters only when three independent signals agree: a fresh 20-day high, on at least double average volume, with price stretched at least 4x its own ATR above its 20-day average. Requiring all three together -- rather than any single one -- was tested specifically against the whipsaw and no-filter failures found across this platform's other trend and breakout strategies. Exits the moment price closes back inside that same average. Backtested full period: 26.67% CAGR, 2.54 Sharpe, 6.80% max drawdown, 43.7% win rate over 676 trades -- the best full-period and lowest-drawdown result of any strategy reviewed or built this session. The first half of the backtest window was weak (2.95% CAGR), a pattern shared by nearly every trend/breakout strategy on this platform during that stretch of a rangebound market, not a flaw specific to this rule set.",
		Config: map[string]interface{}{
			"breakoutLength": 20, "volumeMultiple": 2.0, "smaLength": 20,
			"atrLength": 20, "atrMultiple": 4.0, "positionSize": 0.10, "maxPositions": 8,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 5000, StartPrivate: true,
	},
	{
		Name:            "Coiled Spring",
		EngineKey:       "volatility_contraction_breakout",
		Category:        "Breakout",
		Description:     "Waits for a stock's volatility to compress well below its own normal range, then buys the breakout that follows.",
		LongDescription: "Watches for a stock's short-term (10-day) volatility to contract to 85% or less of its own longer-term (30-day) volatility -- a real compression, not a guess -- then buys when price breaks above its 15-day high. Catches a move early, while a stock is still coiled, rather than only after it's already extended. Exits on a 15-day low, a wider window than the entry so a routine pullback doesn't unwind a fresh position immediately. Backtested full period: 16.83% CAGR, 1.57 Sharpe, 9.02% max drawdown, 42.4% win rate over 310 trades.",
		Config: map[string]interface{}{
			"contractionRatio": 0.85, "shortATRLength": 10, "longATRLength": 30,
			"breakoutLength": 15, "exitLength": 15, "positionSize": 0.10, "maxPositions": 8,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 5000, StartPrivate: true,
	},
	{
		Name:            "Momentum Leader",
		EngineKey:       "momentum_leader_breakout",
		Category:        "Momentum",
		Description:     "Buys a genuine 3-month leader only once it also breaks out to a fresh short-term high -- momentum ranking plus breakout timing.",
		LongDescription: "Requires a stock to already be up at least 15% over the trailing 3 months -- a real leader, not any stock at all -- and then waits for it to also close at a fresh 20-day high before buying, rather than buying the leader outright the moment it qualifies. Holds each position independently with its own exit, unlike a fixed-count reranked basket, which avoids the unbounded correlated drawdown that a always-invested momentum basket carries. Exits on a 15-day low. Backtested full period: 12.57% CAGR, 0.67 Sharpe, 12.52% max drawdown, 48.7% win rate over 316 trades.",
		Config: map[string]interface{}{
			"momLookback": 63, "momThresholdPct": 15.0, "breakoutLength": 20,
			"exitLength": 15, "positionSize": 0.10, "maxPositions": 8,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 5000, StartPrivate: true,
	},
	{
		Name:            "Patient Breakout",
		EngineKey:       "breakout_persistence",
		Category:        "Breakout",
		Description:     "Only counts a breakout once price has held above the breakout level for 3 straight closes -- a cheap, thin breakout that reverses is skipped entirely.",
		LongDescription: "Confirms a breakout by time rather than by a single day's volume or size: price must close above its 20-day breakout level for 3 consecutive sessions before the entry counts. A breakout that immediately fails never accumulates that persistence and is never bought; only the ones that have already shown they can hold the level under real trading are. Exits on a 15-day low. Backtested full period: 11.60% CAGR, 0.53 Sharpe, 19.39% max drawdown, 41.8% win rate over 410 trades -- the highest drawdown of this batch, so size it accordingly.",
		Config: map[string]interface{}{
			"breakoutLength": 20, "persistDays": 3, "exitLength": 15,
			"positionSize": 0.10, "maxPositions": 8,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 5000, StartPrivate: true,
	},
	{
		Name:            "Narrow Range Breakout",
		EngineKey:       "narrow_range_breakout",
		Category:        "Breakout",
		Description:     "Buys a breakout above an unusually tight prior day's range -- a classic low-supply setup, on a shorter timescale than Coiled Spring's multi-week compression.",
		LongDescription: "Looks for a single day whose own high-low range was unusually tight -- at most half the average daily range of the 20 days before it -- and buys the very next close above that day's high. A narrow day means little supply was needed to move the stock; breaking out the day after is a classical high-conviction setup for exactly that reason. Exits on a 15-day low. Backtested full period: 21.61% CAGR, 1.61 Sharpe, 11.02% max drawdown, 38.6% win rate over 516 trades -- the only strategy from this batch whose first half was independently profitable (9.45% CAGR, positive Sharpe), suggesting it tracks a more time-stable signal than the rest of this platform's trend and breakout strategies.",
		Config: map[string]interface{}{
			"rangeLookback": 20, "narrowRatio": 0.5, "exitLength": 15,
			"positionSize": 0.10, "maxPositions": 8,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 5000, StartPrivate: true,
	},
}

// SeedStrategies upserts the thirty-three marketplace strategies by EngineKey, so it's
// safe to call on every startup: existing rows are updated (in case Config
// defaults changed), nothing is duplicated, and no user-created strategies
// (AuthorID != nil, once that feature exists) are touched.
func SeedStrategies() {
	for _, s := range seedStrategies {
		configJSON, _ := json.Marshal(s.Config)

		// "pending" promises a backtest that simply hasn't been run yet, which
		// is true for thirty of these and false for the three session
		// strategies -- the daily-bar harness can never price them (see
		// models.BacktestUnsupported). Saying "pending" there would leave the
		// strategy detail page offering a "Run backtest now" button whose only
		// possible outcome is an error, under copy promising results that will
		// never arrive. Marking it here means the page can say so up front.
		stats := map[string]interface{}{"backtest_status": "pending"}
		if why, unsupported := models.BacktestUnsupportedReason(s.EngineKey); unsupported {
			stats = map[string]interface{}{
				"backtest_status": models.BacktestStatusNotApplicable,
				"backtest_note":   why,
			}
		}
		statsJSON, _ := json.Marshal(stats)

		dataQuality := s.DataQuality
		if dataQuality == "" {
			dataQuality = models.DataQualityReal
		}

		var existing models.Strategy
		err := DB.Where("engine_key = ?", s.EngineKey).First(&existing).Error
		if err != nil {
			strat := models.Strategy{
				Name:            s.Name,
				EngineKey:       s.EngineKey,
				Category:        s.Category,
				Description:     s.Description,
				LongDescription: s.LongDescription,
				Config:          string(configJSON),
				Stats:           string(statsJSON),
				RiskLevel:       s.RiskLevel,
				HoldingPeriod:   s.HoldingPeriod,
				MinCapital:      s.MinCapital,
				DataQuality:     dataQuality,
				IsPublic:        !s.StartPrivate,
			}
			if err := DB.Create(&strat).Error; err != nil {
				zap.L().Error("failed to seed strategy", zap.String("engineKey", s.EngineKey), zap.Error(err))
				continue
			}
			// models.Strategy.IsPublic carries `gorm:"default:true"` -- GORM's
			// Create silently omits any column left at its Go zero value when
			// that column has a `default` tag, so the false above never
			// actually reaches the INSERT and the DB's own default wins
			// instead. A follow-up single-column Update has no such
			// omission (there's no zero value to compare against), so it's
			// the reliable way to actually persist StartPrivate.
			if s.StartPrivate {
				if err := DB.Model(&strat).Update("is_public", false).Error; err != nil {
					zap.L().Error("failed to set is_public=false on new private strategy", zap.String("engineKey", s.EngineKey), zap.Error(err))
				}
			}
			continue
		}

		existing.Name = s.Name
		existing.Category = s.Category
		existing.Description = s.Description
		existing.LongDescription = s.LongDescription
		existing.Config = string(configJSON)
		existing.RiskLevel = s.RiskLevel
		existing.HoldingPeriod = s.HoldingPeriod
		existing.MinCapital = s.MinCapital
		existing.DataQuality = dataQuality
		// Stats is otherwise deliberately NOT overwritten on update: it holds
		// real backtest output once someone has run one, and re-seeding on
		// every boot must not wipe that. The exception is a strategy the
		// harness can never price, where by definition there is no real
		// result to protect and any stored "pending" is a promise that cannot
		// be kept -- including on rows seeded before this was known, which is
		// the case this branch exists to repair.
		if _, unsupported := models.BacktestUnsupportedReason(s.EngineKey); unsupported {
			existing.Stats = string(statsJSON)
		}
		if err := DB.Save(&existing).Error; err != nil {
			zap.L().Error("failed to update seeded strategy", zap.String("engineKey", s.EngineKey), zap.Error(err))
		}
	}
	zap.L().Info("Strategy seed complete", zap.Int("count", len(seedStrategies)))
}
