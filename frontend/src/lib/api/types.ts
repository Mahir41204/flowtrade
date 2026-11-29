export interface User {
  id: string;
  email: string;
  full_name: string;
  phone: string;
  /** Self-attested -- there's no free SMS/OTP gateway wired in (see
   * models.Profile.PhoneVerified). Gates paper/live trading. */
  phone_verified: boolean;
  kyc_status: string;
  risk_profile: string;
  role: string;
  /** Granular admin scopes ("customer_support" | "trading_ops" | "platform_admin") --
   * only ever non-empty when role === "admin". See models.AdminScopes. */
  admin_scopes?: string[];
  /** Masked for display ("XXXXX1234X"). The real PAN is encrypted at rest and never serialized -- see models.Profile. */
  pan_mask?: string;
  /** Whether identity details are on file at all. */
  kyc_submitted?: boolean;
  kyc_submitted_at?: string | null;
  kyc_reviewed_at?: string | null;
  kyc_reviewer_notes?: string;
  /** Whether TOTP MFA is enabled -- mandatory for admin, opt-in for everyone else. See mfaApi. */
  mfa_enabled?: boolean;
  /** Full-identity-verification (Persona) state -- see models.Profile's
   * Persona* doc comment. Empty/undefined means no inquiry has been
   * started yet. */
  persona_status?: string;
  persona_inquiry_id?: string;
  persona_checked_at?: string | null;
}

/** GET /api/strategies/:id/shadow-status -- shadow-mode probation readiness for this user+strategy. */
export interface ShadowStatus {
  ever_paper: boolean;
  days_in_paper: number;
  days_required: number;
  eligible_for_live: boolean;
}

/** GET/POST /api/strategies/:id/backtest[s] -- see backend internal/backtest. */
export interface BacktestWindowResult {
  id: string;
  backtest_run_id: string;
  window_index: number;
  window_start: string;
  window_end: string;
  cagr_pct: number;
  sharpe: number;
  max_drawdown_pct: number;
  win_rate_pct: number;
  total_trades: number;
  avg_hold_days: number;
}

export interface BacktestRun {
  id: string;
  strategy_id: string;
  requested_by_user_id: string;
  status: "completed" | "failed";
  bars_available: number;
  start_date: string;
  end_date: string;
  cagr_pct: number;
  sharpe: number;
  max_drawdown_pct: number;
  win_rate_pct: number;
  total_trades: number;
  avg_hold_days: number;
  /** jsonb array of plain-English caveats, arrives as a raw string -- parse before use. */
  assumptions: string | string[];
  error_message: string;
  created_at: string;
}

export interface BacktestRunWithWindows extends BacktestRun {
  windows: BacktestWindowResult[];
}

/** One rule/parameter of a strategy, admin-only -- see backend
 * engine.ParamDoc. */
export interface StrategyParamDoc {
  name: string;
  default: string;
  meaning: string;
}

/** Admin-only strategy documentation: exact entry/exit rules, the formulas
 * behind every indicator, and real default parameters -- see backend
 * engine.StrategyExplainer. Served only through
 * GET /api/admin/strategies/:id/explain. */
export interface StrategyExplainer {
  overview: string;
  formulas: string[];
  parameters: StrategyParamDoc[];
  entry_rule: string;
  exit_rule: string;
  position_sizing: string;
  rebalance: string;
  notes: string[];
}

/** One hand-picked example (the strategy's own most recent winning or
 * losing close), pre-computed by the canonical backtest sweep -- see
 * backend models.StrategyExampleTrade. Real entry/exit dates and prices,
 * not derived/approximated on the frontend. */
export interface StrategyExampleTrade {
  id: string;
  strategy_id: string;
  kind: "win" | "loss";
  symbol: string;
  entry_date: string;
  entry_price: number;
  exit_date: string;
  exit_price: number;
  qty: number;
  pnl: number;
  pnl_pct: number;
  hold_days: number;
  computed_at: string;
}

/** GET /api/admin/strategies/:id/explain -- see
 * handlers.BacktestHandler.ExampleTrades. Fast: the explainer is a constant-
 * time lookup and the examples are a two-row indexed query, neither of
 * which ever runs a backtest inline -- see that handler's own doc comment. */
