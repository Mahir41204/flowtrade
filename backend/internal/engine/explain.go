package engine

// -----------------------------------------------------------------------------
// ADMIN-ONLY STRATEGY DOCUMENTATION
// -----------------------------------------------------------------------------
// StrategyExplainers holds, for every EngineKey in StrategyRegistry, the exact
// entry/exit conditions, the formulas behind every indicator it reads, and
// its real default parameters -- transcribed directly from the strategy
// functions in this package (strategies.go/strategies2.go/strategies3.go/
// strategies4.go/session_strategies.go/gold_silver_vol_target.go), not a
// simplified paraphrase of them. Every number here is the literal default a
// deployment gets unless a user overrides it via Strategy.Config.
//
// This is served ONLY through an admin-scoped endpoint
// (handlers.BacktestHandler.ExampleExplainer / routes.go's adminGroup) and is
// never reachable from any customer-facing route. That is deliberate, not
// incidental, for the ma_stack_* family: strategies4.go's own doc comment
// records the platform owner's explicit instruction that the 8/34/50
// periods, the volume-confirmation multiple, the ATR stop multiple, and the
// range/lookback windows never appear in any customer-facing
// Name/Description/LongDescription. An admin-only explainer is precisely
// where those numbers are allowed to surface -- this file is that exception,
// not a new decision being made here.
type StrategyExplainer struct {
	// Overview is 2-4 sentences on what the strategy is and its thesis.
	Overview string `json:"overview"`
	// Formulas lists the named calculations behind the strategy's signal,
	// each as "Name = the actual math", e.g. "RSI(2) = 100 - 100/(1+RS)".
	Formulas   []string   `json:"formulas"`
	Parameters []ParamDoc `json:"parameters"`
	// EntryRule and ExitRule are the exact boolean conditions gating a new
	// position and a close, in the same terms the Go source uses.
	EntryRule      string `json:"entry_rule"`
	ExitRule       string `json:"exit_rule"`
	PositionSizing string `json:"position_sizing"`
	Rebalance      string `json:"rebalance"`
	// Notes are caveats worth knowing before reading a backtest or example
	// chart: data-quality warnings, trade-secret handling, structural limits.
	Notes []string `json:"notes"`
}

type ParamDoc struct {
	Name    string `json:"name"`
	Default string `json:"default"`
	Meaning string `json:"meaning"`
}

// GetStrategyExplainer looks up admin documentation by EngineKey. ok is
// false for an EngineKey not in this map (never true for any key currently
// in StrategyRegistry -- every one has an entry, see the map below).
func GetStrategyExplainer(engineKey string) (StrategyExplainer, bool) {
	e, ok := StrategyExplainers[engineKey]
	return e, ok
}

