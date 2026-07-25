package api

import (
	"ruleforge/internal/api/handlers"
	"ruleforge/internal/api/middleware"
	"time"

	"github.com/gin-gonic/gin"
)

func SetupRoutes(r *gin.Engine) {
	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok", "runtime": false})
	})

	apiGroup := r.Group("/api")
	{
		authHandler := &handlers.AuthHandler{}
		authGroup := apiGroup.Group("/auth")
		// 10 attempts/minute/IP across register+login+refresh: generous for
		// a real user who mistypes a password a couple of times, tight
		// enough to make credential-stuffing/brute-force impractical.
		authGroup.Use(middleware.RateLimit(10, time.Minute))
		{
			authGroup.POST("/register", authHandler.Register)
			authGroup.POST("/login", authHandler.Login)
			authGroup.POST("/refresh", authHandler.Refresh)
		}

		// Protected routes
		protected := apiGroup.Group("")
		protected.Use(middleware.JWTAuth())
		{
			// User
			userHandler := &handlers.UserHandler{}
			protected.GET("/user/profile", userHandler.GetProfile)
			protected.POST("/user/profile", userHandler.UpdateProfile)
			protected.GET("/user/role", userHandler.GetRole)
			protected.GET("/me", func(c *gin.Context) {
				userID, _ := c.Get("user_id")
				role, _ := c.Get("role")
				c.JSON(200, gin.H{"user_id": userID, "role": role})
			})

			// Portfolios
			portfolioHandler := &handlers.PortfolioHandler{}
			protected.GET("/portfolios", portfolioHandler.GetAll)
			protected.GET("/portfolios/paper", portfolioHandler.GetPaper)
			protected.GET("/portfolios/history", portfolioHandler.GetHistory)

			// Positions
			positionHandler := &handlers.PositionHandler{}
			protected.GET("/positions", positionHandler.GetAll)

			// Brokers
			brokerHandler := &handlers.BrokerHandler{}
			protected.GET("/brokers", brokerHandler.GetAll)
			protected.POST("/brokers", brokerHandler.Connect)
			protected.DELETE("/brokers/:id", brokerHandler.Delete)
			protected.GET("/brokers/:id/account", brokerHandler.GetAccount)
			protected.PATCH("/brokers/:id/auto-trading", brokerHandler.ToggleAutoTrading)

			// Model A (hosted login, default -- see broker.HostedLoginBroker).
			// Under a distinct "hosted-login" static segment rather than
			// nested as /brokers/:broker/... -- gin's router requires every
			// route sharing a wildcard position to use the same param name,
			// and that position is already ":id" above.
			protected.GET("/brokers/hosted-login/:broker/url", brokerHandler.HostedLoginURL)
			protected.POST("/brokers/hosted-login/:broker/callback", brokerHandler.CompleteHostedLogin)

			// Motilal Oswal's own market data (separate from /market/* --
			// see handlers/motilal.go). Scoped to a connection (:id), not
			// global -- MO requires a per-user login for market data too.
			motilalHandler := &handlers.MotilalHandler{}
			motilalGroup := protected.Group("/brokers/:id")
			motilalGroup.Use(middleware.RateLimit(30, time.Minute))
			{
				motilalGroup.GET("/quotes", motilalHandler.GetQuotes)
				motilalGroup.GET("/candles", motilalHandler.GetCandles)
			}

			// Risk
			riskHandler := &handlers.RiskHandler{}
			protected.GET("/risk", riskHandler.GetSettings)
			protected.POST("/risk", riskHandler.UpdateSettings)

			// Strategies
			strategyHandler := &handlers.StrategyHandler{}
			protected.GET("/strategies", strategyHandler.GetPublic)
			protected.GET("/strategies/:id", strategyHandler.GetById)
			protected.GET("/strategies/favorites", strategyHandler.GetUserFavorites)
			protected.POST("/strategies/favorites/toggle", strategyHandler.ToggleFavorite)

			// Automations
			automationHandler := &handlers.AutomationHandler{}
			protected.GET("/automations", automationHandler.GetAll)
			protected.POST("/automations", automationHandler.Create)
			protected.PATCH("/automations/:id/status", automationHandler.UpdateStatus)

			// Trades
			tradeHandler := &handlers.TradeHandler{}
			protected.GET("/trades", tradeHandler.GetAll)
			protected.POST("/trades/manual", handlers.NewManualTradeHandler().Place)

			// Orders
			orderHandler := &handlers.OrderHandler{}
			protected.GET("/orders", orderHandler.GetAll)

			// Notifications
			notificationHandler := &handlers.NotificationHandler{}
			protected.GET("/notifications", notificationHandler.GetAll)
			protected.POST("/notifications/mark-read", notificationHandler.MarkAllRead)

			// Watchlist
			watchlistHandler := &handlers.WatchlistHandler{}
			protected.GET("/watchlist", watchlistHandler.GetAll)
			protected.POST("/watchlist", watchlistHandler.Add)
			protected.DELETE("/watchlist/:symbol", watchlistHandler.Remove)

			// Market data (live quotes/candles, see internal/livemarket).
			// Rate-limited per IP on top of the service's own global,
			// shared-across-all-users token bucket -- that shared bucket
			// protects the upstream API's quota; this protects against one
			// client alone exhausting it for everyone else.
			marketHandler := &handlers.MarketHandler{}
			marketGroup := protected.Group("/market")
			marketGroup.Use(middleware.RateLimit(30, time.Minute))
			{
				marketGroup.GET("/symbols", marketHandler.GetSymbols)
				marketGroup.GET("/quote", marketHandler.GetQuote)
				marketGroup.GET("/quotes", marketHandler.GetQuotes)
				marketGroup.GET("/candles", marketHandler.GetCandles)
			}

			// Admin Group
			adminGroup := protected.Group("/admin")
			adminGroup.Use(middleware.RequireRole("admin"))
			{
				adminHandler := &handlers.AdminHandler{}
				adminGroup.GET("/dashboard", adminHandler.GetDashboard)
				adminGroup.GET("/automations", adminHandler.GetAutomations)
				adminGroup.GET("/trades", adminHandler.GetTrades)
				adminGroup.GET("/brokers", adminHandler.GetBrokerConnections)
				adminGroup.GET("/risk-events", adminHandler.GetRiskEvents)
				adminGroup.POST("/halt-automations", adminHandler.HaltAutomations)
			}
		}
	}
}