export interface StrategyExplainResponse {
  engine_key: string;
  explainer: StrategyExplainer;
  winning_trade: StrategyExampleTrade | null;
  losing_trade: StrategyExampleTrade | null;
  capital: number;
  /** Set only when neither example is available yet -- either the daily-bar
   * harness structurally can't price this strategy (a session-timed one),
   * or the canonical sweep just hasn't run for it yet. The explainer above
   * is still valid and worth showing on its own either way. */
  trades_unavailable_reason: string;
}

export interface ReconciliationDiscrepancy {
  type: "status_mismatch" | "order_missing_from_broker" | "untracked_position";
  order_id?: string;
  symbol: string;
  detail: string;
}

/**
 * GET/POST /api/brokers/:id/reconcile[iation] -- see backend internal/reconcile.
 * `discrepancies` arrives as a raw jsonb string, same convention as Strategy.config/stats;
 * parse with mapReconciliationRun before use (see resources.ts).
 */
export interface ReconciliationRun {
  id: string;
  user_id: string;
  broker_connection_id: string;
  status: "ok" | "discrepancies_found" | "error";
  orders_checked: number;
  orders_updated: number;
  discrepancies: string | ReconciliationDiscrepancy[];
  error_message: string;
  ran_at: string;
}

export interface AlertPreferences {
  id: string;
  user_id: string;
  email_enabled: boolean;
  email_address: string;
  webhook_enabled: boolean;
  webhook_url: string;
  updated_at: string;
}

export interface ReportPreferences {
  user_id: string;
  daily_enabled: boolean;
  weekly_enabled: boolean;
  monthly_enabled: boolean;
  last_daily_report_at: string | null;
  last_weekly_report_at: string | null;
  last_monthly_report_at: string | null;
  updated_at: string;
}

export interface ReportFile {
  id: string;
  filename: string;
  created_at: string;
}

/** GET /api/admin/kyc row -- same shape as the Profile table, admin-visible fields only. */
export interface KYCSubmission {
  id: string;
  full_name: string;
  email: string;
  kyc_status: string;
  /** Masked. Reviewers confirm a plausible, well-formed submission; they are not handed a bulk export of every user's government ID. */
  pan_mask: string;
  kyc_submitted: boolean;
  kyc_submitted_at: string | null;
  kyc_reviewed_at: string | null;
  kyc_reviewer_notes: string;
  /** Real vendor evidence (internal/kyc/cashfree) for this submission --
   * false/empty when no vendor is configured (the default) or the check
   * itself failed. Never a decision on its own: nothing auto-approves or
   * auto-rejects from these fields, they're just what the reviewer sees
   * alongside the self-attested details above. */
  pan_verification_checked: boolean;
  pan_verification_valid: boolean;
  pan_verification_status: string;
  pan_verification_name_match: string;
  /** Full-identity-verification (Persona) state -- see
   * models.Profile's Persona* doc comment. Empty persona_status means no
   * inquiry has been started or completed yet. */
  persona_inquiry_id: string;
  persona_status: string;
  persona_checked_at: string | null;
}

export interface Portfolio {
  id: string;
  user_id: string;
  mode: "paper" | "live";
  cash: number;
  /** Marked to market, refreshed every engine tick -- not the cost basis it used to accumulate. */
  equity_value: number;
  /** What the open book cost. equity_value - cost_basis is unrealized P&L. */
  cost_basis: number;
  version: number;
  updated_at: string;
}

export interface PortfolioHistoryPoint {
  id: string;
  user_id: string;
  mode: string;
  equity: number;
  ts: string;
}

export interface Position {
  id: string;
  portfolio_id: string;
  user_id: string;
  /** Which book this position belongs to. Without it paper and live holdings are indistinguishable. */
  mode: "paper" | "live";
  symbol: string;
  qty: number;
  avg_cost: number;
  /** "equity" (default) or "futures". qty is in UNITS either way; for a
   * future, lot_size units make one exchange lot. */
  instrument_type?: "equity" | "futures";
  lot_size?: number;
  /** The cash-equity ticker a "-FUT" position tracks. Empty for equity. */
  underlying_symbol?: string;
  updated_at: string;
}

export interface BrokerConnection {
  id: string;
  user_id: string;
  broker: BrokerKind;
  account_label: string;
  status: string;
  permissions: string[];
  last_error?: string;
  auto_trading_enabled: boolean;
  /** "hosted" (Model A -- broker's own login page, reconnect prompt when the
   * daily token expires) or "direct" (Model B -- password on file, silent
   * re-auth). Empty for the simulated brokers, which have no real login. */
  auth_mode: "hosted" | "direct" | "sandbox" | "";
  connected_at: string;
  last_ping_at: string;
}