var StrategyExplainers = map[string]StrategyExplainer{
	"momentum_12_1": {
		Overview: "Cross-sectional 12-month momentum (the '12-1' convention): ranks the whole universe by trailing 12-month return while deliberately skipping the most recent month, then holds the top names equal-weighted. Skipping the last month avoids the well-documented short-term reversal effect that would otherwise fight the strategy's own signal.",
		Formulas: []string{
			"Momentum score = TrailingReturn(closes, 252, 21) = (close[t-21] - close[t-252]) / close[t-252] x 100 -- percent return from ~12 months ago to ~1 month ago, i.e. the most recent ~21 trading days are excluded from the measurement window.",
			"Trend filter (optional): SMA(closes, 200), the simple 200-day average of closing price.",
		},
		Parameters: []ParamDoc{
			{Name: "holdings", Default: "8", Meaning: "How many top-ranked names to hold at once."},
			{Name: "trendFilter", Default: "true", Meaning: "Require price above its own 200-day SMA before a name can qualify, even if it ranks in the top holdings."},
			{Name: "maxSingleWeight", Default: "0.20", Meaning: "Ceiling on any one position's share of capital, even if fewer than `holdings` names qualify."},
			{Name: "rebalanceMinutes", Default: "43200 (30 real days -- 'monthly')", Meaning: "How often the ranking is recomputed and the book adjusted."},
		},
		EntryRule:      "A symbol needs >=260 bars of history to be scored at all. Rank every qualifying symbol by momentum score descending; the top `holdings` (default 8) are bought. If trendFilter is on, a symbol whose latest close sits at or below its own SMA(200) is excluded from ranking regardless of its momentum score.",
		ExitRule:       "Any currently-held symbol that is no longer in the top-`holdings` ranking at the next monthly rebalance is sold to zero weight ('fell out of the top-ranked momentum names').",
		PositionSizing: "Equal-weight across the selected names: weight = 1 / (number of names selected), capped at maxSingleWeight (0.20 by default) -- so with the default holdings=8 every position is exactly 12.5%, well under the 20% cap; the cap only binds if holdings is lowered.",
		Rebalance:      "Monthly (RebalanceMonthly = 43,200 minutes = 30 real calendar days) -- the ranking is only recomputed and traded on that cadence, not every tick.",
		Notes: []string{
			"Real market data only -- no simulated inputs. Runs in paper or live mode.",
			"The 12-1 convention (skip the most recent month) is the specific academic formulation (Jegadeesh & Titman) that this implements, not a plain 12-month return ranking.",
		},
	},
	"trend_200sma": {
		Overview: "The simplest strategy in the marketplace: a single binary on/off switch on the broad domestic-equity sleeve (the NIFTYBEES proxy), based on whether price is above or below its own 200-day moving average. No individual stock picking at all -- it only ever holds one of two things, equity or cash.",
		Formulas: []string{
			"SMA(closes, smaLength) -- simple moving average of the domestic-equity sleeve's closing price over the trailing `smaLength` days (default 200).",
		},
		Parameters: []ParamDoc{
			{Name: "smaLength", Default: "200", Meaning: "Lookback window for the moving average the price is compared against."},
			{Name: "rebalanceMinutes", Default: "43200 (30 real days -- 'monthly')", Meaning: "How often the on/off state is re-evaluated."},
		},
		EntryRule:      "'On' (long equity): last close > SMA(200).",
		ExitRule:       "'Off' (to cash): last close <= SMA(200).",
		PositionSizing: "Always exactly 100% of one sleeve: equityWeight=1.0/cashWeight=0.0 when 'on', or equityWeight=0.0/cashWeight=1.0 when 'off'. Never partially invested.",
		Rebalance:      "Monthly by default -- the switch is only checked at that cadence, so a crossing that happens mid-cycle isn't acted on until the next scheduled check.",
		Notes: []string{
			"Trades exactly two symbols: AssetDomesticEquity and AssetCash -- never an individual stock.",
			"The oldest and most-studied trend-following timing rule (the 200-day SMA has been a staple of technical analysis since well before it was formalized academically).",
		},
	},
	"rsi2_mean_reversion": {
		Overview: "Larry Connors' short-term mean-reversion system: buy a stock that has become sharply oversold on a very fast (2-day) RSI reading while it's still in a long-term uptrend, and sell the bounce quickly. Event-driven -- it doesn't wait for a calendar rebalance, it evaluates every tick.",
		Formulas: []string{
			"RSI(closes, 2) = 100 - 100/(1+RS), where RS = (sum of up-moves over the last 2 days) / (sum of down-moves over the last 2 days). RSI=100 if there were zero down-moves and at least one up-move; RSI=50 if there's not enough history or if the last 2 days were perfectly flat.",
			"SMA(closes, 200) and SMA(closes, 5) -- the long-term trend filter and the short-term exit target.",
		},
		Parameters: []ParamDoc{
			{Name: "rsiEntry", Default: "10", Meaning: "RSI(2) must close below this to qualify as 'sharply oversold'."},
			{Name: "rsiExit", Default: "70", Meaning: "RSI(2) closing above this is one of two exit triggers."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital allocated to each new entry."},
			{Name: "maxPositions", Default: "6", Meaning: "Ceiling on how many names can be held at once."},
		},
		EntryRule:      "price > SMA(200) AND RSI(2) < rsiEntry (10) -- trading above its 200-day average (still a long-term uptrend) while its 2-day RSI has dropped below 10 (a sharp short-term dip). Skipped once maxPositions (6) names are already held.",
		ExitRule:       "RSI(2) > rsiExit (70) OR price > SMA(5) -- either the fast RSI has snapped back to overbought, or price has already reclaimed its 5-day average. Whichever fires first closes the position.",
		PositionSizing: "Fixed 8% of capital per position (positionSize), independent of volatility or conviction, up to 6 simultaneous positions (48% max deployed).",
		Rebalance:      "Event-driven (RebalanceIntervalMinutes=0) -- re-evaluated on every engine tick, not on a fixed calendar cadence, since RSI(2) can flip in a single session.",
		Notes: []string{
			"One of the few strategies here with genuinely short average holding periods (days, not weeks/months) -- transaction costs matter more to it than to the ranking/rotation strategies.",
		},
	},
	"donchian_breakout": {
		Overview: "The original Turtle Trading System 1: buy a new N-day price high, exit on either a shorter-window low or an ATR-based trailing stop. A pure breakout/trend-following system with no mean-reversion assumption at all -- it bets continuation, not reversal.",
		Formulas: []string{
			"DonchianHigh(candles, entryChannel) = highest High over the entryChannel days STRICTLY BEFORE today (today's own bar is excluded from the channel it's compared against).",
			"DonchianLow(candles, exitChannel) = lowest Low over the exitChannel days strictly before today, same exclusion convention.",
			"ATR(candles, 20) = average True Range over 20 days; True Range = max(High-Low, |High-prevClose|, |Low-prevClose|).",
		},
		Parameters: []ParamDoc{
			{Name: "entryChannel", Default: "20", Meaning: "Lookback for the breakout-high entry trigger."},
			{Name: "exitChannel", Default: "10", Meaning: "Lookback for the breakdown-low exit trigger -- deliberately shorter than the entry channel, the classic Turtle asymmetry."},
			{Name: "atrStopMultiple", Default: "2.0", Meaning: "How many ATRs below entry/avgCost the protective stop sits."},
			{Name: "maxSingleWeight", Default: "0.15 (15%)", Meaning: "Fallback position size ceiling, used only if no ATR-based sizing model is applied by the Risk Engine."},
		},
		EntryRule:      "Today's close > DonchianHigh(20) -- a genuine new 20-day high. A StopLossPrice = price - 2.0xATR(20) is attached at entry for the Risk Engine's Fixed-Risk/ATR sizing models.",
		ExitRule:       "Today's close < DonchianLow(10) (a new 10-day low) OR close < avgCost - 2.0xATR(20) (the ATR trailing stop measured from the original entry price).",
		PositionSizing: "TargetWeight=15% is a fallback ceiling only; the Risk Engine's ATR/Fixed-Risk-Per-Trade sizing model (internal/risk/sizing.go) uses the attached StopLossPrice to size the real position when that model is active.",
		Rebalance:      "Event-driven -- evaluated every tick, since a breakout can occur on any trading day.",
		Notes: []string{
			"The asymmetric channel lengths (20 in / 10 out) are deliberate: exits are meant to be faster than entries, cutting losers before a full reversal confirms.",
		},
	},
	"magic_formula": {
		Overview: "Joel Greenblatt's Magic Formula: rank stocks by two independent factors -- how cheap they are (earnings yield) and how good the underlying business is (return on capital) -- and buy the names that rank well on BOTH, rebalanced once a year as Greenblatt's own research prescribes.",
		Formulas: []string{
			"EarningsYield = EBIT / EnterpriseValue, where EnterpriseValue = MarketCap + TotalDebt - Cash. ('How cheap' -- higher is cheaper.)",
			"ReturnOnCapital = EBIT / (NetWorkingCapital + NetFixedAssets). ('How good the business is' -- higher is better.)",
			"Combined rank = (rank by EarningsYield, 1=best) + (rank by ReturnOnCapital, 1=best), sorted ascending -- lower combined rank wins.",
		},
		Parameters: []ParamDoc{
			{Name: "holdings", Default: "10", Meaning: "How many top-combined-rank names to hold."},
		},
		EntryRule:      "Financials and Utilities sectors are excluded outright (their capital structures distort EY/ROC). Every remaining stock is ranked independently by EarningsYield and by ReturnOnCapital; combinedRank = eyRank + rocRank; the 10 lowest combined ranks are bought equal-weighted.",
		ExitRule:       "A held name that falls out of the top-10 combined rank at the annual rebalance is sold ('fell out of the Magic Formula top ranking at the annual rebalance').",
		PositionSizing: "Equal weight: 1 / holdings (10% each at the default holdings=10).",
		Rebalance:      "Annually (RebalanceAnnually) -- Greenblatt's own prescription; re-ranking more often just churns the book against noisy annual financials.",
		Notes: []string{
			"CRITICAL DATA-QUALITY CAVEAT: Strategy.DataQuality='simulated_fundamentals'. The prices are real NSE data, but EBIT/EnterpriseValue/NetWorkingCapital/NetFixedAssets are generated by a seeded per-ticker PRNG (marketdata/fundamentals.go), not real filings -- this app has no real fundamentals feed. A backtest or live chart of this strategy is measuring the rule logic against invented financials wearing real stock tickers.",
			"Because of that, this strategy can only ever be deployed in paper mode -- api/handlers/automation.go refuses live/live-sim for any simulated_fundamentals strategy. Treat any example chart as illustrative of the RULE MECHANICS, not as evidence the underlying ranking would hold on real balance sheets.",
		},
	},
	"piotroski_fscore": {
		Overview: "Joseph Piotroski's 9-point accounting-quality checklist, applied inside a value pre-filter: first narrow to the cheapest quintile of stocks by book-to-market, then only buy the ones that pass a high bar on the 9-signal quality score -- separating genuinely improving 'cheap' companies from cheap-and-deteriorating ones.",
		Formulas: []string{
			"BookToMarket -- pre-filter ranking; the top 20% (quintile) by book-to-market (higher = cheaper) forms the value universe.",
			"Piotroski F-Score (0-9), one point each: (1) ROA = NetIncome/TotalAssets > 0. (2) OperatingCashFlow > 0. (3) ROA improving year-over-year. (4) OperatingCashFlow > NetIncome (earnings quality). (5) LongTermDebt/TotalAssets ratio DECREASING year-over-year (deleveraging). (6) CurrentRatio = CurrentAssets/CurrentLiabilities improving year-over-year. (7) No new shares issued (SharesOutstandingChangePct <= 0). (8) Gross margin % improving year-over-year. (9) Asset turnover improving year-over-year.",
		},
		Parameters: []ParamDoc{
			{Name: "minFScore", Default: "8", Meaning: "Minimum F-Score (out of 9) required to qualify -- a deliberately high bar, only the very cleanest names pass."},
		},
		EntryRule:      "Only stocks in the cheapest quintile by book-to-market are considered at all; within that pool, a stock qualifies once its F-Score >= minFScore (8 of 9 checks passed). All qualifying names are bought equal-weighted.",
		ExitRule:       "A held name that is no longer in the cheap-and-improving (quintile + F-Score) set at the annual rebalance is sold.",
		PositionSizing: "Equal weight across every qualifying name: 1 / (number qualifying).",
		Rebalance:      "Annually -- matches Magic Formula's cadence, financials-driven signals don't need faster re-ranking.",
		Notes: []string{
			"Same DATA-QUALITY CAVEAT as Magic Formula: all 9 F-Score inputs and BookToMarket are generated by the same seeded PRNG (marketdata/fundamentals.go), not real filings. Paper-mode only, for the same reason.",
			"A minFScore of 8 is intentionally strict (Piotroski's own research used >=8 as the 'high F-Score' cutoff) -- expect very few names to qualify in any given universe.",
		},
	},
	"sector_rotation": {
		Overview: "Relative-strength sector rotation: score every sector by its members' average momentum, hold the strongest sectors, and within each pick the strongest individual names -- a two-level ranking (sector, then stock) rather than a flat stock-only ranking.",
		Formulas: []string{
			"Per-stock relative strength = (TrailingReturn(closes,63,0) + TrailingReturn(closes,126,0)) / 2 -- the average of trailing ~3-month and ~6-month returns (no skip-month), requires >=130 bars of history.",
			"Sector score = mean of relative-strength across all scorable members of that sector.",
		},
		Parameters: []ParamDoc{
			{Name: "sectorsHeld", Default: "3", Meaning: "How many top-ranked sectors to hold exposure to."},
			{Name: "stocksPerSector", Default: "2", Meaning: "Cap on how many names to buy within each selected sector -- without this the strategy would buy every stock in a leading sector (e.g. all 9 NIFTY Financials names), spreading the account too thin."},
		},
		EntryRule:      "Rank all sectors by sector score descending; take the top `sectorsHeld` (3). Within each selected sector, rank its members by their own relative-strength score and take the top `stocksPerSector` (2).",
		ExitRule:       "A held position whose sector has fallen out of the top-3 leadership group at the monthly rebalance is sold ('fell out of the top-ranked leadership group').",
		PositionSizing: "Each of the 3 selected sectors gets 1/3 of capital; within a sector, that third is split evenly across however many names were selected there (up to 2) -- so at full participation, 6 positions at ~16.7% each.",
		Rebalance:      "Monthly.",
		Notes: []string{
			"The per-sector stock cap is a deliberate selection decision layered on top of the sector-level thesis -- 'which sector is leading' and 'which names inside it to actually buy' are two separate ranking steps, both using the same relative-strength measure.",
		},
	},
	"thematic_momentum": {
		Overview: "Relative-strength rotation across a small set of curated, narrow stock baskets (marketdata.ThematicBaskets -- currently Defense and Railway) rather than the broad Sector field SectorRotation uses, plus an absolute-momentum gate: a theme must itself be POSITIVE, not just the best of a bad set, to be held at all.",
		Formulas: []string{
			"Per-stock relative strength = (TrailingReturn(closes,63,0) + TrailingReturn(closes,126,0)) / 2 -- identical formula to SectorRotation, requires >=130 bars of history.",
			"Theme score = mean of relative-strength across all scorable members of that theme's roster.",
		},
		Parameters: []ParamDoc{
			{Name: "themesHeld", Default: "2", Meaning: "How many top-ranked, POSITIVE-scoring themes to hold exposure to. Fewer than this qualify in a weak market and this strategy simply holds fewer -- it never substitutes in a negative-scoring theme to fill the count."},
			{Name: "stocksPerTheme", Default: "3", Meaning: "Cap on how many names to buy within each selected theme."},
		},
		EntryRule:      "Rank all themes by theme score descending, drop any theme scoring <=0, then take the top `themesHeld` (2) of what remains. Within each selected theme, rank its members by their own relative-strength score and take the top `stocksPerTheme` (3).",
		ExitRule:       "A held position whose theme has either fallen out of the top-ranked group or dropped to a non-positive score at the monthly rebalance is sold.",
		PositionSizing: "Each qualifying theme (up to themesHeld) gets an equal share of capital; within a theme, that share is split evenly across however many names were selected there. If zero themes qualify, this strategy holds no positions at all.",
		Rebalance:      "Monthly.",
		Notes: []string{
			"Built directly in response to backtesting SectorRotation against the real 2023-24 defense/railway rally and finding it captured almost none of it (610 of 22,911 trades, 4.8% of realized P&L, zero positions through all of 2023) -- Defense/Railway names sit under the broad 'Industrials' Sector tag there, competing against unrelated cement and capital-goods stocks for a ranking slot.",
			"The absolute-momentum gate (score > 0, not just top-K) is the mechanical version of 'trim when it's stopped working' -- SectorRotation has no equivalent and is always forced to hold its top-K sectors even when none of them are actually going up.",
			"Only two themes are curated as of this writing. A theme's basket is a hand-picked, defensible roster, not an attempt at a full sector taxonomy -- see marketdata.ThematicBaskets' own doc comment before adding one.",
		},
	},
	"low_volatility": {
		Overview: "The low-volatility factor anomaly: historically, calmer stocks have delivered better risk-adjusted (and sometimes even better raw) returns than the market's most volatile names, contradicting the theoretical risk/return tradeoff. This strategy simply buys the calmest stocks in the universe, optionally weighting more capital toward the very calmest.",
		Formulas: []string{
			"AnnualizedVolatility(closes, 252) = stddev(daily log returns over the trailing 252 days) x sqrt(252) x 100 -- expressed as an annualized percentage.",
			"Inverse-volatility weight (when enabled) = (1/vol_i) / sum(1/vol_j across all selected names) -- calmer names get proportionally more capital.",
		},
		Parameters: []ParamDoc{
			{Name: "holdings", Default: "10", Meaning: "How many of the calmest names to hold."},
			{Name: "inverseVolWeighting", Default: "true", Meaning: "If true, weight positions inversely to their own volatility rather than equally."},
		},
		EntryRule:      "Every symbol with >=253 bars of history is ranked ascending by trailing 12-month annualized volatility; the 10 calmest are bought.",
		ExitRule:       "A held name that is no longer among the 10 calmest at the next quarterly rebalance is sold.",
		PositionSizing: "Inverse-volatility weighted by default -- the calmest of the 10 selected names gets the largest weight, the most volatile of the 10 gets the smallest. With inverseVolWeighting off, it's a flat 1/10 equal weight instead.",
		Rebalance:      "Quarterly.",
		Notes: []string{
			"This is a defensive/lower-beta strategy by construction -- it never asks 'which stock will go up', only 'which stock moves the least', so it will typically underperform in a strong broad rally and hold up better in a drawdown.",
		},
	},
	"dual_momentum_gem": {
		Overview: "Gary Antonacci's Global Equities Momentum (GEM), India-adapted: compare domestic equity's own trailing return against international equity's, and against a cash hurdle rate. Always holds exactly ONE of three sleeves at 100% -- domestic equity, international equity, or cash -- never a blend.",
		Formulas: []string{
			"domRet = TrailingReturn(domestic-equity closes, 252, 0); intlRet = TrailingReturn(international-equity closes, 252, 0) -- plain trailing 12-month returns, no skip-month.",
			"hurdle = riskFreeAnnualPct (an explicit assumed short rate, default 6.5% -- NOT the cash sleeve's own trailing price return, since the cash proxy's NAV barely moves in price and pays yield as extra units instead).",
		},
		Parameters: []ParamDoc{
			{Name: "riskFreeAnnualPct", Default: "6.5", Meaning: "The absolute-momentum hurdle rate both equity legs must clear to avoid the risk-off (cash) branch."},
		},
		EntryRule:      "Three-way decision each month: if BOTH domRet and intlRet are <= hurdle -> 100% cash ('absolute momentum says risk off'). Else if domRet >= intlRet -> 100% domestic equity. Else -> 100% international equity.",
		ExitRule:       "Implicit in the same decision -- whichever sleeve was previously held and is no longer the chosen one is sold to 0% in the same rebalance that buys the new one.",
		PositionSizing: "Always exactly 100% in one of the three sleeves (AssetDomesticEquity / AssetIntlEquity / AssetCash), 0% in the other two.",
		Rebalance:      "Monthly.",
		Notes: []string{
			"The absolute-momentum leg (comparing equity returns against a real short-rate hurdle rather than 0%) is what actually triggers the 'risk off' branch -- comparing against a near-zero cash price return would rarely trigger it even in a genuine bear market.",
		},
	},
	"permanent_portfolio": {
		Overview: "Harry Browne's Permanent Portfolio / All-Weather static allocation: a fixed 25% each across domestic equity, government bonds (gilt), gold, and cash, designed to have at least one sleeve doing well in any economic regime (growth, recession, inflation, deflation). It doesn't predict anything -- it only rebalances back to the fixed split when a sleeve drifts too far from its target.",
		Formulas: []string{
			"currentWeight_sleeve = (position quantity x latest close) / automation capital, compared against each sleeve's fixed 25% target.",
		},
		Parameters: []ParamDoc{
			{Name: "rebalanceBandPct", Default: "5.0 (%)", Meaning: "How far a sleeve's actual weight may drift from its 25% target before a rebalance is triggered -- a no-trade band, not a fixed calendar-only rule."},
		},
		EntryRule:      "Checked every tick, but only trades when at least one of the four sleeves' actual weight has drifted more than rebalanceBandPct (5%) away from its fixed 25% target.",
		ExitRule:       "Not applicable in the usual sense -- a 'rebalance' event sells down the over-weight sleeve(s) and buys up the under-weight one(s) back toward 25% each, in the same tick.",
		PositionSizing: "Fixed targets: 25% AssetDomesticEquity, 25% AssetGilt, 25% AssetGold, 25% AssetCash -- always, regardless of any signal. This strategy has no ranking or selection logic at all.",
		Rebalance:      "Quarterly cadence check, but the actual trigger is the drift band, not the calendar -- a quiet quarter with no drift produces no trades.",
		Notes: []string{
			"The only strategy in the marketplace with a completely static target allocation -- its entire 'edge' is diversification and disciplined rebalancing, not forecasting.",
		},
	},
	"golden_cross_50_200": {
		Overview: "The 'golden cross' / 'death cross': one of the oldest trend-following signals in technical analysis. Buy when a shorter moving average crosses above a longer one (both timeframes agreeing the trend just turned up), sell on the reverse crossover. Unlike trend_200sma, this compares two moving averages against EACH OTHER, per stock, across the whole universe -- not one asset-class proxy against a single average.",
		Formulas: []string{
			"fast = SMA(closes, fastLength), slow = SMA(closes, slowLength), computed both for today and for yesterday (i.e. over closes[:-1]).",
		},
		Parameters: []ParamDoc{
			{Name: "fastLength", Default: "50", Meaning: "The shorter moving average."},
			{Name: "slowLength", Default: "200", Meaning: "The longer moving average."},
			{Name: "positionSize", Default: "0.10 (10%)", Meaning: "Capital per position."},
		},
		EntryRule:      "Bullish cross (golden cross): fastYesterday <= slowYesterday AND fastToday > slowToday -- the crossover EVENT, evaluated only on the day it happens, not on every day the fast average happens to stay above the slow one.",
		ExitRule:       "Bearish cross (death cross): fastYesterday >= slowYesterday AND fastToday < slowToday.",
		PositionSizing: "Fixed 10% of capital per new position (positionSize).",
		Rebalance:      "Evaluated daily by default (RebalanceDaily) -- a crossover can occur on any trading day, so this is checked every day rather than monthly/quarterly.",
		Notes: []string{
			"The '50/200' naming is the classic convention but both lengths are fully configurable per deployment.",
		},
	},
	"macd_crossover": {
		Overview: "Gerald Appel's MACD signal-line crossover: an oscillator that reacts to the RATE of trend change (the gap between a fast and slow EMA) rather than price level or a second raw moving average -- mechanically distinct from a plain golden cross.",
		Formulas: []string{
			"MACD line = EMA(closes, fastPeriod) - EMA(closes, slowPeriod).",
			"Signal line = EMA(MACD line series, signalPeriod) -- an EMA of the MACD line itself, not of price.",
			"EMA(values, period) seeds with a simple average of the first `period` values, then applies k=2/(period+1) smoothing forward.",
		},
		Parameters: []ParamDoc{
			{Name: "fastPeriod", Default: "12", Meaning: "Fast EMA length."},
			{Name: "slowPeriod", Default: "26", Meaning: "Slow EMA length."},
			{Name: "signalPeriod", Default: "9", Meaning: "EMA length applied to the MACD line to produce the signal line."},
			{Name: "positionSize", Default: "0.10 (10%)", Meaning: "Capital per position."},
		},
		EntryRule:      "Bullish crossover: MACD line was <= signal line yesterday and is > signal line today.",
		ExitRule:       "Bearish crossover: MACD line was >= signal line yesterday and is < signal line today.",
		PositionSizing: "Fixed 10% of capital per new position.",
		Rebalance:      "Evaluated daily by default.",
		Notes: []string{
			"The classic 12/26/9 parameterization -- unchanged from Appel's original 1970s formulation, still fully configurable.",
		},
	},
	"bollinger_mean_reversion": {
		Overview: "Buys a statistically extreme dip -- a close below the lower Bollinger Band (2 standard deviations under a 20-day average) -- while requiring the stock to still be in a longer-term uptrend, so it's catching a dip inside a trend rather than a stock that's genuinely broken down. Exits back at the middle band.",
		Formulas: []string{
			"BollingerBands(closes, period, numStdDev): middle = SMA(period); stddev = population stddev of closes over that same window; upper = middle + numStdDev x stddev; lower = middle - numStdDev x stddev.",
			"Trend filter: SMA(closes, trendFilterLength).",
		},
		Parameters: []ParamDoc{
			{Name: "period", Default: "20", Meaning: "Bollinger Band lookback."},
			{Name: "stdDev", Default: "2.0", Meaning: "Band width in standard deviations."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "6", Meaning: "Simultaneous position cap."},
			{Name: "trendFilterLength", Default: "50", Meaning: "Longer SMA the price must stay above to qualify -- avoids catching a stock that's genuinely breaking down, not just dipping."},
		},
		EntryRule:      "close < lowerBand AND close > SMA(50) -- an oversold dip (statistically, not just an RSI threshold) while the stock still sits above its 50-day trend average. Skipped once maxPositions (6) are held.",
		ExitRule:       "close >= middleBand (the 20-day SMA) -- the mean-reversion target has been reached.",
		PositionSizing: "Fixed 8% of capital per position, up to 6 simultaneous (48% max deployed).",
		Rebalance:      "Event-driven -- evaluated every tick.",
		Notes: []string{
			"Bands scale with the stock's OWN volatility (unlike RSI2MeanReversion's fixed RSI threshold, which is scale-free) -- a statistically calmer stock needs a smaller dip to trigger, a more volatile one needs a bigger one.",
		},
	},
	"fifty_two_week_high": {
		Overview: "George & Hwang's finding that nearness to a 52-week high predicts continuation better than raw trailing-return magnitude does -- a psychological-anchor, LEVEL-based signal rather than a return-ranked one. Every name that clears the bar qualifies; it doesn't rank stocks against each other.",
		Formulas: []string{
			"high52 = DonchianHigh(candles, lookbackDays) (or today's own intraday High if that exceeds the prior 252-day channel high).",
			"belowHighPct = (high52 - price) / high52 x 100 -- how far below its own 52-week high the stock currently trades.",
		},
		Parameters: []ParamDoc{
			{Name: "lookbackDays", Default: "252 (~1 year)", Meaning: "The 52-week high lookback window."},
			{Name: "entryWithinPct", Default: "5.0 (%)", Meaning: "Must be within this % of the 52-week high to enter."},
			{Name: "exitBelowPct", Default: "15.0 (%)", Meaning: "Exit once the stock has fallen more than this % below its 52-week high."},
			{Name: "positionSize", Default: "0.10 (10%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "8", Meaning: "Simultaneous position cap."},
		},
		EntryRule:      "belowHighPct <= entryWithinPct (5%) -- trading within 5% of its own 52-week high. Every qualifying name is bought, not just the single best one, up to maxPositions (8).",
		ExitRule:       "belowHighPct > exitBelowPct (15%) -- has faded more than 15% off the high, momentum considered spent.",
		PositionSizing: "Fixed 10% of capital per position, up to 8 simultaneous (80% max deployed).",
		Rebalance:      "Monthly.",
		Notes: []string{
			"Mechanically distinct from Momentum12_1: this asks 'how close to its own high-water mark', not 'how much has it returned relative to other stocks' -- no cross-sectional ranking at all.",
		},
	},
	"triple_ma_alignment": {
		Overview: "Requires THREE moving averages (short/mid/long) to be stacked in bullish order before entering -- a stronger trend-confirmation filter than a single crossover, at the cost of entering later. Reacts to the STATE of the stack changing, not a single crossing moment between just two averages.",
		Formulas: []string{
			"smaShort = SMA(closes, shortLength), smaMid = SMA(closes, midLength), smaLong = SMA(closes, longLength). Aligned (bullish) = smaShort > smaMid AND smaMid > smaLong.",
		},
		Parameters: []ParamDoc{
			{Name: "shortLength", Default: "10", Meaning: "Fastest of the three averages."},
			{Name: "midLength", Default: "30", Meaning: "Middle average."},
			{Name: "longLength", Default: "100", Meaning: "Slowest/longest average."},
			{Name: "positionSize", Default: "0.10 (10%)", Meaning: "Capital per position."},
		},
		EntryRule:      "The three averages become stacked bullish (short > mid > long) on a position not currently held.",
		ExitRule:       "The stack is no longer aligned bullish (any of the three inequalities breaks) on a position currently held.",
		PositionSizing: "Fixed 10% of capital per position.",
		Rebalance:      "Evaluated daily by default.",
		Notes: []string{
			"Confirms alignment STATE changes rather than a single crossover event -- more conservative (later entries, fewer whipsaws) than GoldenCross's two-average crossover.",
		},
	},
	"short_term_reversal": {
		Overview: "Jegadeesh (1990)'s short-horizon return reversal: buys the WORST performers over the trailing week, betting on a short-term bounce -- the opposite trade of Momentum12_1's medium-horizon continuation, using the same 'past return' input over a completely different lookback window. No trend filter at all -- a pure cross-sectional rank on the worst performers.",
		Formulas: []string{
			"ret = TrailingReturn(closes, lookbackDays, 0) -- plain trailing return over the last `lookbackDays` (default 5) trading days, no skip.",
		},
		Parameters: []ParamDoc{
			{Name: "lookbackDays", Default: "5", Meaning: "How far back the reversal-ranking return is measured."},
			{Name: "holdings", Default: "6", Meaning: "How many of the worst performers to buy."},
			{Name: "minHistory", Default: "260", Meaning: "Minimum bars of history required to be scored."},
		},
		EntryRule:      "Rank every qualifying symbol by trailing 5-day return, ascending (worst first); the bottom `holdings` (6) are bought -- deliberately the WORST performers, not the best.",
		ExitRule:       "A held name no longer among the bottom-6 at the next weekly rebalance is sold.",
		PositionSizing: "Equal weight: 1 / (number selected), so 1/6 = ~16.7% each at the default holdings=6.",
		Rebalance:      "Weekly.",
		Notes: []string{
			"Deliberately the mirror image of Momentum12_1: same 'trailing return' input, opposite ranking direction, entirely different holding horizon -- proof that the same raw signal means opposite things at different lookback lengths.",
		},
	},
	"volatility_targeted_allocation": {
		Overview: "A staple risk-parity/CTA technique: hold MORE of the domestic-equity sleeve when its realized volatility is calm, LESS when it's turbulent -- a continuously-scaled exposure (never a hard on/off switch like trend_200sma).",
		Formulas: []string{
			"realizedVol = AnnualizedVolatility(closes, volLookbackDays) -- annualized stddev of daily log returns over the trailing window.",
			"equityWeight = targetVolPct / realizedVol, capped at maxEquityWeight (no leverage) and floored at 0.",
		},
		Parameters: []ParamDoc{
			{Name: "targetVolPct", Default: "15.0 (%)", Meaning: "The volatility level exposure is scaled to hit."},
			{Name: "volLookbackDays", Default: "20", Meaning: "Realized-volatility measurement window."},
			{Name: "maxEquityWeight", Default: "1.0 (100%)", Meaning: "Ceiling -- this platform permits no leverage."},
		},
		EntryRule:      "No discrete entry/exit -- equityWeight is recomputed and applied continuously: targetVolPct / realizedVol (e.g. realized vol of 10% against a 15% target scales equity to 150%, capped at 100%; realized vol of 30% scales it down to 50%).",
		ExitRule:       "N/A -- the same continuous formula determines the weight every evaluation; there's no separate exit condition, only a lower weight.",
		PositionSizing: "cashWeight = 1 - equityWeight always, so capital not in equity sits in cash rather than anywhere else.",
		Rebalance:      "Weekly.",
		Notes: []string{
			"Distinct from TrendFollowing200SMA/DualMomentumGEM, both of which are discrete on/off or three-way switches driven by trailing RETURN -- this is driven by trailing VOLATILITY and is never fully binary.",
		},
	},
	"atr_channel_breakout": {
		Overview: "Chester Keltner's original channel concept: an average plus a volatility-scaled band (ATR, not Bollinger's standard deviation). Buys a close above the channel's upper edge, exits back inside the average. The entry bar moves with both trend AND volatility -- unlike DonchianBreakout's raw price extremes.",
		Formulas: []string{
			"upperChannel = SMA(closes, smaLength) + atrMultiple x ATR(candles, atrLength).",
		},
		Parameters: []ParamDoc{
			{Name: "smaLength", Default: "20", Meaning: "Channel centerline lookback."},
			{Name: "atrLength", Default: "20", Meaning: "ATR lookback for the band width."},
			{Name: "atrMultiple", Default: "2.0", Meaning: "How many ATRs above the SMA the upper channel sits."},
			{Name: "positionSize", Default: "0.10 (10%)", Meaning: "Capital per position."},
		},
		EntryRule:      "close > SMA(20) + 2.0xATR(20). A StopLossPrice equal to the SMA(20) centerline is attached at entry.",
		ExitRule:       "close < SMA(20) -- back inside the average, the breakout has faded.",
		PositionSizing: "Fixed 10% of capital per position.",
		Rebalance:      "Event-driven -- evaluated every tick.",
		Notes: []string{
			"Centers on an SMA plus an ATR allowance (a smoothed average with a volatility-scaled channel), distinct from DonchianBreakout's raw N-day price extremes with no smoothing at all.",
		},
	},
	"consecutive_up_streak": {
		Overview: "Counts consecutive higher daily closes rather than measuring return magnitude or a moving-average relationship at all -- a short-horizon momentum-BURST signal built purely on the DIRECTION of daily closes, with a long-term trend filter as a quality check.",
		Formulas: []string{
			"UpDayStreak(closes) -- counts consecutive strictly-higher closes walking backward from today; stops counting at the first down (or flat) day.",
		},
		Parameters: []ParamDoc{
			{Name: "minStreakDays", Default: "4", Meaning: "Minimum consecutive up-days required to qualify."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "6", Meaning: "Simultaneous position cap."},
			{Name: "trendFilterLength", Default: "100", Meaning: "Longer SMA price must stay above -- skips a streak inside a larger downtrend."},
		},
		EntryRule:      "streak >= minStreakDays (4) AND price > SMA(100). Skipped once maxPositions (6) are held.",
		ExitRule:       "The streak breaks (drops to 0, i.e. today's close was not higher than yesterday's) on a held position.",
		PositionSizing: "Fixed 8% of capital per position, up to 6 simultaneous.",
		Rebalance:      "Event-driven -- evaluated every tick.",
		Notes: []string{
			"Mechanically unrelated to every other momentum/trend strategy here: no return magnitude, no crossover, no band, no channel -- purely a consecutive-day counter.",
		},
	},
	"volume_confirmed_breakout": {
		Overview: "A new N-day-high breakout, the same channel concept as DonchianBreakout, but the breakout day's volume must clear a multiple of its own trailing average before it counts -- a classical filter, since a price breakout on thin volume is far more likely to fail than one with real participation behind it. The only strategy (besides the MA-stack family) that reads trading Volume at all.",
		Formulas: []string{
			"donchHigh = DonchianHigh(candles, breakoutLength) (N-day high strictly before today).",
			"volume ratio = today's Volume / VolumeSMA(candles excluding today, breakoutLength) -- today's volume as a multiple of its own trailing average.",
		},
		Parameters: []ParamDoc{
			{Name: "breakoutLength", Default: "20", Meaning: "Lookback for both the price-high trigger and the volume-average baseline."},
			{Name: "volumeMultiple", Default: "1.5", Meaning: "Today's volume must be at least this multiple of its trailing average to confirm."},
			{Name: "exitLength", Default: "10", Meaning: "Lookback for the exit breakdown-low trigger."},
			{Name: "positionSize", Default: "0.10 (10%)", Meaning: "Capital per position."},
		},
		EntryRule:      "close > DonchianHigh(20) AND today's volume >= 1.5x its 20-day average volume -- both the price breakout AND the volume confirmation must be true together.",
		ExitRule:       "close < DonchianLow(10).",
		PositionSizing: "Fixed 10% of capital per position.",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"A breakout on volume below 1.5x average is explicitly SKIPPED, not merely sized down -- 'more likely to fail, skip'.",
		},
	},
	"bollinger_keltner_squeeze": {
		Overview: "John Carter's 'TTM Squeeze': when Bollinger Bands (price-standard-deviation based) contract inside the Keltner Channel (ATR-based), volatility has compressed unusually tight -- a coiled spring. The signal is the RELEASE, the bar the Bollinger Bands expand back outside the Keltner Channel, direction read off price against the Keltner midline.",
		Formulas: []string{
			"BollingerBands(closes, bbPeriod, bbStdDev) vs. KeltnerChannels(candles, kcPeriod, kcMultiple) -- Keltner's middle band is an EMA of closes (not an SMA), upper/lower = middle +/- kcMultiple x ATR.",
			"squeezeOn = bbUpper < kcUpper AND bbLower > kcLower -- the Bollinger Bands sit entirely inside the Keltner Channel.",
			"Release = squeezeOn yesterday AND NOT squeezeOn today.",
		},
		Parameters: []ParamDoc{
			{Name: "bbPeriod", Default: "20", Meaning: "Bollinger Band lookback."},
			{Name: "bbStdDev", Default: "2.0", Meaning: "Bollinger Band width in standard deviations."},
			{Name: "kcPeriod", Default: "20", Meaning: "Keltner Channel lookback (also the EMA midline length)."},
			{Name: "kcMultiple", Default: "1.5", Meaning: "Keltner Channel width in ATR multiples."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "6", Meaning: "Simultaneous position cap."},
		},
		EntryRule:      "The squeeze was ON yesterday and is OFF today (a release event) AND price > Keltner midline (a bullish release, not a bearish one). Skipped once maxPositions (6) are held.",
		ExitRule:       "close < Keltner midline (the EMA(20)) -- the squeeze breakout has faded.",
		PositionSizing: "Fixed 8% of capital per position.",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"A deliberate simplification of the original TTM Squeeze indicator: direction is read off price vs. the Keltner midline rather than the full linear-regression momentum histogram Carter's original oscillator uses.",
		},
	},
	"turn_of_month": {
		Overview: "A documented calendar anomaly (Ariel 1987, replicated across multiple markets including India): equity returns cluster around month boundaries -- the last few trading days of one month through the first few of the next -- far more than a uniform distribution would predict. Trades the broad-market sleeve, not individual stocks; sits in cash the rest of the month.",
		Formulas: []string{
			"tradingDaysUntilMonthEnd(now) -- real trading days remaining in the current calendar month (weekends and NSE holidays excluded).",
			"tradingDayOfMonth(now) -- real trading days elapsed since (and including) the first trading day of the current month.",
		},
		Parameters: []ParamDoc{
			{Name: "daysBeforeMonthEnd", Default: "2", Meaning: "Enter the window this many trading days before month-end."},
			{Name: "daysAfterMonthStart", Default: "3", Meaning: "Stay in the window through this many trading days into the new month."},
			{Name: "positionSize", Default: "0.9 (90%)", Meaning: "Equity weight while inside the window."},
		},
		EntryRule:      "Inside the window: tradingDaysUntilMonthEnd < 2 OR tradingDayOfMonth <= 3 -- i.e. the last 2 trading days of the month through the first 3 of the next.",
		ExitRule:       "Outside the window: neither condition holds -- equity weight drops to 0%, 100% cash.",
		PositionSizing: "90% equity (positionSize) inside the window, 0% (all cash) outside it -- never a partial scale.",
		Rebalance:      "Evaluated daily (the window boundary can fall on any day).",
		Notes: []string{
			"A market-wide calendar effect, not a stock-picking one -- trades the broad NIFTYBEES-style domestic-equity sleeve exclusively.",
		},
	},
	"pairs_relative_rotation": {
		Overview: "A long-only redesign of classic pairs trading / statistical arbitrage. The textbook version goes long the cheap leg AND short the rich leg of two co-moving instruments; this platform permits no shorting, so instead it holds NOTHING in the rich leg and rotates 100% of allocated capital into whichever leg is currently cheap relative to the other, going to cash once the spread reverts. Defaults to TCS/Infosys, the standard textbook example of a domestically correlated NSE pair.",
		Formulas: []string{
			"spread_t = ln(closeA_t) - ln(closeB_t) -- the log-price spread between the two legs.",
			"mean and stddev of that spread over the trailing `lookbackDays` (default 60) days.",
			"z = (currentSpread - mean) / stddev -- how many standard deviations the current spread sits from its own recent mean.",
		},
		Parameters: []ParamDoc{
			{Name: "legA", Default: "TCS", Meaning: "First leg of the pair."},
			{Name: "legB", Default: "INFY", Meaning: "Second leg of the pair."},
			{Name: "lookbackDays", Default: "60", Meaning: "Spread mean/stddev measurement window."},
			{Name: "entryZ", Default: "1.5", Meaning: "Z-score magnitude required to enter."},
			{Name: "exitZ", Default: "0.3", Meaning: "Z-score magnitude the spread must revert inside to exit."},
			{Name: "positionSize", Default: "0.9 (90%)", Meaning: "Capital rotated into the cheap leg."},
		},
		EntryRule:      "z < -entryZ (1.5) -> legA is cheap relative to legB, rotate 90% of capital into legA. z > +entryZ (1.5) -> legB is cheap, rotate into legB.",
		ExitRule:       "Holding legA: exit once z >= -exitZ (0.3) (spread has reverted). Holding legB: exit once z <= exitZ (0.3).",
		PositionSizing: "90% of capital in whichever leg is currently held, 0% in the other -- never both legs at once.",
		Rebalance:      "Evaluated daily.",
		Notes: []string{
			"The pair (legA/legB) is fully configurable, not hardcoded to TCS/INFY -- any two symbols this app tracks can be substituted.",
			"No short leg exists anywhere in this strategy -- capital simply sits out of the rich leg entirely rather than shorting it, the standard long-only substitution used throughout this platform.",
		},
	},
	"adx_trend_gate": {
		Overview: "A trend-STRENGTH filter layered in front of a moving-average trend entry, rather than a trend signal on its own. Wilder's ADX measures how strongly a market is trending regardless of direction; requiring ADX above a threshold before taking a trend entry is meant to skip the whipsaw-prone choppy periods a raw crossover would otherwise trade through.",
		Formulas: []string{
			"ADX/+DI/-DI (Wilder's Average Directional Index) over `adxPeriod` candles -- Wilder-smoothed True Range, +DirectionalMovement, and -DirectionalMovement, needing 2xperiod+1 bars to fully seed. ADX itself ranges 0-100 and measures trend strength regardless of direction; +DI leading -DI supplies the direction ADX doesn't carry.",
			"trendSMA = SMA(closes, trendSMALength).",
		},
		Parameters: []ParamDoc{
			{Name: "adxPeriod", Default: "14", Meaning: "ADX/+DI/-DI smoothing window."},
			{Name: "adxThreshold", Default: "25", Meaning: "Minimum ADX to consider the market 'genuinely trending' rather than choppy."},
			{Name: "trendSMALength", Default: "50", Meaning: "Directional-confirmation moving average."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "8", Meaning: "Simultaneous position cap."},
		},
		EntryRule:      "ADX >= adxThreshold (25) AND +DI > -DI AND price > SMA(50) -- a genuine, confirmed uptrend, not a choppy range. Skipped once maxPositions (8) are held.",
		ExitRule:       "ADX < 25 OR price < SMA(50) -- the trend that justified entry has weakened.",
		PositionSizing: "Fixed 8% of capital per position, up to 8 simultaneous (64% max deployed).",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"ADX alone carries no directional information -- it's the +DI > -DI check that supplies 'which way', ADX only confirms the trend (whichever direction) is strong enough to trust.",
		},
	},
	"turtle_soup_reversal": {
		Overview: "Linda Bradford Raschke's 'Turtle Soup': a deliberate fade of the ORIGINAL Turtle system's own entry signal (see donchian_breakout). When price breaks below its trailing N-day low but closes back above that broken level within a day, the breakdown likely swept out stop-loss orders sitting just below the range (a 'stop hunt') rather than starting a real move, and often reverses hard. Only the bullish half of the original (symmetric) pattern exists here, for the long-only reason repeated across this platform.",
		Formulas: []string{
			"priorLow = DonchianLow(candles EXCLUDING yesterday, lookbackDays) -- the N-day low strictly before yesterday, the level a genuine breakdown has to clear.",
			"ATR(candles, 14) -- the stop-distance unit.",
		},
		Parameters: []ParamDoc{
			{Name: "lookbackDays", Default: "20", Meaning: "Lookback for the prior-low level a failed breakdown must have crossed."},
			{Name: "atrStopMultiple", Default: "1.5", Meaning: "ATR multiple for the trailing stop from avgCost."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "6", Meaning: "Simultaneous position cap."},
		},
		EntryRule:      "Yesterday's Low < priorLow (a genuine breakdown below the prior 20-day low) AND today's Close > priorLow (reclaimed the level the same day or next) -- the classic failed-breakdown pattern. A StopLossPrice = yesterday's Low - 0.5xATR(14) is attached at entry.",
		ExitRule:       "close < avgCost - 1.5xATR(14) -- the reversal failed to hold, ATR-based stop from the entry price.",
		PositionSizing: "Fixed 8% of capital per position, up to 6 simultaneous.",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"Only the bullish (failed-breakdown) half of Raschke's original pattern is implemented -- the bearish mirror (failed breakOUT, faded short) would require shorting, which this platform does not permit anywhere.",
		},
	},
	"ma_stack_range_breakout": {
		Overview: "ADMIN-ONLY -- exact parameters are a deliberate trade secret, never shown to customers (see this file's package doc comment). An 8/34/50-day moving-average stack sets the trend CONTEXT (not the trigger itself); the actual entry trigger is price breaking through the highest high of the 5 trading days immediately before that stack first turned bullish, within the following 5-day window, confirmed by at least double the stock's own average volume.",
		Formulas: []string{
			"maStack(closes,8,34,50): bullish = SMA(8) > SMA(34) > SMA(50); bearish = SMA(8) < SMA(34) < SMA(50).",
			"mostRecentBullishStackTrigger scans back up to entryWindowDays (5) trading days for the day the stack FIRST turned bullish (a transition, not a persisting state).",
			"rangeBreakoutHigh = highest High over the rangeDays (5) days strictly BEFORE that transition day -- the level today's High must cross, for the first time since the transition.",
			"volumeConfirms: today's Volume / VolumeSMA(prior candles, volumeLookback=20) must be >= volumeMultiple (2.0).",
			"ATR(candles, 14) -- the stop-distance unit.",
		},
		Parameters: []ParamDoc{
			{Name: "fastLength / midLength / slowLength", Default: "8 / 34 / 50", Meaning: "The three SMA periods forming the stack."},
			{Name: "rangeDays", Default: "5", Meaning: "Lookback for the pre-transition breakout-high level."},
			{Name: "entryWindowDays", Default: "5", Meaning: "How many days after the bullish transition the breakout may still trigger."},
			{Name: "volumeMultiple", Default: "2.0", Meaning: "Minimum volume confirmation multiple."},
			{Name: "volumeLookback", Default: "20", Meaning: "Average-volume baseline window."},
			{Name: "atrStopMultiple", Default: "2.0", Meaning: "ATR multiple for the stop-loss."},
			{Name: "positionSize", Default: "0.12 (12%, raised from an original 0.08)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "8 (raised from an original 6)", Meaning: "Simultaneous position cap -- 96% max deployed at these settings."},
		},
		EntryRule:      "The 8/34/50 stack turned bullish within the last 5 days; today's High is the FIRST time since that transition it has crossed the highest High of the 5 days strictly before the transition; AND today's volume is >=2.0x its 20-day average. A StopLossPrice = close - 2.0xATR(14) is attached.",
		ExitRule:       "First check to trip wins: (1) close < SMA(34) -- the earlier, more responsive mid-cross trigger. (2) The full bearish stack forms (SMA8<SMA34<SMA50) -- backstop. (3) close < avgCost - 2.0xATR(14) -- the ATR stop.",
		PositionSizing: "12% of capital per position, up to 8 simultaneous positions (96% max deployed) -- raised from an original 8%/6 (48% max deployed) after a review found the tighter sizing left more than half the account idle despite net-profitable trades.",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"TRADE SECRET: per the platform owner's explicit instruction, these exact numbers (8/34/50, 2x volume, 2.0x ATR stop, 5-day range/window) must never appear in any customer-facing strategy description -- this admin-only view is the one place they may be shown.",
			"The 8/34/50 stack originated from the platform owner observing it line up on BATA INDIA on 2026-08-05, then formalized and backtested (daily and weekly bars) before shipping.",
			"The exit logic was tightened a second time after an initial backtest: originally exited only on the full bearish stack (late, on the slow 50-day average) with no stop-loss at all; the mid-cross exit and ATR stop were both added afterward.",
		},
	},
	"ma_stack_direct_entry": {
		Overview: "ADMIN-ONLY -- same trade-secret treatment as ma_stack_range_breakout. Redesigned 2026-08-31 to the platform owner's \"direct trend entry\" spec: the 8/34/50 stack must be bullish-aligned (trend context), then price only has to sit in a defined zone around the stack -- no transition-day timing, no volume confirmation, no ATR stop. Enters far more often than either sibling; holds while the trend and a trailing average hold up.",
		Formulas: []string{
			"maStack(closes,8,34,50): bullish = SMA(8) > SMA(34) > SMA(50).",
			"Entry zone (any one): SMA(50) <= price <= SMA(8); OR price > SMA(8); OR price >= SMA(8) x (1 - pullbackTolerancePct/100).",
			"Exit (either): SMA(8) < SMA(34); OR price < SMA(close, exitAverageLength).",
		},
		Parameters: []ParamDoc{
			{Name: "fastLength / midLength / slowLength", Default: "8 / 34 / 50", Meaning: "The three SMA periods forming the stack."},
			{Name: "pullbackTolerancePct", Default: "1.0", Meaning: "How far below the fast (8) average price may still be and still count as an entry."},
			{Name: "exitAverageLength", Default: "20", Meaning: "Trailing close-average window; a close below it exits."},
			{Name: "positionSize", Default: "0.12 (12%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "8", Meaning: "Simultaneous position cap."},
		},
		EntryRule:      "The 8/34/50 SMAs are stacked bullish AND price is either within the SMA(50)..SMA(8) band, above SMA(8), or no more than pullbackTolerancePct below SMA(8). No volume filter, no StopLossPrice attached.",
		ExitRule:       "First to trip wins: (1) SMA(8) crosses below SMA(34) -- the 8-below-34 cross, not price<SMA(34). (2) price closes below its trailing exitAverageLength-candle average. No ATR stop.",
		PositionSizing: "12% of capital per position, up to 8 simultaneous (96% max deployed) -- same sizing as the range-breakout variant.",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"TRADE SECRET numbers, admin-only -- see ma_stack_range_breakout's notes.",
			"Spec says the exit average is \"20 candles after the buy\"; a strategy function has no access to its own entry bar here, so it is implemented as a trailing 20-candle SMA evaluated while held.",
			"Pre-2026-08-31 this strategy shared ma_stack_reversal_longonly's exact bullish-stack-plus-volume entry and the stackExitSignal cascade, so strategy 28's docs still describe strategies 27 and 28 as trading \"identically\" absent 28's prior-bearish gate -- that is now stale; 28 was not changed, 27 was.",
		},
	},
	"ma_stack_reversal_longonly": {
		Overview: "ADMIN-ONLY -- same trade-secret treatment. A long-only redesign of a short-and-reverse system: the original idea sells short on a bearish stack, then buys back long on a later bullish signal. This platform permits no shorting anywhere, so the bearish leg is simply skipped -- what remains is the 'buy back' leg only, gated so it only fires as a genuine REVERSAL out of a real bearish episode (not an ordinary bullish flip, which ma_stack_direct_entry already trades identically).",
		Formulas: []string{
			"Same maStack(closes,8,34,50) test.",
			"hadPriorBearish: scans the trailing bearishLookbackDays (60) for at least one day the stack was fully bearish (SMA8<SMA34<SMA50) before today's bullish flip.",
			"volumeConfirms and ATR(candles,14) identical to the other two MA-stack strategies.",
		},
		Parameters: []ParamDoc{
			{Name: "fastLength / midLength / slowLength", Default: "8 / 34 / 50", Meaning: "The three SMA periods."},
			{Name: "bearishLookbackDays", Default: "60", Meaning: "How far back a genuine bearish episode must be found to qualify this as a 'reversal'."},
			{Name: "volumeMultiple", Default: "2.0", Meaning: "Minimum volume confirmation multiple."},
			{Name: "volumeLookback", Default: "20", Meaning: "Average-volume baseline window."},
			{Name: "atrStopMultiple", Default: "2.0", Meaning: "ATR multiple for the stop-loss."},
			{Name: "positionSize", Default: "0.12 (12%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "8", Meaning: "Simultaneous position cap."},
		},
		EntryRule:      "The stack just flipped bullish TODAY (not bullish yesterday) AND the stack was genuinely fully bearish at some point in the prior 60 days AND today's volume >= 2.0x its 20-day average. Without the prior-bearish gate, every trade ma_stack_direct_entry takes would also be a trade here, since both fire off the identical bullish trigger.",
		ExitRule:       "Identical stackExitSignal cascade as the other two MA-stack strategies.",
		PositionSizing: "12% of capital per position, up to 8 simultaneous (96% max deployed).",
		Rebalance:      "Event-driven.",
		Notes: []string{
			"TRADE SECRET numbers, admin-only -- see ma_stack_range_breakout's notes.",
			"The bearish leg of the original short-and-reverse idea is not implemented at all (0x leverage / no-short policy platform-wide) -- this is the buy-back leg only.",
		},
	},
	"gold_vol_target": {
		Overview: "Volatility-targeted gold exposure: hold more GOLDBEES when its own realized volatility is calm, less when turbulent, continuously scaled. Chosen after testing three approaches against 26 years of real COMEX gold data -- binary 200-day-SMA trend following underperformed buy-and-hold, and a gold/silver ratio rotation added no measurable value; volatility targeting was the one idea that held up, improving Sharpe from 0.68 (buy-and-hold) to ~0.78-0.79 and cutting max drawdown from 44% to 37-40%.",
		Formulas: []string{
			"realizedVol = AnnualizedVolatility(GOLDBEES closes, volLookbackDays).",
			"metalWeight = min(targetVolPct / realizedVol, maxWeight), floored at 0 -- no leverage possible, capped at fully invested.",
			"No-trade band: skip the trade if |currentWeight - metalWeight| <= rebalanceBandPct.",
		},
		Parameters: []ParamDoc{
			{Name: "targetVolPct", Default: "13.0 (%)", Meaning: "Sits inside the 12-15% band that produced the best Sharpe/drawdown trade-off in the underlying research."},
			{Name: "volLookbackDays", Default: "60", Meaning: "Realized-volatility measurement window."},
			{Name: "maxWeight", Default: "1.0 (100%)", Meaning: "No-leverage ceiling."},
			{Name: "rebalanceBandPct", Default: "7.5 (%)", Meaning: "No-trade band around the target weight -- without it, re-evaluating vol daily produced 5,277 trades over 3,780 days in testing, an average 'hold' of 2,065 days (a position that never actually closes, just continuously re-sizes), which alone cut Sharpe from ~0.78 to ~0.19 via transaction-cost drag."},
		},
		EntryRule:      "No discrete entry -- weight = min(13%/realizedVol, 100%), applied whenever it drifts more than the 7.5% no-trade band from the currently-held weight.",
		ExitRule:       "N/A -- same continuous rule; a falling target weight is itself the 'exit' (partial or full).",
		PositionSizing: "Continuously scaled 0-100% based on realized volatility, never leveraged.",
		Rebalance:      "Weekly cadence, but the no-trade band suppresses most weekly re-triggers -- trades only fire on a real drift, not noise.",
		Notes: []string{
			"Two alternative approaches were tested and rejected before shipping this one: binary 200-day SMA trend following (underperformed buy-and-hold across every length tried) and a gold/silver ratio mean-reversion overlay (no measurable net value after transaction costs).",
			"Checked per-regime (five ~5-year slices, 2000-2026): improved risk-adjusted return in three, roughly a wash in two -- not a strategy that only works in one cherry-picked backtest window.",
		},
	},
	"silver_vol_target": {
		Overview: "The same volatility-targeting mechanism as gold_vol_target, applied to SILVERBEES with a target tuned to silver's naturally higher volatility (roughly double gold's) so a calm silver stretch isn't under-levered against a target sized for gold. Silver and gold are deliberately SEPARATE strategies rather than one blended fund -- Sharpe fell monotonically as silver's share of a blend rose in testing (0.79 at 100% gold down to 0.56 at 50/50).",
		Formulas: []string{
			"Identical mechanism to gold_vol_target: realizedVol = AnnualizedVolatility(SILVERBEES closes, volLookbackDays); metalWeight = min(targetVolPct/realizedVol, maxWeight); same 7.5% no-trade band.",
		},
		Parameters: []ParamDoc{
			{Name: "targetVolPct", Default: "22.0 (%)", Meaning: "Roughly double gold's 13% target, sized for silver's naturally higher volatility."},
			{Name: "volLookbackDays", Default: "60", Meaning: "Realized-volatility measurement window."},
			{Name: "maxWeight", Default: "1.0 (100%)", Meaning: "No-leverage ceiling."},
			{Name: "rebalanceBandPct", Default: "7.5 (%)", Meaning: "Same no-trade band as gold_vol_target, same rationale."},
		},
		EntryRule:      "Same continuous formula as gold_vol_target, targeting 22% realized vol instead of 13%.",
		ExitRule:       "N/A -- see gold_vol_target.",
		PositionSizing: "Continuously scaled 0-100%, never leveraged.",
		Rebalance:      "Weekly cadence with the same no-trade band.",
		Notes: []string{
			"Be honest about silver's own risk: even vol-targeted, its best measured Sharpe (~0.50 vs. 0.46 buy-and-hold) is only a modest improvement, and max drawdown stays large (51-67%) because silver's own crashes are severe and fast -- this app's own SILVERBEES history contains an unprompted ~38% top-to-bottom drawdown inside four trading days (Jan-Feb 2026). No rule tested changes that underlying fact about silver.",
			"SILVERBEES only lists from Feb 2022 in this app's own collected data (~4.5 years) -- the regime-testing research above leaned on COMEX SI=F futures data (2000-2026) for depth; a live backtest here only replays what's actually been collected for SILVERBEES itself.",
		},
	},
	"preopen_gap_fade": {
		Overview: "Trades the NSE pre-open call auction's own output: buys a stock whose 09:15 auction price came in materially BELOW yesterday's close, in the size band where gaps have historically tended to fill, once it has started recovering off that auction price. Long-only, so this only trades the weaker-evidenced 'fade a gap down' half of the documented two-sided effect (fading gap UPS, the better-documented half, would require shorting).",
		Formulas: []string{
			"gapPct = (todayOpen - prevClose) / prevClose x 100. NSE's opening print at 09:15 IS the pre-open call auction's equilibrium price -- the daily bar's Open field is that auction's own output, no separate feed needed.",
		},
		Parameters: []ParamDoc{
			{Name: "minGapDownPct / maxGapDownPct", Default: "0.75 / 3.0 (%)", Meaning: "The gap-down size band considered a real dislocation likely to fill (research cited: sub-~0.3% gaps fill ~62% of the time within 90 minutes; 1%+ gaps only ~29% of the time same-session)."},
			{Name: "entryFromMinutes / entryToMinutes", Default: "30 / 75 (~09:45-10:30)", Meaning: "Entry window -- waits for the initial direction to confirm or reverse before committing, per practitioner guidance."},
			{Name: "flattenAfterMinutes", Default: "355 (~15:10)", Meaning: "Unconditional end-of-day exit -- this strategy never holds overnight."},
			{Name: "stopBelowOpenPct", Default: "1.0 (%)", Meaning: "Stop-loss distance below the auction Open price."},
			{Name: "positionSize", Default: "0.08 (8%)", Meaning: "Capital per position."},
			{Name: "maxPositions", Default: "4", Meaning: "Simultaneous position cap."},
			{Name: "trendFilterLength", Default: "100", Meaning: "Must trade above this SMA -- a gap down inside a downtrend is the trend, not a dislocation."},
		},
		EntryRule:      "Inside the 09:45-10:30 window: gap between -3.0% and -0.75% (a down-gap in the fill-friendly band) AND price is above today's auction Open (recovery has started) but still below yesterday's close (gap not yet filled) AND price > SMA(100). A StopLossPrice = Open x (1 - 1.0%) is attached.",
		ExitRule:       "Whichever fires first: price reclaims yesterday's close (gap filled -- the whole trade thesis realized) OR price falls stopBelowOpenPct (1%) below the auction Open (sellers kept selling, thesis wrong) OR the unconditional 15:10 flatten (never held overnight).",
		PositionSizing: "Fixed 8% of capital per position, up to 4 simultaneous (32% max deployed).",
		Rebalance:      "Event-driven, intraday only.",
		Notes: []string{
			"STRUCTURAL LIMIT: this app's engine can only act 09:15-15:30 IST -- the actual pre-open auction window (09:00-09:15) is unreachable, so this strategy reads the auction's OUTPUT (the Open price) rather than trading inside the auction itself.",
			"Fills book at the newest stored bar's close, refreshed on a budget-derived interval -- a fill can land up to one poll interval stale, immaterial for a months-long hold but worth knowing for an intraday strategy like this one.",
			"This EngineKey is excluded from backtesting (models.BacktestUnsupported) -- the daily-bar backtest harness cannot honestly price an intraday, time-of-day-dependent strategy. Example trades for this strategy come from its live/paper decision journal, not a backtest run.",
		},
	},
	"overnight_drift": {
		Overview: "Holds the domestic-equity index across the close-to-open overnight gap and nothing else -- in near 15:20, out near 09:20, flat all day. The underlying research is unusually strong for something this simple: AQR (2020) found the entire US equity risk premium from 1990-2020 arrived overnight, and Indian data shows the same split (positive overnight, negative intraday returns) dating to NSE's October 2010 introduction of the pre-open call auction.",
		Formulas: []string{
			"gapPct = (todayOpen - prevClose) / prevClose x 100, measured only to report the realized overnight move -- not itself a trade condition.",
			"trendSMA = SMA(closes, trendFilterLength) -- the optional uptrend qualifier.",
		},
		Parameters: []ParamDoc{
			{Name: "symbol", Default: "AssetDomesticEquity (NIFTYBEES proxy)", Meaning: "What sleeve is held overnight."},
			{Name: "entryFromMinutes / entryToMinutes", Default: "355 / 375 (~15:10-15:30)", Meaning: "The entry (into-the-close) window."},
			{Name: "requireUptrend", Default: "true", Meaning: "Only hold overnight when price is above its long-term trend average -- the papers measure an UNCONDITIONAL average, which is a bad thing to hold at 100% during a bear market."},
			{Name: "trendFilterLength", Default: "200", Meaning: "Uptrend qualifier lookback."},
			{Name: "equityWeight", Default: "1.0 (100%)", Meaning: "Position size when held."},
		},
		EntryRule:      "Inside the 15:10-15:30 window AND (if requireUptrend) price > SMA(200): buy 100% of the sleeve to hold overnight.",
		ExitRule:       "Stateless by design: held AND currently OUTSIDE the entry window (i.e. the next morning, whenever the automation next evaluates) -- sells the entire position. Self-healing: any missed evaluation, restart, or pause still closes the position at the next check outside the window rather than leaving it stranded.",
		PositionSizing: "All-or-nothing: 100% (equityWeight) when held, 0% otherwise.",
		Rebalance:      "Event-driven, intraday-timed (only trades near the close and the next open).",
		Notes: []string{
			"THREE HONEST CAVEATS documented in the source: (1) actual entry/exit is ~15:20/~09:20, not the literal 15:30 close / 09:15 open the research measures -- this engine cannot reach either boundary minute. (2) NSE's official closing price is a 15:00-15:30 VWAP, not the last trade, so even a true 15:30 fill would differ from the number the research uses. (3) the effect is a few basis points a day -- round-trip transaction costs (this app assumes 10bps flat) plausibly consume a large fraction, or all, of the edge on a small account.",
			"This EngineKey is excluded from backtesting (models.BacktestUnsupported) -- the harness has no way to honestly model a same-day-timed entry/exit pair. Example trades come from the live/paper decision journal.",
			"Turning off requireUptrend runs the effect as published in the research (an unconditional nightly hold) rather than this platform's more conservative default.",
		},
	},
	"global_cue_gap": {
		Overview: "Buys the domestic index for the session when a strong overnight global move (read from the US cash session, standing in for the now-defunct SGX Nifty / GIFT Nifty benchmark this app cannot access) was only PARTLY transmitted into India's opening auction -- the thesis being that the remaining transmission happens intraday. Only trades the RESIDUAL gap between the overnight cue and India's actual open, never the cue or the gap on their own.",
		Formulas: []string{
			"cuePct = (US reference index's session Close - Open) / Open x 100, read from the most recent completed US session strictly before today's Indian date.",
			"impliedOpen = prevClose x (1 + cuePct/100) -- where India 'should' have opened had it transmitted the overnight move one-for-one.",
			"gapPct = (todayOpen - prevClose) / prevClose x 100 -- India's actual gap.",
			"transmitted% = max(0, gapPct/cuePct x 100) -- how much of the overnight move the opening auction actually passed through, reported in the trade reason.",
		},
		Parameters: []ParamDoc{
			{Name: "referenceSeries", Default: "US500 (RefUSLargeCap)", Meaning: "Which overnight US reference series to read; RefUSTech is the configurable alternative."},
			{Name: "minCuePct", Default: "0.5 (%)", Meaning: "Minimum overnight US move to act on -- below this, published confirmation rates fall off sharply."},
			{Name: "transmissionFloor", Default: "0.5", Meaning: "India's own gap must be under (cuePct x this fraction) -- i.e. under half the overnight move already transmitted -- to count as under-reaction."},
			{Name: "entryFromMinutes / entryToMinutes", Default: "10 / 60 (~09:25-10:15)", Meaning: "Entry window."},
			{Name: "flattenAfterMinutes", Default: "355 (~15:10)", Meaning: "Unconditional end-of-day exit -- intraday only."},
			{Name: "equityWeight", Default: "1.0 (100%)", Meaning: "Position size when held."},
		},
		EntryRule:      "cuePct >= 0.5% (a decisively positive overnight US move) AND gapPct < cuePct x 0.5 (India transmitted less than half of it) AND gapPct >= 0 (did NOT gap down against a positive cue -- that's domestic news overriding the global one, not under-reaction) AND price still below impliedOpen, within the 09:25-10:15 window.",
		ExitRule:       "price >= impliedOpen (the implied follow-through has happened -- the trade thesis is realized) OR the unconditional 15:10 flatten.",
		PositionSizing: "All-or-nothing: 100% (equityWeight) when held, 0% otherwise.",
		Rebalance:      "Event-driven, intraday only.",
		Notes: []string{
			"THIS DOES NOT READ SGX NIFTY OR GIFT NIFTY -- neither is obtainable from this app's data sources (SGX Nifty ceased to exist in July 2023; GIFT Nifty is not carried by the free Yahoo endpoint this app's collector uses). It reads the overnight US cash session instead, an honest but real substitution that loses the 21:00-03:45 UTC stretch between the US close and the Indian open that GIFT Nifty itself would cover.",
			"Deliberately NOT the same trade as preopen_gap_fade: this strategy never looks at India's gap in isolation, only at the DIFFERENCE between the overnight cue and what actually transmitted.",
			"This EngineKey is excluded from backtesting -- example trades come from the live/paper decision journal, not a backtest run.",
			"Long-only, and here that bites harder than elsewhere: the natural expression of a NEGATIVE overnight cue would be to short, so a user running this only ever gets the upside half of a genuinely two-sided signal.",
		},
	},
	"blended": {
		Overview:       "Not a single rule set of its own -- a weighted combination of other registered strategies' own outputs. Each component strategy runs its own unmodified entry/exit logic every tick; the blend combines their target weights proportionally to each component's configured share of capital.",
		Formulas:       []string{"Blended weight for a symbol = sum over every component strategy of (that component's own TargetWeight for the symbol x that component's configured Weight share)."},
		Parameters:     []ParamDoc{{Name: "components", Default: "(none)", Meaning: "A list of {strategy_id, name, engine_key, weight, config} entries, snapshotted at blend-creation time -- not re-resolved from the marketplace on every tick, so a deployed blend's behavior stays stable even if a component's own defaults later change."}},
		EntryRule:      "Whatever each component strategy's own entry rule says -- look up that component's own EngineKey in this map.",
		ExitRule:       "Whatever each component strategy's own exit rule says.",
		PositionSizing: "Each component's target weight is scaled by its configured share of this blend's total capital.",
		Rebalance:      "Whichever component requires the most frequent evaluation drives the blend's overall cadence.",
		Notes: []string{
			"There is no fixed formula to document for 'blended' itself -- read each component's own entry in this map for its real mechanics.",
		},
	},
	"custom_rule_v1": {
		Overview:       "User-composed via the Phase 2 Custom Strategy Builder (marketplace/build.tsx): entry/exit condition trees built from a fixed set of indicator primitives, with no user-supplied code ever executed. Stored per-strategy in Strategy.Config as a rule tree rather than as fixed Go logic -- every deployment of this EngineKey can have entirely different actual rules.",
		Formulas:       []string{"Entirely user-defined per deployment -- a RuleCondition tree comparing two RuleExpr indicator expressions (SMA/EMA/RSI/MACD/Bollinger/price/volume primitives, with crossed_above/crossed_below/greater_than/less_than comparators) for entry, and a separate tree for exit."},
		Parameters:     []ParamDoc{{Name: "(rule tree)", Default: "(none -- user-defined)", Meaning: "Every parameter (which indicators, which periods, which thresholds) is chosen per-deployment through the visual builder, not fixed in Go source."}},
		EntryRule:      "Whatever the user's own Entry rule tree evaluates to for a given strategy row -- read Strategy.Config (or the frontend's rule-format.ts describeCustomRule renderer, which already turns the stored tree into plain English) for that specific strategy's actual rules.",
		ExitRule:       "Same -- entirely defined by that strategy row's own Exit rule tree.",
		PositionSizing: "Fixed per-deployment sizing configured in the builder, not a single platform-wide default.",
		Rebalance:      "Event-driven -- rule trees are re-evaluated every tick, same as the fixed-logic event-driven strategies.",
		Notes: []string{
			"Because the actual rules vary per strategy row, there is nothing more specific this shared explainer can say -- the real content lives in each individual custom strategy's own stored Config.",
			"Only the rule-based tier of the Custom Strategy Builder exists (fixed indicator primitives, no arbitrary code). A sandboxed dynamic-execution tier (e.g. WASM) was scoped for later and has not been built.",
		},
	},
}
