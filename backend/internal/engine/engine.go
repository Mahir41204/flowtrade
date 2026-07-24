package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"ruleforge/internal/database"
	"ruleforge/internal/marketdata"
	"ruleforge/internal/models"
	"ruleforge/internal/risk"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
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

// buildUniverseCandles fetches ~400 daily bars for every NSE symbol and every
// synthetic asset-class proxy ONCE per tick, shared across every automation
// evaluated in that tick -- both by the Strategy Engine (signal generation)
// and the Risk Engine (correlation/volatility checks), so neither
// recomputes the same candle series independently.
func buildUniverseCandles() map[string][]marketdata.Candle {
	out := make(map[string][]marketdata.Candle, len(marketdata.NSESymbols)+len(marketdata.AssetClasses))
	for _, sym := range marketdata.NSESymbols {
		out[sym.Ticker] = marketdata.GetCandles(sym.Ticker, 400, dayMs)
	}
	for _, a := range marketdata.AssetClasses {
		out[a.Key] = marketdata.GetAssetCandles(a.Key, 400, dayMs)
	}
	return out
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
	if err := database.DB.Preload("Strategy").Where("status = ?", "running").Find(&automations).Error; err != nil {
		s.logger.Error("Failed to fetch running automations", zap.Error(err))
		return
	}
	if len(automations) == 0 {
		return
	}

	universeCandles := buildUniverseCandles()
	now := time.Now()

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

		cfg := ParseStrategyConfig(auto.Strategy.Config)
		ctx := StrategyContext{
			Universe:         marketdata.NSESymbols,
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

		actedThisTick := false

		for _, target := range result.Targets {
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

			if !decision.Approved {
				riskEvalJSON, _ := json.Marshal(decision)
				price := marketdata.PriceAtAny(target.Symbol, now.UnixMilli())
				guessSide := "buy"
				if pos, ok := posMap[target.Symbol]; ok && price > 0 && target.TargetWeight*auto.Capital < pos.Qty*price {
					guessSide = "sell"
				}
				database.DB.Create(&models.Order{
					ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: auto.Mode,
					Symbol: target.Symbol, Side: guessSide, OrderType: "market", Qty: 0,
					Status: "rejected", Reason: decision.Reason, RiskEval: string(riskEvalJSON),
				})
				continue
			}
			if decision.FinalSide == "" || decision.FinalQty <= 0 {
				continue // approved no-op (already at target / below minimum increment)
			}

			actedThisTick = true
			price := marketdata.PriceAtAny(target.Symbol, now.UnixMilli())
			if price <= 0 {
				continue
			}

			riskEvalJSON, _ := json.Marshal(decision)
			order := models.Order{
				ID: uuid.New(), UserID: auto.UserID, AutomationID: &auto.ID, Mode: auto.Mode,
				Symbol: target.Symbol, Side: decision.FinalSide, OrderType: "market", Qty: decision.FinalQty,
				StopPrice: target.StopLossPrice, AlgoID: decision.AlgoID, Status: "filled",
				Reason: target.Reason, RiskEval: string(riskEvalJSON),
			}
			database.DB.Create(&order)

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
				"strategy":      auto.Strategy.Name,
				"reason":        target.Reason,
				"triggeredRule": target.TriggeredRule,
				"sizingModel":   decision.SizingModel,
				"sizingReason":  decision.SizingReason,
				"algoId":        decision.AlgoID,
				"riskStages":    decision.Stages,
				"executionTs":   time.Now().Format(time.RFC3339),
			})
			database.DB.Create(&models.Trade{
				ID: uuid.New(), UserID: auto.UserID, OrderID: &order.ID, AutomationID: &auto.ID, Mode: auto.Mode,
				Symbol: target.Symbol, Side: decision.FinalSide, Qty: decision.FinalQty, Price: price, PnL: pnl,
				Explanation: string(explanation),
			})

			title := fmt.Sprintf("Bought %.0f %s @ Rs.%.2f", decision.FinalQty, target.Symbol, price)
			if decision.FinalSide == "sell" {
				title = fmt.Sprintf("Sold %.0f %s @ Rs.%.2f", decision.FinalQty, target.Symbol, price)
			}
			meta, _ := json.Marshal(map[string]interface{}{"symbol": target.Symbol, "pnl": pnl})
			database.DB.Create(&models.Notification{
				ID: uuid.New(), UserID: auto.UserID, Kind: "trade_executed", Title: title,
				Body: fmt.Sprintf("%s -- %s", auto.Strategy.Name, target.Reason), Meta: string(meta),
			})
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