export type BrokerKind = "zerodha" | "groww" | "upstox" | "angelone" | "dhan" | "motilal_oswal";

/** GET /api/brokers/:id/account -- always honest about whether trading
 * credentials are configured, rather than an empty list implying "no positions." */
export interface BrokerAccount {
  trading_configured: boolean;
  message?: string;
  positions: BrokerPosition[];
  holdings: BrokerHolding[];
  balance: BrokerBalance | null;
}

export interface BrokerPosition {
  symbol: string;
  qty: number;
  avg_price: number;
  ltp: number;
  product: string;
}

export interface BrokerHolding {
  symbol: string;
  qty: number;
  avg_price: number;
  ltp: number;
}

export interface BrokerBalance {
  available_cash: number;
  margin_used: number;
  total: number;
}

/** A quote from GET /api/brokers/motilal-oswal/quotes -- shaped like broker.Quote. */
export interface BrokerQuote {
  symbol: string;
  price: number;
  open: number;
  high: number;
  low: number;
  previous_close: number;
  volume: number;
  timestamp: string;
}

export interface BrokerCandle {
  time: string;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
}

export interface RiskSettings {
  user_id: string;
  risk_profile: string;
  max_daily_loss_pct: number;
  max_weekly_loss_pct: number;
  max_monthly_loss_pct: number;
  max_position_pct: number;
  max_sector_pct: number;
  cash_reserve_pct: number;
  max_open_positions: number;
  leverage_allowed: boolean;
  risk_per_trade_pct: number;
  correlation_threshold: number;
  max_correlated_positions: number;
  account_auto_suspend_drawdown_pct: number;
  kill_switch: boolean;
  updated_at?: string;
}

export interface StrategyStats {
  cagr?: number;
  sharpe?: number;
  max_dd?: number;
  win_rate?: number;
  avg_hold_days?: number;
  /**
   * "pending" (seeded, nobody has run one yet), "completed", or
   * "not_applicable" -- the last meaning the daily-bar harness structurally
   * cannot price this strategy and never will, so no button should offer to
   * try. See models.BacktestUnsupported on the backend.
   */
  backtest_status?: string;
  /** Why a "not_applicable" strategy can't be backtested, in plain English. */
  backtest_note?: string;
}

export interface StrategyConfig {
  rules?: Array<{ type: string; [key: string]: unknown }>;
  [key: string]: unknown;
}

/** Strategy as returned by the API, with config/stats already parsed from their raw JSON-string form. */
export interface Strategy {
  id: string;
  name: string;
  engine_key: string;
  category: string;
  description: string;
  long_description: string;
  config: StrategyConfig;
  stats: StrategyStats;
  risk_level: string;
  holding_period: string;
  min_capital: number;
  is_public: boolean;
  author_id: string | null;
  /** One of the gates on live deployment -- see automation.go's Create. */
  sebi_registration_status: string;
  /** "real" | "simulated_fundamentals". A simulated-fundamentals strategy is paper-only. */
  data_quality: string;
  /** Curated by hand from real backtest stats -- simple logic, positive
   * Sharpe, moderate drawdown, a short-to-medium holding period. See
   * database.backfillBeginnerFriendlyStrategies. */
  beginner_friendly: boolean;
  created_at: string;
  /** Only present on GetById -- whether this strategy ranks over a stock
   * pool at all, i.e. whether a per-automation symbol list would do
   * anything. Fixed-sleeve strategies (Permanent Portfolio, Dual Momentum
   * GEM, ...) are false. See engine.SymbolScoped. */
  symbol_scoped?: boolean;
  /** Only present on GetById -- whether an admin has enabled this strategy
   * for NSE single-stock futures. Always false unless symbol_scoped is true.
   * See models.Strategy.SupportsFutures. */
  supports_futures?: boolean;
  /** Only present on GetPublic (the marketplace listing) -- how many users
   * currently have this strategy favorited. There's no separate like/rating
   * table: a favorite already IS one user's "I like this strategy", so the
   * public count is just that table's row count per strategy. See
   * handlers.likeCountsByStrategy. */
  like_count?: number;
  /** "First L." derived from the creator's full legal name -- never the
   * full name itself (see handlers.authorDisplayName's own doc comment on
   * why). Null for a platform-seeded strategy (no author_id) or one whose
   * author has no profile row. Always present on GetPublic/GetById
   * responses regardless of feature-flag state -- gate the UI element that
   * RENDERS it on FLAG_COMMUNITY_STRATEGIES, not this field's presence. */
  author_name?: string | null;
  /** Average of every models.StrategyRating for this strategy (1-5), or
   * null if nobody has rated it yet. */
  avg_rating?: number | null;
  /** How many ratings avg_rating is averaged over. */
  rating_count?: number;
}

