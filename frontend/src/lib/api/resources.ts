import { apiRequest, tokenStore, getApiBaseUrl, ApiError } from "./http";
import type { CustomRuleDefinition } from "@/lib/rule-format";
import type {
  User,
  Portfolio,
  PortfolioHistoryPoint,
  Position,
  BrokerConnection,
  BrokerKind,
  BrokerAccount,
  BrokerQuote,
  BrokerCandle,
  RiskSettings,
  Strategy,
  UserStrategyFavorite,
  Automation,
  Order,
  Trade,
  Notification,
  RiskEvent,
  ReconciliationRun,
  ShadowStatus,
  BacktestRun,
  BacktestRunWithWindows,
  BacktestWindowResult,
  ManualTradeResult,
  AdminDashboard,
  AdminSystemStats,
  FeatureFlag,
  AlertPreferences,
  ReportPreferences,
  ReportFile,
  KYCSubmission,
  LiveQuote,
  LiveCandle,
  WatchlistItem,
  SymbolMeta,
  FuturesSymbolMeta,
  AdminUserSummary,
  FlattenResult,
  LivePortfolio,
  TradeStats,
  OpsAlert,
  UserRestriction,
  SEBIRegistration,
  AdminScopeSummary,
  AutomationPnL,
  StrategyPnL,
  Recommendation,
  StrategyReport,
  AuditLogEntry,
  StrategyExplainResponse,
} from "./types";

