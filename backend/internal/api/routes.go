package api

import (
	"flowtrade/internal/api/handlers"
	"flowtrade/internal/api/middleware"
	"flowtrade/internal/models"
	"time"

	"github.com/gin-gonic/gin"
)

func SetupRoutes(r *gin.Engine) {
	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok", "runtime": false})
	})
	// Prometheus scrape endpoint -- see handlers.Metrics's doc comment for
	// how it's gated (a static bearer token, not this app's session JWTs).
	r.GET("/metrics", handlers.Metrics)
	// Persona identity-verification result callback -- see
	// handlers.PersonaWebhook's doc comment for how it's gated (an HMAC
	// signature, not this app's session JWTs -- the caller is Persona's
	// own server).
	r.POST("/webhooks/persona", handlers.PersonaWebhook)
	// Razorpay subscription lifecycle callback -- same HMAC-signature
	// gating shape as the Persona webhook above.
	r.POST("/webhooks/razorpay", handlers.RazorpaySubscriptionWebhook)

	apiGroup := r.Group("/api")
	{
		authHandler := &handlers.AuthHandler{}
		authGroup := apiGroup.Group("/auth")
		// 10 attempts/minute/IP across register+login+refresh: generous for
		// a real user who mistypes a password a couple of times, tight
		// enough to make credential-stuffing/brute-force impractical.
		authGroup.Use(middleware.RateLimit("auth", 10, time.Minute))
		{
			authGroup.POST("/register", authHandler.Register)
			authGroup.POST("/login", authHandler.Login)
			authGroup.POST("/refresh", authHandler.Refresh)
			authGroup.POST("/verify-email", authHandler.VerifyEmail)
			authGroup.POST("/resend-verification", authHandler.ResendVerification)
			authGroup.POST("/forgot-password", authHandler.ForgotPassword)
			authGroup.POST("/reset-password", authHandler.ResetPassword)
			authGroup.POST("/mfa/verify", authHandler.VerifyMFALogin)
		}

		// Protected routes
		protected := apiGroup.Group("")
		protected.Use(middleware.JWTAuth())
		{
			// User
			userHandler := &handlers.UserHandler{}
			protected.GET("/user/profile", userHandler.GetProfile)
			protected.POST("/user/profile", userHandler.UpdateProfile)
			protected.POST("/user/phone/verify", userHandler.VerifyPhone)
			protected.GET("/user/role", userHandler.GetRole)

			// Rate-limited: SubmitKYC additionally calls out to Cashfree's
			// real, per-call PAN-verification API when configured (see that
			// handler's own doc comment), and CreatePersonaInquiry always
			// calls Persona's API to create a real inquiry when configured --
			// both are costs a scripted resubmission loop could run up.
			// 5/hour is generous for a real user (submit once, correct a
			// mistake, resubmit) and tight enough to make automated abuse of
			// either vendor call impractical, the same reasoning
			// "strategy-report"/"support" already use for their own
			// free-text-or-costly-action routes below.
			kycHandler := &handlers.KYCHandler{}
			kycRateLimit := middleware.RateLimit("kyc-submit", 5, time.Hour)
			protected.POST("/user/kyc", kycRateLimit, kycHandler.SubmitKYC)
			// Phase 2 -- full identity verification (see internal/kyc/persona).
			protected.POST("/user/kyc/persona-inquiry", kycRateLimit, kycHandler.CreatePersonaInquiry)

			// Phase 2 -- recurring billing / trial gating (see internal/billing).
			billingHandler := &handlers.BillingHandler{}
			protected.POST("/user/billing/subscribe", billingHandler.CreateSubscription)
			protected.GET("/user/billing/status", billingHandler.GetBillingStatus)

			// Support -- previously a Settings-page form that called nothing
			// and just showed a fake "sent" toast (see handlers.SupportHandler's
			// own doc comment). Rate-limited: unlike every other route here
			// this one exists specifically to let a caller create free-text
			// content, the one shape a per-IP guard is worth having on its own
			// rather than relying on the auth group's shared budget.
			supportHandler := &handlers.SupportHandler{}
			protected.POST("/user/support", middleware.RateLimit("support", 5, time.Hour), supportHandler.SubmitSupportMessage)

			// MFA (TOTP) enrollment -- opt-in for a regular user, mandatory
			// for admin (see middleware.RequireMFAEnrolled on the admin
			// group below).
			protected.POST("/user/mfa/enroll", authHandler.EnrollMFA)
			protected.POST("/user/mfa/confirm", authHandler.ConfirmMFA)
			protected.POST("/user/mfa/disable", authHandler.DisableMFA)

			alertPrefHandler := &handlers.AlertPreferencesHandler{}
			protected.GET("/user/alert-preferences", alertPrefHandler.GetAlertPreferences)
			protected.POST("/user/alert-preferences", alertPrefHandler.UpdateAlertPreferences)

			reportHandler := &handlers.ReportHandler{}
			protected.GET("/user/report-preferences", reportHandler.GetReportPreferences)
			protected.POST("/user/report-preferences", reportHandler.UpdateReportPreferences)
			protected.GET("/reports", reportHandler.ListReports)
			protected.GET("/reports/:id", reportHandler.DownloadReport)
			// Server-side sign-out. Revokes every token already issued to
			// this user (see auth.Claims.TokenVersion) -- the frontend
			// deleting its own copy from localStorage does nothing to a
			// token someone else has already taken.
			protected.POST("/auth/logout", authHandler.Logout)

			// DPDP self-serve data rights -- see handlers.GetDataExport /
			// handlers.CloseAccount doc comments. Close-account is rate
			// limited for the same reason DisableMFA-adjacent destructive
			// actions elsewhere in this file are: it's a single request that
			// re-authenticates with a password and then does something
			// irreversible-in-effect, so a guessing loop against the
			// password check is worth throttling on its own budget rather
			// than sharing the auth group's.
			protected.GET("/user/data-export", handlers.GetDataExport)
			protected.POST("/user/close-account", middleware.RateLimit("close-account", 5, time.Hour), handlers.CloseAccount)

			protected.GET("/me", func(c *gin.Context) {
				userID, _ := c.Get("user_id")
				role, _ := c.Get("role")
				scopes, _ := c.Get("scopes")
				c.JSON(200, gin.H{"user_id": userID, "role": role, "admin_scopes": scopes})
			})
			// Every known flag's on/off state -- no admin scope required
			// (unlike /admin/feature-flags), see handlers.ListEnabledFeatureFlags.
			protected.GET("/feature-flags", handlers.ListEnabledFeatureFlags)

			// Portfolios
			portfolioHandler := &handlers.PortfolioHandler{}
			protected.GET("/portfolios", portfolioHandler.GetAll)
			protected.GET("/portfolios/paper", portfolioHandler.GetPaper)
			protected.GET("/portfolios/live", portfolioHandler.GetLive)
			protected.GET("/portfolios/history", portfolioHandler.GetHistory)
			// Add virtual cash to the caller's own paper book -- see
			// ledger.Deposit's doc comment for why this exists at all (a
			// brand-new account previously had no way to fund itself) and
			// why "live" isn't accepted here.
			protected.POST("/portfolios/:mode/deposit", portfolioHandler.Deposit)
			// "How much has been deposited since <a given timestamp>" -- the
			// dashboard's "return since inception" figure needs this, scoped
			// to the account's oldest visible equity snapshot rather than
			// all-time. See GetDepositsSince's own doc comment for why.
			protected.GET("/portfolios/:mode/deposits-since", portfolioHandler.GetDepositsSince)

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

			reconciliationHandler := &handlers.ReconciliationHandler{}
			protected.POST("/brokers/:id/reconcile", reconciliationHandler.RunNow)
			protected.GET("/brokers/:id/reconciliation", reconciliationHandler.ListRuns)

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
			motilalGroup.Use(middleware.RateLimit("motilal-market-data", 30, time.Minute))
			{
				motilalGroup.GET("/quotes", motilalHandler.GetQuotes)
				motilalGroup.GET("/candles", motilalHandler.GetCandles)
			}

			// Risk
			riskHandler := &handlers.RiskHandler{}
			protected.GET("/risk", riskHandler.GetSettings)
			protected.POST("/risk", riskHandler.UpdateSettings)
			protected.GET("/risk/profile-defaults/:profile", riskHandler.GetProfileDefaults)

			// Strategies
			strategyHandler := &handlers.StrategyHandler{}
			protected.GET("/strategies", strategyHandler.GetPublic)
			protected.GET("/strategies/mine", strategyHandler.GetMine)
			protected.POST("/strategies/blend", strategyHandler.CreateBlend)
			// custom_rule_v1 -- the rule-based tier of the Phase 2 Custom
			// Strategy Builder (see engine/custom_rule.go). A literal
			// "/custom" segment ahead of ":id" is safe in Gin -- see the
			// "/strategies/pnl" note further down for why that matters.
			protected.POST("/strategies/custom", strategyHandler.CreateCustomStrategy)
			protected.GET("/strategies/:id", strategyHandler.GetById)
			protected.GET("/strategies/:id/shadow-status", strategyHandler.GetShadowStatus)
			// Phase 2 -- "pairs well with this" on the deploy page (see
			// internal/recommend.SimilarTo). Same feature/flag as
			// /strategies/recommendations below, just scoped to one strategy.
			protected.GET("/strategies/:id/similar", strategyHandler.GetSimilarStrategies)

			backtestHandler := &handlers.BacktestHandler{}
			// A backtest replays a strategy across the universe for every
			// trading day in the window, synchronously, and is the most
			// CPU-expensive request this API serves by a wide margin. It had
			// no limit of its own, so a loop over this route was a
			// single-user denial of service against every other user's engine
			// ticks. Six per minute is far more than deciding-what-to-deploy
			// needs and far less than that.
			protected.POST("/strategies/:id/backtest",
				middleware.RateLimit("backtest", 6, time.Minute), backtestHandler.Run)
			protected.GET("/strategies/:id/backtests", backtestHandler.History)
			protected.GET("/strategies/favorites", strategyHandler.GetUserFavorites)
			protected.POST("/strategies/favorites/toggle", strategyHandler.ToggleFavorite)
			// Phase 2 -- "Recommended for you" (see internal/recommend).
			protected.GET("/strategies/recommendations", strategyHandler.GetRecommendations)
			// Phase 2 -- community strategies at scale (ratings + reporting;
			// creator attribution/like counts already ride on GetPublic/
			// GetById above with no extra route). ReportStrategy gets its own
			// rate limit -- the one route here that lets a caller create
			// arbitrary free text, same reasoning as /user/support above.
			protected.POST("/strategies/:id/rate", strategyHandler.RateStrategy)
			protected.POST("/strategies/:id/report",
				middleware.RateLimit("strategy-report", 5, time.Hour), strategyHandler.ReportStrategy)

			// Automations
			automationHandler := &handlers.AutomationHandler{}
			protected.GET("/automations", automationHandler.GetAll)
			// Realized + unrealized P&L per automation -- see
			// AutomationHandler.GetPnL. A literal path, not /automations/:id,
			// so it never collides with the :id routes below.
			protected.GET("/automations/pnl", automationHandler.GetPnL)
			// Also a literal path ahead of the :id routes below, for the same
			// collision reason as /automations/pnl above -- see
			// AutomationHandler.StopSellAll's doc comment.
			protected.POST("/automations/stop-sell-all", automationHandler.StopSellAll)
			protected.POST("/automations", automationHandler.Create)
			protected.PATCH("/automations/:id/status", automationHandler.UpdateStatus)
			// Capital was fixed at deploy time with no way to change it, which
			// made any capital-exhaustion state a dead end -- see
			// AutomationHandler.UpdateCapital.
			protected.PATCH("/automations/:id/capital", automationHandler.UpdateCapital)
			// Every other field chosen at deploy time (mode, broker, risk
			// overrides, universe/symbols, timeframe) -- see
			// AutomationHandler.UpdateConfig.
			protected.PATCH("/automations/:id/config", automationHandler.UpdateConfig)
			// Lets a user sell some of an automation's own attributed holding
			// on their own schedule -- see AutomationHandler.Sell's doc
			// comment. Route path kept as "realize" (its name before this was
			// renamed to Sell) rather than renamed in lockstep with the Go
			// handler -- the frontend deploys independently of the backend
			// (see the frontend README/CLAUDE.md's deploy notes), so renaming
			// this string would require perfectly synced deploys to avoid a
			// window of 404s. The frontend api client's `sell()` method
			// already calls this same path under its new name.
			protected.POST("/automations/:id/realize", automationHandler.Sell)
			protected.DELETE("/automations/:id", automationHandler.Delete)

			// Trades
			tradeHandler := &handlers.TradeHandler{}
			protected.GET("/trades", tradeHandler.GetAll)
			// Full-history aggregation (win rate, profit factor, monthly P&L) --
			// see handlers.TradeHandler.GetStats's own doc comment for why this
			// exists as a separate, unbounded endpoint rather than reusing
			// GetAll's row-capped feed.
			protected.GET("/trades/stats", tradeHandler.GetStats)
			protected.POST("/trades/manual", handlers.NewManualTradeHandler().Place)

			// Orders
			orderHandler := &handlers.OrderHandler{}
			protected.GET("/orders", orderHandler.GetAll)
			protected.PATCH("/orders/:id", orderHandler.ModifyOrder)
			protected.POST("/orders/:id/cancel", orderHandler.CancelOrder)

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
			//
			// The budget has to clear what the app's OWN screens spend, or
			// it stops being a scraper guard and starts breaking normal use:
			// the manual-trade page alone polls a quote every 10s (6/min)
			// plus candles on the timeframe's own timer (up to 4/min at 1m),
			// and every symbol the user clicks costs an immediate quote +
			// candles pair on top. At the previous 30/min that meant a user
			// browsing ~12 symbols in a minute got 429s for the rest -- which
			// the UI rendered as a blank chart and "not tracked yet" (see
			// routes/_authenticated/app/trade.tsx), i.e. it looked like
			// missing data for those stocks rather than a throttle. Upstream
			// is already shielded independently: stored bars serve most
			// reads without any vendor call at all, and the ones that escape
			// go through livemarket's 60-token/120-per-minute bucket and its
			// 20s quote / 45s candle caches.
			marketHandler := &handlers.MarketHandler{}
			marketGroup := protected.Group("/market")
			marketGroup.Use(middleware.RateLimit("market-data", 240, time.Minute))
			{
				marketGroup.GET("/symbols", marketHandler.GetSymbols)
				marketGroup.GET("/futures-symbols", marketHandler.GetFuturesSymbols)
				marketGroup.GET("/quote", marketHandler.GetQuote)
				marketGroup.GET("/quotes", marketHandler.GetQuotes)
				marketGroup.GET("/candles", marketHandler.GetCandles)
				// NSE session open/closed + why -- see GetStatus's own doc
				// comment for why this needed to exist outside the admin-only
				// System tab.
				marketGroup.GET("/status", marketHandler.GetStatus)
			}

			// Admin Group. Every route here needs role="admin" (coarse gate,
			// unchanged since Phase 0) plus MFA. Most routes additionally need
			// one of the granular scopes in models.AdminScopes -- see
			// middleware.RequireScope's doc comment for why both checks stack,
			// and models.AdminScopes' doc comment for what each scope covers.
			// Three tiers, from narrowest to widest blast radius:
			//   anyAdminScope   -- read-only views + KYC review + alert ack
			//   tradingOrHigher -- halt/resume, restrictions, flatten, SEBI
			//                      filing, backtest recompute, raising alerts
			//   platformAdminOnly -- min-capital changes, granting scopes
			adminGroup := protected.Group("/admin")
			adminGroup.Use(middleware.RequireRole("admin"), middleware.RequireMFAEnrolled())
			{
				anyAdminScope := middleware.RequireScope(
					models.AdminScopeCustomerSupport, models.AdminScopeTradingOps, models.AdminScopePlatformAdmin)
				tradingOrHigher := middleware.RequireScope(models.AdminScopeTradingOps, models.AdminScopePlatformAdmin)
				platformAdminOnly := middleware.RequireScope(models.AdminScopePlatformAdmin)

				adminHandler := &handlers.AdminHandler{}
				adminGroup.GET("/dashboard", anyAdminScope, adminHandler.GetDashboard)
				// Customer lookup -- see handlers.AdminHandler.SearchUsers's
				// own doc comment for why this exists: previously there was
				// no way for an admin to find a userId at all, which made
				// FlattenHandler.FlattenAll below unreachable from the UI.
				adminGroup.GET("/users", anyAdminScope, adminHandler.SearchUsers)
				adminGroup.GET("/automations", anyAdminScope, adminHandler.GetAutomations)
				// Realized + unrealized P&L combined across every user who has
				// deployed each strategy -- see AdminHandler.GetStrategyPnL.
				// Deliberately NOT /strategies/pnl: that collides with the
				// /strategies/:id/... wildcard routes below in Gin's route tree.
				adminGroup.GET("/strategy-pnl", anyAdminScope, adminHandler.GetStrategyPnL)
				adminGroup.GET("/trades", anyAdminScope, adminHandler.GetTrades)
				adminGroup.GET("/brokers", anyAdminScope, adminHandler.GetBrokerConnections)
				// Attaching an order ID after a lost acknowledgement changes
				// financial state and is reserved for MFA-verified trading ops.
				adminGroup.POST("/brokers/:id/orders/:orderId/link-unknown-submission", tradingOrHigher, reconciliationHandler.LinkUnknownSubmission)
				adminGroup.GET("/risk-events", anyAdminScope, adminHandler.GetRiskEvents)
				adminGroup.GET("/system-stats", anyAdminScope, adminHandler.GetSystemStats)
				adminGroup.POST("/halt-automations", tradingOrHigher, adminHandler.HaltAutomations)
				adminGroup.POST("/resume-automations", tradingOrHigher, adminHandler.ResumeAutomations)
				// Per-user halt/resume -- HaltAutomations/ResumeAutomations
				// above scoped to one account, for an operator investigating
				// a single user rather than stopping the whole platform.
				adminGroup.POST("/users/:userId/halt", tradingOrHigher, adminHandler.HaltUserAutomations)
				adminGroup.POST("/users/:userId/resume", tradingOrHigher, adminHandler.ResumeUserAutomations)
				// Restrictions -- narrower than halt/resume, see
				// models.UserRestriction's own doc comment for what each
				// kind actually gates.
				adminGroup.GET("/users/:userId/restrictions", anyAdminScope, adminHandler.ListUserRestrictions)
				adminGroup.POST("/users/:userId/restrictions", tradingOrHigher, adminHandler.ImposeRestriction)
				adminGroup.POST("/restrictions/:id/lift", tradingOrHigher, adminHandler.LiftRestriction)
				// Alerts -- SPEC.md's Phase 1 "basic incident/alert flow".
				// Viewing/acknowledging is support-desk triage work; raising a
				// synthetic test alert pages the same on-call channel as a
				// real one, so it stays with trading ops.
				adminGroup.GET("/alerts", anyAdminScope, adminHandler.ListAlerts)
				adminGroup.POST("/alerts/:id/acknowledge", anyAdminScope, adminHandler.AcknowledgeAlert)
				adminGroup.POST("/alerts/test", tradingOrHigher, adminHandler.RaiseTestAlert)
				// Sends one real email through the configured transport and
				// reports the concrete result -- the way to tell a broken
				// provider (bad key, unverified sender, quota) apart from a
				// downstream deliverability problem when verification/reset
				// emails aren't arriving. Rate-limited: it burns real provider
				// quota, and diagnostics never need more than a few tries.
				adminGroup.POST("/email/test", tradingOrHigher,
					middleware.RateLimit("admin-email-test", 5, time.Hour), adminHandler.SendTestEmail)
				// Backfills/refreshes every marketplace card's backtest stats
				// immediately instead of waiting for the next scheduled sweep
				// (see backtest.Scheduler) -- async, see the handler's own doc
				// comment for why.
				adminGroup.POST("/backtests/recompute", tradingOrHigher, adminHandler.RecomputeBacktests)
				adminGroup.GET("/kyc", anyAdminScope, kycHandler.ListKYCSubmissions)
				adminGroup.POST("/kyc/:userId/decision", anyAdminScope, kycHandler.ReviewKYC)
				// SEBI algo-registration -- a real filing record per strategy,
				// not a bare status string. See models.SEBIRegistration.
				// Reading the history is support-desk-safe; filing/revoking a
				// real regulatory registration is not.
				// Admin Strategy Guide -- real entry/exit numbers, formulas,
				// and an example backtest-derived trade list per strategy
				// (see handlers.BacktestHandler.ExampleTrades). Same CPU
				// cost/rate-limit shape as the public backtest route above,
				// so it carries the identical per-route limiter.
				adminGroup.GET("/strategies/:id/explain",
					anyAdminScope, middleware.RateLimit("admin-strategy-explain", 10, time.Minute), backtestHandler.ExampleTrades)
				adminGroup.GET("/strategies/:id/sebi-registrations", anyAdminScope, adminHandler.ListSEBIRegistrations)
				adminGroup.POST("/strategies/:id/sebi-registration", tradingOrHigher, adminHandler.FileSEBIRegistration)
				adminGroup.POST("/sebi-registrations/:id/revoke", tradingOrHigher, adminHandler.RevokeSEBIRegistration)
				adminGroup.PATCH("/strategies/:id/min-capital", platformAdminOnly, adminHandler.UpdateMinCapital)
				// NSE single-stock futures (pre-launch, admin-only). The
				// backtest is genuine CPU work like the public one, so it
				// carries the same rate limit; it never touches marketplace
				// stats (RunAndPersist forces updateMarketplace=false for a
				// futures run).
				adminGroup.POST("/strategies/:id/backtest-futures", platformAdminOnly,
					middleware.RateLimit("admin-futures-backtest", 6, time.Minute), backtestHandler.RunFutures)
				adminGroup.PATCH("/strategies/:id/futures-capable", platformAdminOnly, adminHandler.UpdateFuturesCapable)
				// Community-strategy moderation queue -- viewing is
				// read-only-safe (anyAdminScope); resolving (optionally
				// unpublishing the reported strategy) is the same
				// moderation-decision tier as user restrictions.
				adminGroup.GET("/strategy-reports", anyAdminScope, adminHandler.ListStrategyReports)
				adminGroup.POST("/strategy-reports/:id/resolve", tradingOrHigher, adminHandler.ResolveStrategyReport)
				// Audit Center (SPEC.md's SVC-AO-11) -- viewing is
				// read-only-safe (anyAdminScope); bulk CSV export is
				// platformAdminOnly, same split KYC's masked list view vs.
				// nothing-closer-to-a-raw-export already uses.
				adminGroup.GET("/audit-log", anyAdminScope, adminHandler.ListAuditLog)
				adminGroup.GET("/audit-log/export", platformAdminOnly, adminHandler.ExportAuditLog)
				// Feature flags -- viewing is read-only-safe (anyAdminScope);
				// toggling changes what every customer can reach, the same
				// blast radius as a min-capital change (platformAdminOnly).
				adminGroup.GET("/feature-flags", anyAdminScope, adminHandler.ListFeatureFlags)
				adminGroup.PATCH("/feature-flags/:key", platformAdminOnly, adminHandler.SetFeatureFlag)
				// Pulls named strategies off the marketplace and stops/sells
				// out every automation that ran one -- see
				// handlers.RunStrategyRetirement's own doc comment.
				adminGroup.POST("/strategies/retire", platformAdminOnly, adminHandler.RetireStrategies)
				// The single most consequential endpoint in this app -- see
				// handlers.FlattenHandler.FlattenAll's own doc comment.
				flattenHandler := &handlers.FlattenHandler{}
				adminGroup.POST("/users/:userId/flatten", tradingOrHigher, flattenHandler.FlattenAll)

				// Admin-scope management -- who else can act as customer
				// support / trading ops / platform admin. Deliberately does
				// NOT cover granting/revoking the coarse "admin" role itself:
				// that first-admin bootstrap stays a direct DB operation (see
				// database.backfillAdminScopes), the same way it always has
				// been, rather than letting any platform_admin mint new full
				// admin accounts through the API.
				adminGroup.GET("/admins", platformAdminOnly, adminHandler.ListAdminScopes)
				adminGroup.POST("/users/:userId/admin-scopes", platformAdminOnly, adminHandler.GrantAdminScope)
				adminGroup.POST("/users/:userId/admin-scopes/:scope/revoke", platformAdminOnly, adminHandler.RevokeAdminScope)
			}
		}
	}
}