/** One "Recommended for you" marketplace card -- everything a Strategy has,
 * plus why it was picked. See internal/recommend.Recommendation. A
 * personalized pick's reason names the shared trait (category, risk level,
 * or holding period); a cold-start/fallback pick is always the literal
 * "Popular with other FlowTrade users", never dressed up as personalized. */
export interface Recommendation extends Strategy {
  reason: string;
}

export interface UserStrategyFavorite {
  id: string;
  user_id: string;
  strategy_id: string;
  is_favorite: boolean;
}

export interface Automation {
  id: string;
  user_id: string;
  strategy_id: string;
  broker_connection_id: string | null;
  mode: "paper" | "live";
  capital: number;
  status: "running" | "paused" | "stopped" | "suspended";
  risk_config: Record<string, unknown>;
  started_at: string;
  last_tick_at: string | null;
  last_rebalance_at: string | null;
  /** Set when the engine has stopped opening NEW positions (exits still run) — today only the insufficient-balance gate. */
  entries_halted_at: string | null;
  entries_halted_reason: string;
  /** Why the Risk Engine auto-suspended this automation (drawdown breach). Set when status is "suspended". */
  suspended_reason: string;
  /** Which candidate-pool rule this automation uses -- "all", "watchlist",
   * or "custom" -- see engine.ResolveUniverse. */
  universe_mode: "all" | "watchlist" | "custom";
  /** This automation's own candidate-pool override, only meaningful when
   * universe_mode is "custom" -- see engine.ResolveUniverse. */
  symbols: string[];
  /** Bar granularity strategy signals are generated from -- "1day" (or
   * empty, same thing) is the pre-existing behavior. See
   * models.Automation.Timeframe. */
  timeframe: string;
  /** Only meaningful when timeframe is "custom" -- bucket size in trading days. */
  custom_timeframe_days: number;
  /** "equity" (default) or "futures" -- a futures automation ranks over the
   * continuous NSE single-stock-futures universe and is paper-only for now. */
  instrument_type: "equity" | "futures";
  strategies: Strategy;
}

/** One symbol an automation's own trade history shows it still holds,
 * marked to the latest available price -- see handlers.AutomationHandler.GetPnL. */
export interface AutomationHeldPosition {
  symbol: string;
  qty: number;
  avg_buy_price: number;
  current_price: number;
  unrealized_pnl: number;
}

/** Realized + unrealized P&L for one automation, computed fresh server-side
 * on every request -- see handlers.AutomationHandler.GetPnL. */
export interface AutomationPnL {
  automation_id: string;
  realized_pnl: number;
  unrealized_pnl: number;
  total_pnl: number;
  deployed_capital: number;
  positions: AutomationHeldPosition[];
}

/** One marketplace strategy's aggregate performance across every user who
 * has ever deployed it -- admin-only, see handlers.AdminHandler.GetStrategyPnL. */
export interface StrategyPnL {
  strategy_id: string;
  name: string;
  num_users: number;
  num_automations: number;
  num_running: number;
  total_capital: number;
  deployed_capital: number;
  realized_pnl: number;
  unrealized_pnl: number;
  total_pnl: number;
}

export interface Order {
  id: string;
  user_id: string;
  automation_id: string | null;
  mode: string;
  symbol: string;
  side: "buy" | "sell";
  order_type: "market" | "limit" | "stop";
  qty: number;
  limit_price: number | null;
  stop_price: number | null;
  algo_id: string;
  status: string;
  reason: string;
  risk_eval: unknown;
  broker_connection_id: string | null;
  broker_order_id: string;
  /** Day-order expiry for a RESTING simulated limit/stop order. */
  expires_at: string | null;
  created_at: string;
}

