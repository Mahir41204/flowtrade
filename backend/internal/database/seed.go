package database

import (
	"encoding/json"
	"ruleforge/internal/models"

	"go.uber.org/zap"
)

// seedStrategy describes one of the twenty-two marketplace strategies for the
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
}

var seedStrategies = []seedStrategy{
	{
		Name:            "Momentum Rotation",
		EngineKey:       "momentum_12_1",
		Category:        "Momentum",
		Description:     "Buys the market's current leaders, rotates out when they lose their edge.",
		LongDescription: "Ranks the tracked universe by trailing 12-month return (excluding the most recent month) and holds the top-ranked names, with an optional 200-day trend filter. Rebalances periodically. Based on Jegadeesh & Titman (1993) and decades of cross-market replication.",
		Config: map[string]interface{}{
			"holdings": 8, "trendFilter": true, "maxSingleWeight": 0.20, "rebalanceMinutes": 43200,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 100000,
	},
	{
		Name:            "Trend Guardian",
		EngineKey:       "trend_200sma",
		Category:        "Trend Following",
		Description:     "Stays invested while the market trends up, steps aside when it turns down.",
		LongDescription: "The classic 200-day moving average timing model: long domestic equity while price is above its 200-day SMA, into a safety/cash sleeve when it isn't. Based on Brock/Lakonishok/LeBaron (1992) and Faber (2007).",
		Config: map[string]interface{}{
			"smaLength": 200, "rebalanceMinutes": 43200,
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 10000,
	},
	{
		Name:            "Quick Rebound",
		EngineKey:       "rsi2_mean_reversion",
		Category:        "Mean Reversion",
		Description:     "Buys sharp, short-lived dips in stocks that are otherwise trending up.",
		LongDescription: "Connors RSI(2) mean reversion: buys when a 2-day RSI shows a sharp oversold reading while the stock remains above its 200-day trend filter, exits on RSI recovery or a reclaim of the 5-day average. High trade frequency -- review tax/cost impact before activating.",
		Config: map[string]interface{}{
			"rsiEntry": 10, "rsiExit": 70, "positionSize": 0.08, "maxPositions": 6,
		},
		RiskLevel: "medium", HoldingPeriod: "intraday", MinCapital: 200000,
	},
	{
		Name:            "Breakout Rider",
		EngineKey:       "donchian_breakout",
		Category:        "Breakout",
		Description:     "Buys new highs, cuts losses fast, lets winners run.",
		LongDescription: "The Turtle Trading System: buys a new 20-day high, exits on a 10-day low or a 2xATR stop. Position sizing (how large each trade is, given its stop distance) is handled by the Risk Engine's ATR sizing model, not by this strategy -- see your account risk settings for the risk-per-trade percentage this uses. Historically a low win rate offset by large average winners -- read before activating.",
		Config: map[string]interface{}{
			"entryChannel": 20, "exitChannel": 10, "atrStopMultiple": 2.0, "maxSingleWeight": 0.15, "sizingModel": "atr",
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 300000,
	},
	{
		Name:            "Magic Formula",
		EngineKey:       "magic_formula",
		Category:        "Value",
		Description:     "Buys statistically cheap businesses that are also good at making money.",
		LongDescription: "Joel Greenblatt's Magic Formula: ranks eligible non-financial, non-utility stocks by Earnings Yield (EBIT/EV) and Return on Capital (EBIT/capital employed), buys the best combined rank, rebalances annually. PAPER MODE ONLY: the financial-statement inputs it ranks on are generated, not real (see marketdata/fundamentals.go) -- the ranking math runs for real, but against invented EBIT, debt and book values, so it must not allocate money. Connect a real fundamentals feed before this can be deployed anywhere but paper.",
		Config: map[string]interface{}{
			"holdings": 10, "rebalanceMinutes": 525600,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 300000,
		DataQuality: models.DataQualitySimulatedFundamentals,
	},
	{
		Name:            "Quality Value Screen",
		EngineKey:       "piotroski_fscore",
		Category:        "Quality",
		Description:     "Buys cheap stocks that are provably getting healthier, not just cheap.",
		LongDescription: "Piotroski F-Score: within the cheapest quintile by book-to-market, scores each stock on nine accounting health checks (profitability, cash flow quality, deleveraging, efficiency) and buys only the highest scorers. PAPER MODE ONLY: all nine signals are generated rather than read from real filings (see marketdata/fundamentals.go), so the scores are internally consistent but describe no actual company. Connect a real fundamentals feed before this can be deployed anywhere but paper.",
		Config: map[string]interface{}{
			"minFScore": 8, "rebalanceMinutes": 525600,
		},
		RiskLevel: "medium-high", HoldingPeriod: "position", MinCapital: 300000,
		DataQuality: models.DataQualitySimulatedFundamentals,
	},
	{
		Name:            "Sector Leader Rotation",
		EngineKey:       "sector_rotation",
		Category:        "Sector Rotation",
		Description:     "Holds the market's 2-3 strongest sectors, rotates out when leadership changes.",
		LongDescription: "Ranks sectors by combined 3-/6-month relative return and holds the top-ranked group, split equally across each sector's constituent stocks. Based on Sam Stovall's sector rotation work and Moskowitz & Grinblatt (1999) on industry momentum.",
		Config: map[string]interface{}{
			"sectorsHeld": 3, "rebalanceMinutes": 43200,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 100000,
	},
	{
		Name:            "Calm Compounder",
		EngineKey:       "low_volatility",
		Category:        "Volatility",
		Description:     "Holds the market's steadiest large-caps, built for smoother returns, not the fastest ones.",
		LongDescription: "Low-volatility factor investing: ranks the universe by trailing 12-month realized volatility and holds the calmest names, inverse-volatility weighted by default. Based on Ang et al. (2006) and Frazzini & Pedersen's 'Betting Against Beta' (2014).",
		Config: map[string]interface{}{
			"holdings": 10, "inverseVolWeighting": true, "rebalanceMinutes": 131040, "sizingModel": "fixed_fractional",
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 50000,
	},
	{
		Name:            "Dual Momentum Allocator",
		EngineKey:       "dual_momentum_gem",
		Category:        "ETF Rotation",
		Description:     "Holds whichever market is winning, and steps entirely to safety when nothing is.",
		LongDescription: "Gary Antonacci's Global Equities Momentum, India-adapted: holds domestic equity, international equity, or a safety asset -- whichever has the best trailing 12-month return -- and moves fully to safety if neither equity leg is beating cash. Built-in bear-market switch.",
		Config: map[string]interface{}{
			"rebalanceMinutes": 43200,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 10000,
	},
	{
		Name:            "All-Weather Core",
		EngineKey:       "permanent_portfolio",
		Category:        "Portfolio Allocation",
		Description:     "One-quarter each in stocks, bonds, gold, and cash; rebalanced automatically, built to handle any economic season.",
		LongDescription: "Harry Browne's Permanent Portfolio: a fixed 25/25/25/25 split across domestic equity, long-duration government bonds, gold, and cash/short-duration debt, rebalanced back to target whenever any sleeve drifts beyond a configurable band. No market timing or stock picking at all.",
		Config: map[string]interface{}{
			"rebalanceBandPct": 5.0, "rebalanceMinutes": 131040,
		},
		RiskLevel: "very-low", HoldingPeriod: "position", MinCapital: 10000,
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
		Description:     "Buys when a stock's 50-day average overtakes its 200-day average, one of the oldest trend signals there is.",
		LongDescription: "The classic golden cross / death cross: buys when the 50-day moving average crosses above the 200-day average, sells on the reverse crossover. Applied per-stock across the tracked universe, not to a single index proxy. A trend-CONFIRMATION signal -- it trades later than a raw breakout, in exchange for filtering out more false starts.",
		Config: map[string]interface{}{
			"fastLength": 50, "slowLength": 200, "positionSize": 0.10, "rebalanceMinutes": 1440,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 100000,
	},
	{
		Name:            "Momentum Shift",
		EngineKey:       "macd_crossover",
		Category:        "Momentum",
		Description:     "Buys when a stock's MACD line crosses above its own signal line -- a momentum shift, not just a price move.",
		LongDescription: "Gerald Appel's MACD (12/26/9): buys when the MACD line (12-day EMA minus 26-day EMA) crosses above its 9-day signal line, sells on the reverse. Reacts to the RATE of trend change rather than price level, so it can trigger earlier than a moving-average crossover on the same stock.",
		Config: map[string]interface{}{
			"fastPeriod": 12, "slowPeriod": 26, "signalPeriod": 9, "positionSize": 0.10, "rebalanceMinutes": 1440,
		},
		RiskLevel: "medium-high", HoldingPeriod: "swing", MinCapital: 100000,
	},
	{
		Name:            "Band Snapback",
		EngineKey:       "bollinger_mean_reversion",
		Category:        "Mean Reversion",
		Description:     "Buys a statistically stretched dip -- a close below the lower Bollinger Band -- in stocks still trading above their longer trend.",
		LongDescription: "John Bollinger's bands (20-day average, 2 standard deviations): buys a close below the lower band while price remains above a 50-day trend filter, exits back at the middle band. Bands scale with each stock's own volatility, unlike a fixed indicator threshold -- a 'stretched' move means something different for a calm stock than a wild one.",
		Config: map[string]interface{}{
			"period": 20, "stdDev": 2.0, "positionSize": 0.08, "maxPositions": 6, "trendFilterLength": 50,
		},
		RiskLevel: "medium", HoldingPeriod: "intraday", MinCapital: 150000,
	},
	{
		Name:            "New High Club",
		EngineKey:       "fifty_two_week_high",
		Category:        "Momentum",
		Description:     "Buys stocks trading near their 52-week high -- strength close to a fresh high tends to keep going.",
		LongDescription: "George & Hwang (2004, 'The 52-Week High and Momentum Investing'): nearness to a 52-week high predicts continuation, distinct from ranking by trailing return magnitude. Buys any stock within a configurable band of its own high-water mark, exits once it's fallen meaningfully below it -- no cross-stock ranking, every qualifying name is bought.",
		Config: map[string]interface{}{
			"lookbackDays": 252, "entryWithinPct": 5.0, "exitBelowPct": 15.0, "positionSize": 0.10, "maxPositions": 8, "rebalanceMinutes": 43200,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 150000,
	},
	{
		Name:            "Triple Trend Confirm",
		EngineKey:       "triple_ma_alignment",
		Category:        "Trend Following",
		Description:     "Only buys once three moving averages line up in bullish order -- a slower, more confirmed trend entry.",
		LongDescription: "Requires a short (10-day), medium (30-day), and long (100-day) moving average to be stacked short > mid > long before entering -- a stronger confirmation filter than any single crossover. Trades less often than a two-average crossover and enters later, in exchange for fewer false signals.",
		Config: map[string]interface{}{
			"shortLength": 10, "midLength": 30, "longLength": 100, "positionSize": 0.10, "rebalanceMinutes": 1440,
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 100000,
	},
	{
		Name:            "Contrarian Rotation",
		EngineKey:       "short_term_reversal",
		Category:        "Mean Reversion",
		Description:     "Buys this week's worst performers across the universe, betting on a short-term bounce.",
		LongDescription: "Jegadeesh (1990) documented short-horizon (weekly) return reversal -- the opposite effect from the 3-12 month CONTINUATION his later work with Titman found for the same kind of input. Ranks the universe by trailing 5-day return and buys the worst performers, no trend filter at all -- purely a cross-sectional rank, rebalanced weekly.",
		Config: map[string]interface{}{
			"lookbackDays": 5, "holdings": 6, "minHistory": 260, "rebalanceMinutes": 10080,
		},
		RiskLevel: "high", HoldingPeriod: "intraday", MinCapital: 150000,
	},
	{
		Name:            "Volatility Throttle",
		EngineKey:       "volatility_targeted_allocation",
		Category:        "Volatility",
		Description:     "Holds more equity when markets are calm, less when they're turbulent -- exposure scales with risk, not a fixed split.",
		LongDescription: "A staple CTA/risk-parity technique: equity weight = target volatility / trailing realized volatility, capped at fully invested, continuously scaled rather than a binary on/off switch. Calmer markets get more equity exposure, turbulent ones automatically get less, all in domestic equity vs. cash.",
		Config: map[string]interface{}{
			"targetVolPct": 15.0, "volLookbackDays": 20, "maxEquityWeight": 1.0, "rebalanceMinutes": 10080,
		},
		RiskLevel: "low", HoldingPeriod: "position", MinCapital: 10000,
	},
	{
		Name:            "Volatility Breakout",
		EngineKey:       "atr_channel_breakout",
		Category:        "Breakout",
		Description:     "Buys a breakout above a volatility-adjusted channel -- Keltner-style, not a fixed price band.",
		LongDescription: "Chester Keltner's channel concept: a moving average plus a multiple of Average True Range, rather than Bollinger's standard deviation of price. Buys a close above (20-day average + 2x ATR), exits back inside the average. The entry bar moves with both trend and volatility, not just the highest recent print.",
		Config: map[string]interface{}{
			"smaLength": 20, "atrLength": 20, "atrMultiple": 2.0, "positionSize": 0.10, "sizingModel": "atr",
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 150000,
	},
	{
		Name:            "Hot Streak",
		EngineKey:       "consecutive_up_streak",
		Category:        "Momentum",
		Description:     "Buys stocks on a multi-day winning streak, in an established uptrend -- a pure momentum-burst signal.",
		LongDescription: "Counts consecutive higher daily closes rather than measuring return magnitude or a moving-average relationship -- a short-horizon momentum-burst signal built entirely on the direction of daily closes, filtered to stocks already above their 100-day average. Exits the day the streak breaks.",
		Config: map[string]interface{}{
			"minStreakDays": 4, "positionSize": 0.08, "maxPositions": 6, "trendFilterLength": 100,
		},
		RiskLevel: "high", HoldingPeriod: "intraday", MinCapital: 150000,
	},
	{
		Name:            "Confirmed Breakout",
		EngineKey:       "volume_confirmed_breakout",
		Category:        "Breakout",
		Description:     "Buys new highs, but only when trading volume backs up the move -- skips breakouts nobody shows up for.",
		LongDescription: "Same new-20-day-high channel as a classic Donchian breakout, with one added filter: the breakout day's volume must be a multiple of its own trailing average. A classical technical-analysis screen -- a price breakout on thin volume is far more likely to fail than one with real participation behind it.",
		Config: map[string]interface{}{
			"breakoutLength": 20, "volumeMultiple": 1.5, "exitLength": 10, "positionSize": 0.10,
		},
		RiskLevel: "high", HoldingPeriod: "swing", MinCapital: 150000,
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
		LongDescription: "Volatility-targeted long-only gold exposure: weight = target volatility / trailing realized volatility, capped at fully invested (this platform permits no leverage). Backtested on 26 years of real gold data (2000-2026): improved Sharpe from 0.68 (buy-and-hold) to ~0.78 and cut max drawdown from 44% to ~37-40%, checked across five separate ~5-year regimes rather than one cherry-picked window. Deliberately does NOT use a binary trend filter (tested worse than buy-and-hold on this data) or gold/silver ratio rotation (tested no better than a static split, net of costs) -- see the strategy's own code comments for the numbers.",
		Config: map[string]interface{}{
			"targetVolPct": 13.0, "volLookbackDays": 60, "maxWeight": 1.0, "rebalanceBandPct": 7.5, "rebalanceMinutes": 10080,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 50000,
	},
	{
		Name:            "Silver Vol-Target",
		EngineKey:       "silver_vol_target",
		Category:        "Volatility",
		Description:     "Same volatility-targeting mechanism as Gold Vol-Target, tuned to silver's naturally higher, spikier volatility.",
		LongDescription: "Volatility-targeted long-only silver exposure: same mechanism as Gold Vol-Target (weight = target volatility / trailing realized volatility, no leverage), with a higher target vol band tuned to silver's own historical volatility, roughly double gold's. Improves Sharpe modestly over buy-and-hold (~0.50 vs ~0.46 on 26 years of data) but max drawdown stays large (51-67%) -- silver's own crashes are fast and severe (COMEX fell ~18% in one session in Sept 2011; SILVERBEES itself fell ~38% top-to-bottom in four trading days in Jan-Feb 2026) and no rule tested changes that. Size this smaller than a gold allocation, or skip it, if that drawdown profile doesn't fit your risk tolerance.",
		Config: map[string]interface{}{
			"targetVolPct": 22.0, "volLookbackDays": 60, "maxWeight": 1.0, "rebalanceBandPct": 7.5, "rebalanceMinutes": 10080,
		},
		RiskLevel: "high", HoldingPeriod: "position", MinCapital: 50000,
	},
}

// SeedStrategies upserts the twenty-two marketplace strategies by EngineKey, so it's
// safe to call on every startup: existing rows are updated (in case Config
// defaults changed), nothing is duplicated, and no user-created strategies
// (AuthorID != nil, once that feature exists) are touched.
func SeedStrategies() {
	for _, s := range seedStrategies {
		configJSON, _ := json.Marshal(s.Config)
		statsJSON, _ := json.Marshal(map[string]interface{}{"backtest_status": "pending"})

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
				IsPublic:        true,
			}
			if err := DB.Create(&strat).Error; err != nil {
				zap.L().Error("failed to seed strategy", zap.String("engineKey", s.EngineKey), zap.Error(err))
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
		if err := DB.Save(&existing).Error; err != nil {
			zap.L().Error("failed to update seeded strategy", zap.String("engineKey", s.EngineKey), zap.Error(err))
		}
	}
	zap.L().Info("Strategy seed complete", zap.Int("count", len(seedStrategies)))
}
