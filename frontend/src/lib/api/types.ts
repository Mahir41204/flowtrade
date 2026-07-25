export interface User {
  id: string;
  email: string;
  full_name: string;
  kyc_status: string;
  risk_profile: string;
  role: string;
}

export interface Portfolio {
  id: string;
  user_id: string;
  mode: "paper" | "live_sim";
  cash: number;
  equity_value: number;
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
  symbol: string;
  qty: number;
  avg_cost: number;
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
  auth_mode: "hosted" | "direct" | "";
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
  backtest_status?: string;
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
  created_at: string;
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
  mode: "paper" | "live_sim";
  capital: number;
  status: "running" | "paused" | "stopped";
  risk_config: Record<string, unknown>;
  started_at: string;
  last_tick_at: string | null;
  last_rebalance_at: string | null;
  strategies: Strategy;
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
  created_at: string;
}

export interface TradeExplanation {
  strategy?: string;
  reason?: string;
  triggeredRule?: string;
  marketContext?: { close: number; sma20: number; sma50: number; rsi14: number };
  riskEvaluation?: { reason?: string; sizingReason?: string };
  sizingModel?: string;
  sizingReason?: string;
  algoId?: string;
  executionTs?: string;
  source?: string;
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
  broker_result?: {
    broker_order_id: string;
    status: string;
    filled_qty: number;
    avg_price: number;
    reason: string;
  };
}

export interface AdminDashboard {
  users: number;
  automations: number;
  trades: number;
}

/** Static metadata from GET /api/market/symbols -- no price, just ticker/name/sector for lookups. */
export interface SymbolMeta {
  ticker: string;
  name: string;
  sector: string;
}

/** A quote from GET /api/market/quote(s) -- `source` tells you honestly whether this is real or synthetic. */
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
  source: "live" | "synthetic";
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