// Deliberately generic -- see engine.genericTradeReason's own doc comment.
// A strategy's actual rule logic (which indicator, what threshold) is kept
// out of every customer-facing surface by design, not just left off this
// type; don't add fields here that would reintroduce it.
export interface TradeExplanation {
  strategy?: string;
  reason?: string;
  executionTs?: string;
  source?: string;
  /** Which candidate pool the strategy ranked over: "automation" (this automation's own Symbols override), "watchlist", or "nifty50" (see engine.ResolveUniverse). */
  universeSource?: string;
  universeSize?: number;
  brokerOrderId?: string;
}

export interface Trade {
  id: string;
  user_id: string;
  order_id: string | null;
  automation_id: string | null;
  mode: string;
  symbol: string;
  side: "buy" | "sell";
  qty: number;
  price: number;
  pnl: number;
  explanation: TradeExplanation;
  executed_at: string;
}

export interface MonthlyPnL {
  month: string;
  pnl: number;
}

/** Server-computed over a mode's FULL trade history -- see
 * handlers.TradeHandler.GetStats. `since` is the earliest trade's
 * executed_at, or null with no trades yet. */
export interface TradeStats {
  total_trades: number;
  wins: number;
  losses: number;
  gross_profit: number;
  gross_loss: number;
  net_pnl: number;
  win_rate_pct: number;
  profit_factor: number | null;
  avg_win: number;
  avg_loss: number;
  since: string | null;
  monthly: MonthlyPnL[];
}

export interface Notification {
  id: string;
  user_id: string;
  kind: string;
  title: string;
  body: string;
  meta: Record<string, unknown> | null;
  read_at: string | null;
  created_at: string;
}

export interface RiskEvent {
  id: string;
  user_id: string;
  automation_id: string | null;
  kind: string;
  severity: string;
  symbol: string;
  rule_triggered: string;
  threshold: number | null;
  decision: string;
  reason: string;
  payload: Record<string, unknown> | null;
  created_at: string;
}

/** POST /api/trades/manual response. Paper orders (the default) return
 * trade+portfolio; orders routed through a real broker (broker_connection_id
 * supplied) return broker_result instead -- they never touch the paper
 * ledger, see backend/internal/api/handlers/manual_trade.go. */
export interface ManualTradeResult {
  order: Order;
  trade?: Trade;
  portfolio?: Portfolio;
  /** True when a limit/stop order was accepted but hasn't reached its trigger, so nothing filled. */
  resting?: boolean;
  /** Human-readable explanation of what the order is waiting for. */
  message?: string;
  broker_result?: {
    broker_order_id: string;
    status: string;
    filled_qty: number;
    avg_price: number;
    reason: string;
  };
  /** True when this response is the original outcome of an earlier request with the same idempotency_key, not a new fill. */
  duplicate?: boolean;
}

export interface AdminDashboard {
  users: number;
  automations: number;
  trades: number;
}

/** Real backend/DB metrics for the admin System tab -- see AdminHandler.GetSystemStats. */
export interface AdminSystemStats {
  uptime_seconds: number;
  memory_alloc_mb: number;
  goroutines: number;
  db_open_connections: number;
  db_idle_connections: number;
  orders_pending: number;
  orders_rejected_24h: number;
  market_open: boolean;
  market_status: string;
  engine_tick_seconds: number;
  static_ip_confirmed: boolean;
  /** Whether each "ready but not activated" third-party integration has
   * real credentials set in the RUNNING process right now -- see
   * handlers.integrationStatus's own doc comment for why this exists
   * (FT-01: a silently-unbound env var or a forgotten setup step was
   * previously only discoverable by the integration failing at the exact
   * moment a customer needed it). Keys: motilal_oswal, upstox, persona,
   * cashfree, razorpay, email. */
  integrations: Record<string, boolean>;
}

/** A Phase 2 rollout switch -- see backend internal/featureflags and
 * handlers.requirePhase2Gate. Enabled=false means admin-only; an admin
 * always passes regardless of this value. */
export interface FeatureFlag {
  id: string;
  key: string;
  enabled: boolean;
  description: string;
  updated_at: string;
  updated_by: string | null;
}

/** Static metadata from GET /api/market/symbols -- no price, just ticker/name/sector for lookups. */
export interface SymbolMeta {
  ticker: string;
  name: string;
  sector: string;
}

/** GET /api/market/futures-symbols -- one catalogued NSE single-stock future
 * (continuous "-FUT" ticker) with its exchange lot size and underlying. */
export interface FuturesSymbolMeta {
  ticker: string;
  name: string;
  sector: string;
  underlying: string;
  lot_size: number;
}