/** Safely parse a field the Go API sends as a raw JSON string (jsonb columns are typed `string` in Go). */
function parseJsonField<T>(raw: unknown, fallback: T): T {
  if (typeof raw !== "string" || raw === "") return fallback;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

function mapStrategy(s: Strategy): Strategy {
  return {
    ...s,
    config: parseJsonField(s.config, {}),
    stats: parseJsonField(s.stats, {}),
  };
}

function mapAutomation(a: Automation): Automation {
  return {
    ...a,
    risk_config: parseJsonField(a.risk_config, {}),
    symbols: parseJsonField(a.symbols, []),
    strategies: a.strategies ? mapStrategy(a.strategies) : a.strategies,
  };
}

function mapTrade(t: Trade): Trade {
  return { ...t, explanation: parseJsonField(t.explanation, {}) };
}

function mapNotification(n: Notification): Notification {
  return { ...n, meta: parseJsonField(n.meta, null) };
}

function mapRiskEvent(e: RiskEvent): RiskEvent {
  return { ...e, payload: parseJsonField(e.payload, null) };
}

function mapBrokerConnection(b: BrokerConnection): BrokerConnection {
  return { ...b, permissions: parseJsonField(b.permissions, ["read"]) };
}

/** What a successful login/verify/MFA-challenge ultimately produces. */
export interface AuthUser {
  id: string;
  email: string;
  role: string;
}

export const authApi = {
  /**
   * Register no longer logs the user in synchronously -- it's gated on
   * email verification (see backend AuthHandler.Register), so there is no
   * session yet. dev_verification_link is only present outside production
   * (no real mailbox to check in dev/CI -- see handlers.devLinkForResponse);
   * it's undefined in a real deployment with SMTP configured.
   */
  async register(email: string, password: string, phone: string, fullName?: string) {
    return apiRequest<{ message: string; email: string; dev_verification_link?: string }>(
      "/api/auth/register",
      { method: "POST", body: { email, password, phone, full_name: fullName }, anonymous: true },
    );
  },

  async verifyEmail(token: string) {
    const data = await apiRequest<{ access_token: string; user: AuthUser }>(
      "/api/auth/verify-email",
      { method: "POST", body: { token }, anonymous: true },
    );
    tokenStore.setAccess(data.access_token);
    return data.user;
  },

  resendVerification(email: string) {
    return apiRequest<{ message: string; dev_link?: string }>("/api/auth/resend-verification", {
      method: "POST",
      body: { email },
      anonymous: true,
    });
  },

  /**
   * Login returns one of two shapes: a completed session, or -- when the
   * account has MFA enabled -- a short-lived pending token that must be
   * exchanged via verifyMFA (see AuthHandler.Login's mfa_required branch).
   * Callers should check `mfaRequired` before touching `user`.
   */
  async login(
    email: string,
    password: string,
  ): Promise<
    { mfaRequired: false; user: AuthUser } | { mfaRequired: true; mfaPendingToken: string }
  > {
    const data = await apiRequest<{
      access_token?: string;
      user?: AuthUser;
      mfa_required?: boolean;
      mfa_pending_token?: string;
    }>("/api/auth/login", { method: "POST", body: { email, password }, anonymous: true });

    if (data.mfa_required) {
      return { mfaRequired: true, mfaPendingToken: data.mfa_pending_token! };
    }
    tokenStore.setAccess(data.access_token!);
    return { mfaRequired: false, user: data.user! };
  },

  async verifyMFA(mfaPendingToken: string, code: string) {
    const data = await apiRequest<{ access_token: string; user: AuthUser }>(
      "/api/auth/mfa/verify",
      {
        method: "POST",
        body: { mfa_pending_token: mfaPendingToken, code },
        anonymous: true,
      },
    );
    tokenStore.setAccess(data.access_token);
    return data.user;
  },

  forgotPassword(email: string) {
    return apiRequest<{ message: string; dev_link?: string }>("/api/auth/forgot-password", {
      method: "POST",
      body: { email },
      anonymous: true,
    });
  },

  resetPassword(token: string, newPassword: string) {
    return apiRequest<{ message: string }>("/api/auth/reset-password", {
      method: "POST",
      body: { token, new_password: newPassword },
      anonymous: true,
    });
  },

  /**
   * Signs out everywhere. Calls the server so the token is actually REVOKED
   * (see auth.Claims.TokenVersion) rather than merely forgotten locally --
   * clearing localStorage does nothing to a token someone else has already
   * copied. Local state is cleared regardless of whether the call succeeds,
   * since the user's intent to be logged out shouldn't depend on the network.
   */
  async logout() {
    try {
      await apiRequest<{ success: boolean }>("/api/auth/logout", { method: "POST" });
    } catch {
      // Already expired, or offline. Clearing locally is still correct.
    } finally {
      tokenStore.clear();
    }
  },

  isAuthenticated() {
    return !!tokenStore.getAccess();
  },
};

export const mfaApi = {
  enroll: () =>
    apiRequest<{ secret: string; otpauth_url: string }>("/api/user/mfa/enroll", { method: "POST" }),
  confirm: (code: string) =>
    apiRequest<{ enabled: boolean; backup_codes: string[]; warning: string }>(
      "/api/user/mfa/confirm",
      { method: "POST", body: { code } },
    ),
  disable: (password: string) =>
    apiRequest<{ enabled: boolean }>("/api/user/mfa/disable", {
      method: "POST",
      body: { password },
    }),
};

/** DPDP self-serve data rights -- see backend handlers.GetDataExport /
 * handlers.CloseAccount doc comments for exactly what's included and what
 * "closing" an account does (scrub PII, keep the append-only financial/
 * audit trail). */
export const dataRightsApi = {
  export: () => apiRequest<Record<string, unknown>>("/api/user/data-export"),
  closeAccount: (password: string) =>
    apiRequest<{ message: string }>("/api/user/close-account", {
      method: "POST",
      body: { password },
    }),
};

/** Every known Phase 2 feature flag's current on/off state -- no admin
 * scope required, see handlers.ListEnabledFeatureFlags. Distinct from
 * adminApi.featureFlags() below, which returns the full admin-panel rows
 * (description/updated_by included) and needs an admin token. */
export const flagsApi = {
  list: () => apiRequest<Record<string, boolean>>("/api/feature-flags"),
};

/** GET /health -- the same endpoint Render's own healthCheckPath and
 * scripts/smoke-test.sh use, reused here for the public status page
 * (routes/status.tsx). No auth needed: this is a public, unauthenticated
 * route (see backend/internal/api/routes.go), unlike everything else in
 * this file. */
export const statusApi = {
  health: () => apiRequest<{ status: string; runtime: boolean }>("/health", { anonymous: true }),
};

export const userApi = {
  async me() {
    const [me, profile] = await Promise.all([
      apiRequest<{ user_id: string; role: string; admin_scopes: string[] | null }>("/api/me"),
      apiRequest<Omit<User, "id" | "role">>("/api/user/profile"),
    ]);
    const user: User = {
      ...profile,
      id: me.user_id,
      role: me.role,
      admin_scopes: me.admin_scopes ?? [],
    };
    return user;
  },

  updateProfile(updates: { full_name?: string; risk_profile?: string; phone?: string }) {
    return apiRequest<User>("/api/user/profile", { method: "POST", body: updates });
  },

  /** Self-attested, not a real SMS/OTP check -- see models.Profile.PhoneVerified. */
  verifyPhone() {
    return apiRequest<User>("/api/user/phone/verify", { method: "POST" });
  },

  submitKYC(input: { full_name: string; pan: string; dob: string }) {
    return apiRequest<User>("/api/user/kyc", { method: "POST", body: input });
  },

  /** Starts a full Persona identity-verification inquiry (government ID +
   * selfie/liveness match) -- see handlers.CreatePersonaInquiry. Returns a
   * URL to send the user to; the result arrives later via a webhook, not
   * inline in this response. */
  createPersonaInquiry() {
    return apiRequest<{ inquiry_id: string; verify_url: string }>("/api/user/kyc/persona-inquiry", {
      method: "POST",
    });
  },

  submitSupportMessage(message: string) {
    return apiRequest<{ success: boolean }>("/api/user/support", {
      method: "POST",
      body: { message },
    });
  },

  /** Starts a Razorpay subscription checkout -- see
   * handlers.BillingHandler.CreateSubscription. Returns a URL to send the
   * user to; the result arrives later via a webhook. */
  createSubscription() {
    return apiRequest<{ subscription_id: string; checkout_url: string }>(
      "/api/user/billing/subscribe",
      { method: "POST" },
    );
  },
  /** The caller's own trial/subscription state -- see
   * handlers.BillingHandler.GetBillingStatus. */
  billingStatus() {
    return apiRequest<{
      subscription_status: string;
      trial_days_used: number;
      trial_days_total: number;
      trial_expired: boolean;
    }>("/api/user/billing/status");
  },

  alertPreferences: () => apiRequest<AlertPreferences>("/api/user/alert-preferences"),
  updateAlertPreferences: (input: {
    email_enabled: boolean;
    email_address: string;
    webhook_enabled: boolean;
    webhook_url: string;
  }) =>
    apiRequest<AlertPreferences>("/api/user/alert-preferences", { method: "POST", body: input }),

  reportPreferences: () => apiRequest<ReportPreferences>("/api/user/report-preferences"),
  updateReportPreferences: (input: {
    daily_enabled: boolean;
    weekly_enabled: boolean;
    monthly_enabled: boolean;
  }) =>
    apiRequest<ReportPreferences>("/api/user/report-preferences", { method: "POST", body: input }),
};

export const reportsApi = {
  list: () => apiRequest<ReportFile[]>("/api/reports"),
  // A plain <a href> can't carry the bearer token this API needs (the
  // access token lives in memory, not a cookie -- see tokenStore; only the
  // refresh token is a cookie, and it's scoped to /api/auth so it wouldn't
  // reach this endpoint anyway), so downloading means fetching with the
  // token attached and handing the browser a Blob URL ourselves.
  async download(id: string, filename: string) {
    const res = await fetch(`${getApiBaseUrl()}/api/reports/${id}`, {
      headers: { Authorization: `Bearer ${tokenStore.getAccess() ?? ""}` },
    });
    if (!res.ok) throw new ApiError(res.status, "Failed to download report");
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    a.click();
    URL.revokeObjectURL(url);
  },
};

export const portfoliosApi = {
  list: () => apiRequest<Portfolio[]>("/api/portfolios"),
  paper: () => apiRequest<Portfolio>("/api/portfolios/paper"),
  /** Real positions/cash across every connected real broker, read fresh on
   * every call -- there is no stored "live portfolio" row (see
   * PortfolioHandler.GetLive's own doc comment for why). */
  live: () => apiRequest<LivePortfolio>("/api/portfolios/live"),
  /** Server now bounds this to a recent window plus the account's very
   * first snapshot (for the "return since inception" baseline) -- pass
   * `mode` to avoid fetching both books' history just to filter client-side. */
  history: (opts: { mode?: string; limit?: number } = {}) =>
    apiRequest<PortfolioHistoryPoint[]>("/api/portfolios/history", {
      query: { mode: opts.mode, limit: opts.limit },
    }),
  /** Adds virtual cash to the caller's own paper book. "live" isn't
   * accepted here -- a live portfolio's cash comes from the connected broker. */
  deposit: (mode: "paper", amount: number) =>
    apiRequest<Portfolio>(`/api/portfolios/${mode}/deposit`, { method: "POST", body: { amount } }),
  /** How much has been deposited into this portfolio since `since` --
   * scoped, not all-time, because the account's oldest visible equity
   * snapshot (history()'s [0]) can itself postdate an earlier deposit (see
   * GetDepositsSince's own doc comment). Used for the dashboard's "return
   * since inception" figure so a deposit doesn't read as trading profit. */
  depositsSince: (mode: string, since: string) =>
    apiRequest<{ total_deposited: number }>(`/api/portfolios/${mode}/deposits-since`, {
      query: { since },
    }),
};

export const positionsApi = {
  /** Filter by `mode` to keep a paper book and a live book apart -- without it the response mixes every mode into one list. */
  list: (opts: { portfolioId?: string; mode?: string } = {}) =>
    apiRequest<Position[]>("/api/positions", {
      query: { portfolio_id: opts.portfolioId, mode: opts.mode },
    }),
};

/** Motilal Oswal login fields, captured in-app (never env vars) -- see
 * models.BrokerCredential, encrypted at rest server-side. */
export interface MotilalOswalLogin {
  externalUserId: string;
  password: string;
  dob: string;
  totpSecret: string;
}

export const brokersApi = {
  list: async () => (await apiRequest<BrokerConnection[]>("/api/brokers")).map(mapBrokerConnection),
  connect: (broker: BrokerKind, accountLabel: string, motilalLogin?: MotilalOswalLogin) =>
    apiRequest<BrokerConnection>("/api/brokers", {
      method: "POST",
      body: {
        broker,
        accountLabel,
        ...(motilalLogin
          ? {
              external_user_id: motilalLogin.externalUserId,
              password: motilalLogin.password,
              dob: motilalLogin.dob,
              totp_secret: motilalLogin.totpSecret,
            }
          : {}),
      },
    }).then(mapBrokerConnection),
  disconnect: (id: string) =>
    apiRequest<{ success: boolean }>(`/api/brokers/${id}`, { method: "DELETE" }),
  account: (id: string) => apiRequest<BrokerAccount>(`/api/brokers/${id}/account`),
  toggleAutoTrading: (id: string, enabled: boolean) =>
    apiRequest<BrokerConnection>(`/api/brokers/${id}/auto-trading`, {
      method: "PATCH",
      body: { enabled },
    }).then(mapBrokerConnection),

  /** Model A (hosted login, default -- see backend broker.HostedLoginBroker).
   * Returns the URL to send the user's browser to; the broker redirects back
   * to /app/brokers/callback/:broker once they've logged in on its own site.
   * In explicit non-production Upstox sandbox mode, returns sandbox_mode so
   * the app can create a sandbox connection instead. */
  hostedLoginUrl: (broker: BrokerKind) =>
    apiRequest<{ login_url?: string; sandbox_mode?: boolean }>(`/api/brokers/hosted-login/${broker}/url`),

  /** Exchanges the raw callback query string (window.location.search) for a
   * completed connection -- see the brokers.callback.$broker route. */
  completeHostedLogin: (broker: BrokerKind, query: string, accountLabel?: string) =>
    apiRequest<BrokerConnection>(`/api/brokers/hosted-login/${broker}/callback`, {
      method: "POST",
      body: { query, accountLabel },
    }).then(mapBrokerConnection),

  reconcileNow: (id: string) =>
    apiRequest<ReconciliationRun>(`/api/brokers/${id}/reconcile`, { method: "POST" }).then(
      mapReconciliationRun,
    ),
  reconciliationHistory: async (id: string) =>
    (await apiRequest<ReconciliationRun[]>(`/api/brokers/${id}/reconciliation`)).map(
      mapReconciliationRun,
    ),
};

function mapReconciliationRun(r: ReconciliationRun): ReconciliationRun {
  return { ...r, discrepancies: parseJsonField(r.discrepancies, []) };
}

/** Motilal Oswal's own market data -- separate from marketApi (TwelveData/
 * synthetic, see /api/market/*): this hits MO's Market Data API directly.
 * Scoped to a specific connection -- MO requires a per-user login for
 * market data too, there's no connection-less server-wide path. */
export const motilalApi = {
  quotes: (connectionId: string, symbols: string[]) =>
    apiRequest<Record<string, BrokerQuote>>(`/api/brokers/${connectionId}/quotes`, {
      query: { symbols: symbols.join(",") },
    }),
  candles: (connectionId: string, symbol: string, interval = "1day", outputsize = 30) =>
    apiRequest<BrokerCandle[]>(`/api/brokers/${connectionId}/candles`, {
      query: { symbol, interval, outputsize },
    }),
};

export const riskApi = {
  get: () => apiRequest<RiskSettings>("/api/risk"),
  update: (settings: RiskSettings) =>
    apiRequest<RiskSettings>("/api/risk", { method: "POST", body: settings }),
  profileDefaults: (profile: string) =>
    apiRequest<RiskSettings>(`/api/risk/profile-defaults/${profile}`),
};

export const strategiesApi = {
  listPublic: async () => (await apiRequest<Strategy[]>("/api/strategies")).map(mapStrategy),
  mine: async () => (await apiRequest<Strategy[]>("/api/strategies/mine")).map(mapStrategy),
  getById: (id: string) => apiRequest<Strategy>(`/api/strategies/${id}`).then(mapStrategy),
  createBlend: (input: {
    name: string;
    description?: string;
    strategy_ids: string[];
    weights: number[];
    is_public: boolean;
  }) =>
    apiRequest<Strategy>("/api/strategies/blend", { method: "POST", body: input }).then(
      mapStrategy,
    ),
  createCustom: (input: {
    name: string;
    description?: string;
    rules: CustomRuleDefinition;
    is_public: boolean;
  }) =>
    apiRequest<Strategy>("/api/strategies/custom", { method: "POST", body: input }).then(
      mapStrategy,
    ),
  shadowStatus: (id: string) => apiRequest<ShadowStatus>(`/api/strategies/${id}/shadow-status`),
  favorites: () => apiRequest<UserStrategyFavorite[]>("/api/strategies/favorites"),
  toggleFavorite: (strategyId: string) =>
    apiRequest<{ isFavorite: boolean }>("/api/strategies/favorites/toggle", {
      method: "POST",
      body: { strategyId },
    }),

  recommendations: async () =>
    (await apiRequest<Recommendation[]>("/api/strategies/recommendations")).map(
      (r) => mapStrategy(r) as Recommendation,
    ),
  similar: async (id: string) =>
    (await apiRequest<Recommendation[]>(`/api/strategies/${id}/similar`)).map(
      (r) => mapStrategy(r) as Recommendation,
    ),
  rate: (id: string, stars: number) =>
    apiRequest<{ stars: number }>(`/api/strategies/${id}/rate`, {
      method: "POST",
      body: { stars },
    }),
  report: (id: string, reason: string) =>
    apiRequest<{ id: string }>(`/api/strategies/${id}/report`, {
      method: "POST",
      body: { reason },
    }),
  runBacktest: (id: string) =>
    apiRequest<{ run: BacktestRun; windows: BacktestWindowResult[] }>(
      `/api/strategies/${id}/backtest`,
      { method: "POST" },
    ).then((r) => ({ ...r, run: mapBacktestRun(r.run) })),
  backtestHistory: async (id: string) =>
    (await apiRequest<BacktestRunWithWindows[]>(`/api/strategies/${id}/backtests`)).map(
      mapBacktestRun,
    ),
};

function mapBacktestRun<T extends BacktestRun>(r: T): T {
  return { ...r, assumptions: parseJsonField(r.assumptions, []) };
}

export const automationsApi = {
  list: async () => (await apiRequest<Automation[]>("/api/automations")).map(mapAutomation),
  create: (input: {
    strategy_id: string;
    broker_connection_id?: string | null;
    mode: "paper" | "live";
    capital: number;
    risk_config?: Record<string, unknown>;
    /** Which candidate-pool rule this automation uses -- "all" (every
     * tracked stock, the default when omitted), "watchlist", or "custom".
     * See models.Automation.UniverseMode. */
    universe_mode?: "all" | "watchlist" | "custom";
    /** Only read when universe_mode is "custom" -- confines THIS
     * automation's candidate pool to exactly these tickers. */
    symbols?: string[];
    /** Bar granularity this automation's strategy signals are generated
     * from -- omitted/"1day" is the pre-existing behavior. See
     * models.Automation.Timeframe. */
    timeframe?: string;
    /** Only read when timeframe is "custom" -- bucket size in trading days. */
    custom_timeframe_days?: number;
    /** "equity" (default) or "futures" -- futures ranks over the continuous
     * "-FUT" universe and is paper-only + feature-flag gated. */
    instrument_type?: "equity" | "futures";
  }) =>
    apiRequest<Automation>("/api/automations", {
      method: "POST",
      body: {
        ...input,
        risk_config: input.risk_config ? JSON.stringify(input.risk_config) : undefined,
      },
    }).then(mapAutomation),
  /**
   * Change an automation's status. `closePositions` liquidates whatever it
   * still holds as part of stopping it -- opt-in, because "stop trading but
   * leave me the shares" is an equally valid intent and must not be assumed.
   * Returns 207 with `close_error` when the status changed but the
   * liquidation didn't (e.g. live positions, which are never auto-sold).
   */
  updateStatus: (id: string, status: "running" | "paused" | "stopped", closePositions = false) =>
    apiRequest<{ automation: Automation; positions_closed: number; close_error?: string }>(
      `/api/automations/${id}/status`,
      { method: "PATCH", body: { status, close_positions: closePositions } },
    ),
  updateCapital: (id: string, capital: number) =>
    apiRequest<Automation>(`/api/automations/${id}/capital`, {
      method: "PATCH",
      body: { capital },
    }).then(mapAutomation),
  /**
   * Change every field chosen at deploy time -- mode, broker, capital, risk
   * overrides, candidate pool/symbols, timeframe -- not just capital. Mirrors
   * `create`'s input shape (minus strategy_id, which never changes post-
   * deploy) and re-runs the same server-side validation `create` does, since
   * KYC/SEBI/broker status and the account's own capital can all have moved
   * since the automation was first deployed. See AutomationHandler.UpdateConfig.
   */
  updateConfig: (
    id: string,
    input: {
      mode: "paper" | "live";
      broker_connection_id?: string | null;
      capital: number;
      risk_config?: Record<string, unknown>;
      universe_mode?: "all" | "watchlist" | "custom";
      symbols?: string[];
      timeframe?: string;
      custom_timeframe_days?: number;
      instrument_type?: "equity" | "futures";
    },
  ) =>
    apiRequest<Automation>(`/api/automations/${id}/config`, {
      method: "PATCH",
      body: {
        ...input,
        risk_config: input.risk_config ? JSON.stringify(input.risk_config) : undefined,
      },
    }).then(mapAutomation),
  remove: (id: string) =>
    apiRequest<{ success: boolean }>(`/api/automations/${id}`, { method: "DELETE" }),
  /** Realized + unrealized P&L for every one of the caller's own automations
   * -- see handlers.AutomationHandler.GetPnL. Optional mode filter. */
  pnl: (mode?: string) => apiRequest<AutomationPnL[]>("/api/automations/pnl", { query: { mode } }),
  /**
   * Sell some or all of an automation's own attributed holding at market, on
   * the user's own schedule rather than waiting for the strategy's next sell
   * signal -- see AutomationHandler.Sell's doc comment. The proceeds land in
   * the one shared cash pool per (user, mode) same as any other sell, and
   * this sell's P&L is credited/debited into the automation's own Capital
   * (risk.CreditAutomationCapital) -- a profit grows its allocation, a loss
   * shrinks it.
   *
   * URL path stays "/realize" (this method's pre-rename name) rather than
   * "/sell" -- see routes.go's registration comment for why: renaming the
   * wire path would need a perfectly synced backend+frontend deploy to avoid
   * a 404 window, since they deploy independently here.
   */
  sell: (id: string, input: { symbol: string; qty: number; idempotency_key?: string }) =>
    apiRequest<{ order: Order; trade: Trade; portfolio: Portfolio; realized_pnl: number }>(
      `/api/automations/${id}/realize`,
      { method: "POST", body: input },
    ),
  /**
   * Stop every one of the caller's own automations and sell whatever each
   * one attributably holds, in one action -- see
   * AutomationHandler.StopSellAll's doc comment. Requires the exact
   * confirmation phrase, not a boolean -- see that same doc comment for why.
   */
  stopSellAll: () =>
    apiRequest<{
      stopped: number;
      positions_closed: number;
      errors: number;
      automations: Array<{
        automation_id: string;
        strategy_name: string;
        mode: string;
        previous_status: string;
        positions_closed: number;
        error?: string;
      }>;
    }>("/api/automations/stop-sell-all", {
      method: "POST",
      body: { confirm: "STOP AND SELL ALL" },
    }),
};

export const tradesApi = {
  list: async (opts: { mode?: string; limit?: number } = {}) =>
    (await apiRequest<Trade[]>("/api/trades", { query: opts })).map(mapTrade),
  /** Win rate, profit factor, gross/net P&L, and a monthly breakdown,
   * computed server-side over the mode's FULL trade history -- unlike
   * `list`, this is never capped, so it reflects every trade since the
   * first automation of this mode was deployed. `mode` is required. */
  stats: (mode: string) => apiRequest<TradeStats>("/api/trades/stats", { query: { mode } }),
  placeManual: (input: {
    symbol: string;
    side: "buy" | "sell";
    qty: number;
    order_type: "market" | "limit" | "stop";
    limit_price?: number;
    stop_price?: number;
    broker_connection_id?: string | null;
    /** Retry the same request (network timeout, double click) with this unchanged and the backend returns the original order instead of placing a second one. */
    idempotency_key?: string;
  }) => apiRequest<ManualTradeResult>("/api/trades/manual", { method: "POST", body: input }),
};

export const ordersApi = {
  list: (opts: { mode?: string; limit?: number; symbol?: string; open?: boolean } = {}) =>
    apiRequest<Order[]>("/api/orders", {
      query: { ...opts, open: opts.open ? "true" : undefined },
    }),
  modify: (id: string, input: { qty?: number; stop_price?: number; limit_price?: number }) =>
    apiRequest<Order>(`/api/orders/${id}`, { method: "PATCH", body: input }),
  cancel: (id: string) => apiRequest<Order>(`/api/orders/${id}/cancel`, { method: "POST" }),
};

export const notificationsApi = {
  list: async () => (await apiRequest<Notification[]>("/api/notifications")).map(mapNotification),
  markAllRead: () =>
    apiRequest<{ success: boolean }>("/api/notifications/mark-read", { method: "POST" }),
};

export const adminApi = {
  dashboard: () => apiRequest<AdminDashboard>("/api/admin/dashboard"),
  /** Omit userId for the recent-across-everyone view; pass it (from
   * searchUsers) to scope to one customer -- see the Customers tab. */
  automations: async (userId?: string) =>
    (await apiRequest<Automation[]>("/api/admin/automations", { query: { user_id: userId } })).map(
      mapAutomation,
    ),
  trades: async (userId?: string) =>
    (await apiRequest<Trade[]>("/api/admin/trades", { query: { user_id: userId } })).map(mapTrade),
  /** Realized + unrealized P&L combined across every user who has ever
   * deployed each marketplace strategy -- see AdminHandler.GetStrategyPnL.
   * Deliberately hits /admin/strategy-pnl, not /admin/strategies/pnl -- see
   * that route's own comment in routes.go for why. */
  strategyPnL: () => apiRequest<StrategyPnL[]>("/api/admin/strategy-pnl"),
  brokers: async (userId?: string) =>
    (
      await apiRequest<BrokerConnection[]>("/api/admin/brokers", { query: { user_id: userId } })
    ).map(mapBrokerConnection),
  riskEvents: async (userId?: string) =>
    (await apiRequest<RiskEvent[]>("/api/admin/risk-events", { query: { user_id: userId } })).map(
      mapRiskEvent,
    ),
  /** Audit Center (SPEC.md's SVC-AO-11) -- filters map directly to
   * AdminHandler.auditLogFilters' query params; omit a key to not filter
   * on it. Capped server-side at 200 rows -- use exportAuditLog for a
   * bulk pull. */
  auditLog: (filters: {
    actor_user_id?: string;
    action?: string;
    target_type?: string;
    target_id?: string;
    since?: string;
    until?: string;
  }) => apiRequest<AuditLogEntry[]>("/api/admin/audit-log", { query: filters }),
  /** Same filters as auditLog, but streams a CSV download (platform_admin
   * only) -- same token-attached-fetch-then-Blob-URL pattern reportsApi.download
   * already uses, since a plain <a href> can't carry the bearer token. */
  async exportAuditLog(filters: {
    actor_user_id?: string;
    action?: string;
    target_type?: string;
    target_id?: string;
    since?: string;
    until?: string;
  }) {
    const params = new URLSearchParams(
      Object.entries(filters).filter(([, v]) => v) as [string, string][],
    );
    const res = await fetch(`${getApiBaseUrl()}/api/admin/audit-log/export?${params}`, {
      headers: { Authorization: `Bearer ${tokenStore.getAccess() ?? ""}` },
    });
    if (!res.ok) throw new ApiError(res.status, "Failed to export audit log");
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `flowtrade-audit-log-${new Date().toISOString().slice(0, 10)}.csv`;
    a.click();
    URL.revokeObjectURL(url);
  },
  /** Customer lookup -- email substring, at least 3 characters (enforced
   * server-side too). See AdminHandler.SearchUsers. */
  searchUsers: (q: string) => apiRequest<AdminUserSummary[]>("/api/admin/users", { query: { q } }),
  /** The emergency stop: cancels every resting real-broker order and closes
   * every open real-broker position for one user. Requires the exact phrase
   * "FLATTEN ALL POSITIONS" -- see FlattenHandler.FlattenAll's own doc
   * comment for why this has no lesser confirmation. */
  flattenAll: (userId: string, confirm: string) =>
    apiRequest<FlattenResult>(`/api/admin/users/${userId}/flatten`, {
      method: "POST",
      body: { confirm },
    }),
  systemStats: () => apiRequest<AdminSystemStats>("/api/admin/system-stats"),
  /** Every Phase 2 rollout flag -- see backend internal/featureflags. */
  featureFlags: () => apiRequest<FeatureFlag[]>("/api/admin/feature-flags"),
  /** platform_admin only -- see handlers.AdminHandler.SetFeatureFlag. */
  setFeatureFlag: (key: string, enabled: boolean) =>
    apiRequest<{ key: string; enabled: boolean }>(`/api/admin/feature-flags/${key}`, {
      method: "PATCH",
      body: { enabled },
    }),
  /** Community-strategy moderation queue -- defaults to open reports. */
  strategyReports: (status: string = "open") =>
    apiRequest<StrategyReport[]>("/api/admin/strategy-reports", { query: { status } }),
  resolveStrategyReport: (id: string, note: string, unpublish: boolean) =>
    apiRequest<StrategyReport>(`/api/admin/strategy-reports/${id}/resolve`, {
      method: "POST",
      body: { note, unpublish },
    }),
  kycSubmissions: (status: string = "submitted") =>
    apiRequest<KYCSubmission[]>("/api/admin/kyc", { query: { status } }),
  reviewKYC: (userId: string, decision: "approve" | "reject", notes?: string) =>
    apiRequest<KYCSubmission>(`/api/admin/kyc/${userId}/decision`, {
      method: "POST",
      body: { decision, notes: notes ?? "" },
    }),
  /** Full filing history for one strategy -- active and revoked alike. */
  sebiRegistrations: (strategyId: string) =>
    apiRequest<SEBIRegistration[]>(`/api/admin/strategies/${strategyId}/sebi-registrations`),
  fileSebiRegistration: (
    strategyId: string,
    body: {
      status: "pending" | "registered";
      registration_number?: string;
      document_reference?: string;
      notes?: string;
    },
  ) =>
    apiRequest<SEBIRegistration>(`/api/admin/strategies/${strategyId}/sebi-registration`, {
      method: "POST",
      body,
    }),
  /** Admin Strategy Guide: real entry/exit numbers, formulas, and one
   * winning + one losing example trade for one strategy -- see
   * handlers.BacktestHandler.ExampleTrades. Always fast (no backtest runs
   * inline); the examples come from the canonical sweep's own cached
   * result. */
  strategyExplain: (strategyId: string) =>
    apiRequest<StrategyExplainResponse>(`/api/admin/strategies/${strategyId}/explain`),
  revokeSebiRegistration: (registrationId: string, reason: string) =>
    apiRequest<SEBIRegistration>(`/api/admin/sebi-registrations/${registrationId}/revoke`, {
      method: "POST",
      body: { reason },
    }),
  updateMinCapital: (strategyId: string, minCapital: number) =>
    apiRequest<Strategy>(`/api/admin/strategies/${strategyId}/min-capital`, {
      method: "PATCH",
      body: { min_capital: minCapital },
    }),
  haltAutomations: () =>
    apiRequest<{ success: boolean }>("/api/admin/halt-automations", { method: "POST" }),
  /** Pairs with haltAutomations -- resumes only what the platform-wide halt paused, never an automation a user paused themselves. */
  resumeAutomations: () =>
    apiRequest<{ success: boolean; resumed: number }>("/api/admin/resume-automations", {
      method: "POST",
    }),
  /** HaltAutomations/ResumeAutomations scoped to one user -- see
   * AdminHandler.HaltUserAutomations. */
  haltUser: (userId: string) =>
    apiRequest<{ success: boolean; paused: number }>(`/api/admin/users/${userId}/halt`, {
      method: "POST",
    }),
  resumeUser: (userId: string) =>
    apiRequest<{ success: boolean; resumed: number }>(`/api/admin/users/${userId}/resume`, {
      method: "POST",
    }),
  /** Full history (active and lifted) for one user -- see
   * models.UserRestriction's own doc comment for what each kind gates. */
  userRestrictions: (userId: string) =>
    apiRequest<UserRestriction[]>(`/api/admin/users/${userId}/restrictions`),
  imposeRestriction: (userId: string, kind: string, reason: string) =>
    apiRequest<UserRestriction>(`/api/admin/users/${userId}/restrictions`, {
      method: "POST",
      body: { kind, reason },
    }),
  liftRestriction: (id: string) =>
    apiRequest<UserRestriction>(`/api/admin/restrictions/${id}/lift`, { method: "POST" }),
  /** SPEC.md's Phase 1 "basic incident/alert flow". Omit unacknowledgedOnly
   * to see everything, acknowledged history included. */
  alerts: (unacknowledgedOnly?: boolean) =>
    apiRequest<OpsAlert[]>("/api/admin/alerts", {
      query: unacknowledgedOnly ? { unacknowledged: "true" } : undefined,
    }),
  acknowledgeAlert: (id: string, note?: string) =>
    apiRequest<OpsAlert>(`/api/admin/alerts/${id}/acknowledge`, {
      method: "POST",
      body: { note: note ?? "" },
    }),
  /** Raises a synthetic alert with no real operational meaning -- the
   * deliberate way to verify the alert + acknowledgment flow end to end. */
  raiseTestAlert: () => apiRequest<OpsAlert>("/api/admin/alerts/test", { method: "POST" }),
  /** Sends one real email through the configured transport (Brevo/SMTP) and
   * reports the concrete result -- the way to tell a broken provider (bad
   * key, unverified sender, quota) apart from a downstream deliverability
   * problem when verification / password-reset emails aren't arriving.
   * `to` defaults server-side to the calling admin's own account email. */
  sendTestEmail: (to?: string) =>
    apiRequest<{
      transport: string;
      sender: string;
      public_app_url: string;
      recipient: string;
      sent: boolean;
      error?: string;
    }>("/api/admin/email/test", { method: "POST", body: { to: to ?? "" } }),
  /** Refreshes every public strategy's marketplace backtest stats
   * immediately instead of waiting for the next scheduled sweep -- runs
   * async server-side; an alert appears on the Alerts tab when it finishes. */
  recomputeBacktests: () =>
    apiRequest<{ success: boolean; message: string }>("/api/admin/backtests/recompute", {
      method: "POST",
    }),
  /** Every admin account and the granular scopes each currently holds --
   * platform_admin only. See models.AdminScopes. */
  listAdminScopes: () => apiRequest<AdminScopeSummary[]>("/api/admin/admins"),
  /** userId must already hold the coarse "admin" role -- this widens an
   * existing admin account, it can't create one from scratch. */
  grantAdminScope: (userId: string, scope: string) =>
    apiRequest<{ user_id: string; scope: string }>(`/api/admin/users/${userId}/admin-scopes`, {
      method: "POST",
      body: { scope },
    }),
  revokeAdminScope: (userId: string, scope: string) =>
    apiRequest<{ user_id: string; scope: string }>(
      `/api/admin/users/${userId}/admin-scopes/${scope}/revoke`,
      { method: "POST" },
    ),
};

export const marketApi = {
  /** Static ticker/name/sector metadata for the tracked NIFTY 500 universe --
   * no price, no upstream call. Use for labels/allocation, not quotes. */
  symbols: () => apiRequest<SymbolMeta[]>("/api/market/symbols"),
  /** Catalogued NSE single-stock futures (continuous "-FUT" tickers), each
   * with its lot size. Gated behind FLAG_SINGLE_STOCK_FUTURES (403 otherwise);
   * admins always see it. */
  futuresSymbols: () => apiRequest<FuturesSymbolMeta[]>("/api/market/futures-symbols"),
  quote: (symbol: string) => apiRequest<LiveQuote>("/api/market/quote", { query: { symbol } }),
  quotes: (symbols: string[]) =>
    apiRequest<Record<string, LiveQuote>>("/api/market/quotes", {
      query: { symbols: symbols.join(",") },
    }),
  candles: (symbol: string, interval = "1min", outputsize = 30) =>
    apiRequest<LiveCandle[]>("/api/market/candles", {
      query: { symbol, interval, outputsize },
    }),
  /** NSE session open/closed right now, and why (weekend/holiday/after-hours)
   * -- the same check that gates every automation's tick, surfaced so a
   * quiet dashboard on a non-trading day doesn't read as a silent failure. */
  status: () => apiRequest<{ open: boolean; reason: string }>("/api/market/status"),
};

export const watchlistApi = {
  list: () => apiRequest<WatchlistItem[]>("/api/watchlist"),
  add: (symbol: string, notes?: string) =>
    apiRequest<WatchlistItem>("/api/watchlist", { method: "POST", body: { symbol, notes } }),
  remove: (symbol: string) =>
    apiRequest<{ success: boolean }>(`/api/watchlist/${symbol}`, { method: "DELETE" }),
};
