package database

import (
	"encoding/json"
	"ruleforge/internal/models"

	"go.uber.org/zap"
)

// seedStrategy describes one of the ten marketplace strategies for the
// initial DB seed. Config carries every user-tunable parameter the engine
// (internal/engine/strategies.go) actually reads -- nothing here is
// decorative. Stats is deliberately left as {"backtest_status":"pending"}
// rather than a fabricated CAGR/Sharpe/MaxDD, because this codebase does not
// yet have a real backtesting engine (see RuleForge_Post_Validation_Roadmap.md,
// Phase 0, item 2). Ship real backtested numbers once that exists -- don't
// hand-type placeholder performance figures onto a marketplace card.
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
}

var seedStrategies = []seedStrategy{
	{
		Name:            "Momentum Rotation",
		EngineKey:       "momentum_12_1",
		Category:        "Momentum",
		Description:     "Buys the market's current leaders, rotates out when they lose their edge.",
		LongDescription: "Ranks the tracked universe by trailing 12-month return (excluding the most recent month) and holds the top-ranked names, with an optional 200-day trend filter. Rebalances periodically. Based on Jegadeesh & Titman (1993) and decades of cross-market replication.",
		Config: map[string]interface{}{
			"holdings": 8, "trendFilter": true, "maxSingleWeight": 0.20, "rebalanceMinutes": 60,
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
			"smaLength": 200, "rebalanceMinutes": 240,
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
		LongDescription: "Joel Greenblatt's Magic Formula: ranks eligible non-financial, non-utility stocks by Earnings Yield (EBIT/EV) and Return on Capital (EBIT/capital employed), buys the best combined rank, rebalances annually. Uses simulated fundamentals until a real data feed is connected -- see engine/fundamentals.go.",
		Config: map[string]interface{}{
			"holdings": 10, "rebalanceMinutes": 480,
		},
		RiskLevel: "medium", HoldingPeriod: "position", MinCapital: 300000,
	},
	{
		Name:            "Quality Value Screen",
		EngineKey:       "piotroski_fscore",
		Category:        "Quality",
		Description:     "Buys cheap stocks that are provably getting healthier, not just cheap.",
		LongDescription: "Piotroski F-Score: within the cheapest quintile by book-to-market, scores each stock on nine accounting health checks (profitability, cash flow quality, deleveraging, efficiency) and buys only the highest scorers. Uses simulated fundamentals until a real data feed is connected.",
		Config: map[string]interface{}{
			"minFScore": 8, "rebalanceMinutes": 480,
		},
		RiskLevel: "medium-high", HoldingPeriod: "position", MinCapital: 300000,
	},
	{
		Name:            "Sector Leader Rotation",
		EngineKey:       "sector_rotation",
		Category:        "Sector Rotation",
		Description:     "Holds the market's 2-3 strongest sectors, rotates out when leadership changes.",
		LongDescription: "Ranks sectors by combined 3-/6-month relative return and holds the top-ranked group, split equally across each sector's constituent stocks. Based on Sam Stovall's sector rotation work and Moskowitz & Grinblatt (1999) on industry momentum.",
		Config: map[string]interface{}{
			"sectorsHeld": 3, "rebalanceMinutes": 60,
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
			"holdings": 10, "inverseVolWeighting": true, "rebalanceMinutes": 120, "sizingModel": "fixed_fractional",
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
			"rebalanceMinutes": 240,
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
			"rebalanceBandPct": 5.0, "rebalanceMinutes": 360,
		},
		RiskLevel: "very-low", HoldingPeriod: "position", MinCapital: 10000,
	},
}

// SeedStrategies upserts the ten marketplace strategies by EngineKey, so it's
// safe to call on every startup: existing rows are updated (in case Config
// defaults changed), nothing is duplicated, and no user-created strategies
// (AuthorID != nil, once that feature exists) are touched.
func SeedStrategies() {
	for _, s := range seedStrategies {
		configJSON, _ := json.Marshal(s.Config)
		statsJSON, _ := json.Marshal(map[string]interface{}{"backtest_status": "pending"})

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
		if err := DB.Save(&existing).Error; err != nil {
			zap.L().Error("failed to update seeded strategy", zap.String("engineKey", s.EngineKey), zap.Error(err))
		}
	}
	zap.L().Info("Strategy seed complete", zap.Int("count", len(seedStrategies)))
}