/** GET /api/portfolios/live -- real positions/cash aggregated fresh across
 * every connected real broker, never a stored row (see PortfolioHandler.GetLive). */
export interface LivePortfolio {
  cash: number;
  equity_value: number;
  positions: Array<{ symbol: string; qty: number; avg_cost: number; ltp: number }>;
  connections_included: number;
  connection_errors?: string[];
}

/** One row of GET /api/admin/users -- the customer-lookup search result. */
export interface AdminUserSummary {
  id: string;
  email: string;
  full_name: string;
  kyc_status: string;
  role: string;
  mfa_enabled: boolean;
  created_at: string;
  /** Only present when role === "admin". See models.AdminScopes. */
  admin_scopes?: string[];
}

/** One row of GET /api/admin/admins. */
export interface AdminScopeSummary {
  user_id: string;
  email: string;
  scopes: string[];
}

/** An operational alert needing admin attention -- distinct from RiskEvent,
 * which logs every routine risk decision. See models.OpsAlert. */
export interface OpsAlert {
  id: string;
  severity: "info" | "warning" | "critical" | string;
  source: "risk_engine" | "manual_test" | string;
  title: string;
  body: string;
  user_id: string | null;
  risk_event_id: string | null;
  created_at: string;
  acknowledged_by: string | null;
  acknowledged_at: string | null;
  acknowledged_note: string;
}

/** One row from the Audit Center -- see models.AuditLog. Append-only: no
 * row is ever updated or deleted, so what's fetched here is a permanent
 * record. actor_user_id is null only for a system/scheduled-job action. */
export interface AuditLogEntry {
  id: string;
  actor_user_id: string | null;
  actor_role: string;
  action: string;
  target_type: string;
  target_id: string;
  summary: string;
  before: string;
  after: string;
  ip_address: string;
  user_agent: string;
  created_at: string;
}

/** An admin-imposed restriction on one user's account. See
 * models.UserRestriction -- each kind is a narrow, increase-only gate. */
export interface UserRestriction {
  id: string;
  user_id: string;
  kind: "manual_trading_blocked" | "deployments_blocked" | string;
  reason: string;
  imposed_by: string;
  imposed_at: string;
  lifted_by: string | null;
  lifted_at: string | null;
}

/** One user's report of a public strategy -- see models.StrategyReport.
 * An open report has status "open" and null resolved fields/resolution_note. */
export interface StrategyReport {
  id: string;
  strategy_id: string;
  reporter_user_id: string;
  reason: string;
  status: "open" | "resolved" | string;
  created_at: string;
  resolved_by: string | null;
  resolved_at: string | null;
  resolution_note: string;
  unpublished: boolean;
}

/** One filing record for a strategy's SEBI algo-registration -- see
 * models.SEBIRegistration. status is never "unregistered"/"revoked" here;
 * those are Strategy.sebi_registration_status values (revoked = RevokedAt set). */
export interface SEBIRegistration {
  id: string;
  strategy_id: string;
  status: "pending" | "registered" | string;
  registration_number: string;
  document_reference: string;
  notes: string;
  filed_by: string;
  filed_at: string;
  revoked_by: string | null;
  revoked_at: string | null;
  revoked_reason: string;
}

/** Response shape of POST /api/admin/users/:userId/flatten -- see
 * FlattenHandler.FlattenAll. Best-effort per broker connection, so a 207 with
 * non-zero errors still returns this same shape. */
export interface FlattenResult {
  orders_cancelled: number;
  positions_closed: number;
  errors: number;
  connections: Array<{
    broker_connection_id: string;
    broker: string;
    skipped?: string;
    session_error?: string;
    orders_cancelled: number;
    cancel_errors?: string[];
    positions_closed: number;
    close_errors?: string[];
  }>;
}

/** A quote from GET /api/market/quote(s) -- `source` tells you honestly whether this is real-time, real-but-EOD-only (single-stock futures), or synthetic. */
export interface LiveQuote {
  symbol: string;
  price: number;
  change: number;
  change_percent: number;
  open: number;
  high: number;
  low: number;
  previous_close: number;
  volume: number;
  timestamp: string;
  source: "live" | "eod" | "synthetic";
}

export interface LiveCandle {
  time: string;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
}

export interface WatchlistItem {
  id: string;
  user_id: string;
  symbol: string;
  notes: string;
  created_at: string;
  name: string;
  sector: string;
}
