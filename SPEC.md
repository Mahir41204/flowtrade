# SPEC.md — Autonomous Investment & Algorithmic Trading Platform

> Condensed, session-ready spec. Full source docs live in `/docs` (description.md,
> srs.md, architecture.md, db-design.md) — read those only when this file doesn't
> have the detail you need. **If this file and `/docs` ever disagree, this file
> wins** — it reflects decisions actually made, not the original vision draft.
> All tech-stack decisions below are **locked**, not placeholders — don't
> relitigate them without explicit direction.

---

## 1. Problem Statement & Core User Flows

The platform lets an individual investor connect a brokerage account, choose an
investment strategy from a curated marketplace (or, later, build their own), and
delegate ongoing trade execution to an automated engine — while retaining full
transparency (every trade is explainable: which strategy, which signal, which risk
check, why an order was rejected). Manual trading is supported as a secondary path
through the same order pipeline. The platform is explicitly **not** a brokerage
itself — it sits between the investor and one or more real brokers.

**Core flows (MVP-relevant subset):**
1. **Onboarding** — sign up → verify email → enable MFA → connect a broker account.
2. **Strategy activation** — browse strategies → read strategy docs → configure
   (capital, risk limits, parameters) → review risk → confirm authorization →
   activate (paper mode first).
3. **Autonomous execution loop** — Strategy Manager loads config → Strategy
   Execution Engine evaluates market data → generates candidate order → **Risk
   Engine gate** (mandatory, no exceptions) → Order Management System creates
   order → Broker Adapter submits it → fill confirmed → Portfolio Engine updates
   holdings/cash → notification sent → audit entry written.
4. **Manual trading** — same OMS/broker path as automated orders, just
   user-initiated.
5. **Monitoring** — dashboard shows portfolio state, automation status, recent
   automated actions, notifications.

---

## 2. Canonical Naming

The four source documents used inconsistent terminology in a few places. This
spec resolves every case in favor of **db-design.md's** naming, since that's
closest to what the code will actually reference. Treat the following as the
single source of truth:

- **Strategy lifecycle stages** (`strategy.strategies.lifecycle_stage` /
  `strategy.strategy_versions.lifecycle_stage`):
  `draft → internal_development → testing → backtesting → paper_trading →
  verification → released → deprecated → retired`.
  (Supersedes the two differently-worded lifecycle lists in description.md/srs.md.)
- **Order status** (`trading.orders.status`):
  `created → validated → risk_approved | risk_rejected → broker_submitted →
  accepted → partially_filled → filled | cancelled | rejected | expired →
  archived`.
- **Event names** (aligned to the granularity the DB actually records, via
  `trading.order_state_transitions` and `trading.risk_evaluations`): `User
  Registered`, `Broker Connected`, `Strategy Activated`, `Market Updated`,
  `Strategy Evaluated`, `Signal Generated`, `Risk Approved` / `Risk Rejected`,
  `Order Submitted`, `Order Filled`, `Portfolio Updated`, `Notification Sent`,
  `Analytics Updated`, `Audit Logged`. (Supersedes the SRS's coarser "Order
  Executed" / "Audit Event Created" summary list.)
- **Third application name:** always **"Admin & Ops Platform"** — not "Admin
  Portal," "Admin Platform," or "Ops Platform."

---

## 3. Locked Tech Stack Decisions

| Layer | Decision | Notes |
|---|---|---|
| **Backend language** | **Go 1.22+** | Goroutines are a strong natural fit for the per-portfolio sharded, concurrent strategy-execution model called for in architecture.md §5.5. |
| **Database** | **PostgreSQL 16+** | Per db-design.md; schema-per-bounded-context on one physical cluster. |
| **HTTP framework** | `chi` router on `net/http` | For Customer Portal BFF and Admin & Ops REST APIs. Stdlib-compatible, no magic. |
| **Internal service RPC** | gRPC (`google.golang.org/grpc`), protobuf contracts per service | For Trading Engine internal calls where a caller needs an immediate, typed answer (Risk Engine approval, Broker Adapter calls) — matches architecture.md §4.1's REST/gRPC pattern. |
| **DB access** | `pgx` driver + `sqlc`-generated queries | No heavyweight ORM — the schema leans on partitioning, `CHECK` constraints, and exotic indexes that an ORM tends to fight. `sqlc` keeps hand-written SQL (matching db-design.md exactly) while still getting typed Go structs. |
| **Migrations** | `golang-migrate` | Plain up/down SQL files, compatible with the `pg_partman`-based partitioning strategy already specified. |
| **Cache** | Redis | Per db-design.md §28 (reference data, feature flags, session lookup). |
| **Event bus** | **NATS JetStream** | Durable, per-subject-ordered, official Go client, trivially self-hostable (single binary) even for local Phase 0 dev — a much lighter operational footprint than Kafka for this stage. |
| **Cloud provider** | **AWS** | Chosen for the breadth of managed services matching this architecture 1:1 (RDS/Aurora Postgres, EKS, Secrets Manager, KMS). |
| **Container orchestration** | Amazon EKS | Target for Phase 1+ production. **Phase 0 does not need this** — run services locally via Docker Compose; see §7. |
| **Service mesh** | Linkerd | Lighter-weight than Istio, good gRPC fit. Introduced Phase 2 alongside the full zero-trust mesh; not required for Phase 0/1. |
| **Secrets management** | AWS Secrets Manager + AWS KMS (envelope encryption) | Resolves an implicit dependency db-design.md already assumed — broker credentials and MFA secrets are specified as "KMS-backed" encrypted columns (§8.1.3, §8.3.3) without ever naming a KMS product. Local dev uses a `.env` file (never committed) instead. |
| **Frontend — Customer Portal** | React + TypeScript, **Next.js** | Public-facing, benefits from SSR for performance/SEO. |
| **Frontend — Admin & Ops Platform** | React + TypeScript, Vite SPA | Internal-only tool, no SSR/SEO need — keep it simpler than the Portal. |
| **First broker integration** | **Alpaca Markets** (paper trading endpoint) | Well-documented REST API, first-class paper-trading sandbox, no minimum-capital friction for dev/testing. |
| **First market data provider** | Alpaca Market Data API (same account) | No separate vendor needed for MVP — satisfies the Phase 0 non-goal of a single data source. |
| **Auth — password/session** | Argon2id password hashing, opaque refresh tokens hashed in Postgres, Redis as primary session-validity cache with Postgres as durable backing store | Matches db-design.md's `identity.user_credentials` / `identity.user_sessions` design exactly. |
| **Auth — MFA** | TOTP first (`identity.mfa_devices.device_type = 'totp'`) | WebAuthn and SMS factors are schema-ready but not built for Phase 0. |
| **Auth — OAuth provider** | Google OAuth | First provider when OAuth is built (v1, not MVP — Phase 0 is email/password + TOTP only). |
| **Identity verification (KYC) vendor** | Persona | Phase 2 item. Phase 0/1 stub the `identity_verification_status` field rather than integrating a real vendor. |
| **Error handling convention** | JSON error envelope: `{"error": {"code": "snake_case_code", "message": "...", "request_id": "uuid"}}`; shared internal error taxonomy (validation / unauthorized / forbidden / not_found / conflict / internal) mapped to HTTP status at the transport boundary only | Go errors stay wrapped/sentinel internally; never leak raw Go error strings to clients. |
| **Config / env approach** | Env vars → typed config struct (`envconfig` or `viper`); `.env` for local dev only; real secrets always from Secrets Manager in deployed environments | 12-factor style. |

**Still genuinely open (business/legal, not engineering-blocking for MVP):**
target regulatory jurisdiction(s) and monetization model. Both are explicitly
excluded from Phase 0 scope (paper-only, no billing — see §7), so they don't
block engineering work; revisit before any live-money launch.

---

## 4. Architecture Summary

Three independently deployable applications + shared platform services. Frontends
are presentation-only; all business logic lives in backend services.

| Application | Exposure | Owns | Never does |
|---|---|---|---|
| **Customer Portal** | Public internet | Onboarding, profile, dashboard, marketplace browsing/config, portfolio views, manual order entry, notifications, reporting | Trade execution, direct broker calls |
| **Trading Engine** | Private network, **no public ingress ever** | Strategy execution, risk validation, order management, broker comms, portfolio sync, reconciliation | Auth, UI, customer profile mgmt, admin dashboards |
| **Admin & Ops Platform** | Internal-only, authenticated corp network | Ops visibility, support tooling, strategy ops console, SOC, incident/alert mgmt, audit, BI, emergency controls | Customer trading activity, strategy execution |

**Non-negotiable structural rules** (from every source doc, repeated for emphasis
— these hold at every phase, MVP included):
- Every strategy (curated or custom) runs as a **plugin** behind a fixed
  `Input → Strategy Interface → Execution Result` contract. The engine is never
  modified to add a strategy.
- **Every** candidate order passes through the centralized **Risk Engine** before
  it can reach a broker. No strategy calls a broker directly.
- All broker communication goes through a single **Broker Adapter Layer**. Adding
  a broker = one new adapter, zero changes elsewhere.
- Market data is abstracted behind a **provider interface** — vendors are
  swappable by config, not code.
- Order creation is **idempotent** (idempotency key, `ON CONFLICT DO NOTHING`) —
  no duplicate executions, ever. A delayed order is fine; a duplicate order is a
  critical bug.
- Financial history and audit logs are **append-only** — corrections are new
  rows, never `UPDATE`/`DELETE`.
- Portfolio state is **always derived from verified broker responses**, never
  assumed.

### Go-specific implementation notes

- **Strategies are not loaded via Go's native `plugin` package.** That package
  requires exact toolchain/build-flag matching between host and plugin, is
  Linux-only, and can't unload — too fragile for a "strategy plugin
  architecture" that's supposed to be a long-term extensibility point. Instead:
  a **compile-time strategy registry** — each strategy implements a shared
  `Strategy` interface and self-registers via `init()`; strategies ship in the
  same binary through Phase 0/1. This still satisfies "the engine is never
  modified to add a strategy" at the code-organization level (new strategy = new
  package + registration, zero changes to the execution engine's core loop).
  When the Custom Strategy Builder (Phase 2) needs to run genuinely
  third-party/user-authored code, evaluate real sandboxing then — WASM
  (`wazero`) or an out-of-process gRPC strategy runner — not Go's `plugin`
  package.
- Internal service-to-service calls: gRPC with protobuf-defined contracts per
  service boundary (one `.proto` per `SVC-TE-*`), generated Go stubs.
- Idempotency is enforced at the `sqlc`/`pgx` query layer: every order-creation
  query is `INSERT ... ON CONFLICT (idempotency_key) DO NOTHING`, matching
  db-design.md §8.7.1 exactly.

**Communication:** synchronous REST/gRPC for request/response (config validation,
manual orders, admin reads); async events over NATS JetStream for state
propagation (order filled → portfolio updated → notification sent → analytics
updated → audit logged).

**Data flow direction:** Trading Engine → events → Customer Portal read models /
Admin dashboards. Portal and Admin never query Trading Engine's databases
directly — only through events or scoped gRPC/REST APIs.

---

## 5. Condensed Schema (table names, key fields, relationships only)

Full DDL lives in `db-design.md` in `/docs`. This is the map, not the blueprint.

### `identity` — auth & RBAC
| Table | Key fields | Relationships |
|---|---|---|
| `users` | email, status, failed_login_count | root identity; 1:1 `customer.profiles`; 1:N broker_accounts, sessions, notifications |
| `user_credentials` | password_hash (argon2id) | 1:1 `users` |
| `mfa_devices` | device_type, is_primary | N:1 `users` |
| `user_sessions` | refresh_token_hash, expires_at, revoked_at | N:1 `users`; partitioned monthly |
| `oauth_identities` | provider, provider_user_id | N:1 `users` |
| `admin_users`, `roles`, `permissions`, `role_permissions`, `admin_user_roles` | role codes, permission codes | RBAC for internal staff only |

### `customer` — profile & preferences
| Table | Key fields | Relationships |
|---|---|---|
| `profiles` | name, country, timezone, identity_verification_status | 1:1 `identity.users`; parent of below |
| `investment_profiles` | objectives[], experience_level, preferred markets/sectors | 1:1 `profiles` |
| `risk_preferences` | risk_tolerance, max_allocation/loss/position/exposure_pct | 1:1 `profiles`; read by Risk Engine, copied into activations at authorization time |
| `notification_preferences` | category, channel, enabled | N:1 `profiles` |
| `agreement_acceptances` | agreement_code, accepted_at, document_hash | N:1 `users`; append-only, compliance record |

### `broker` — brokerage connections
| Table | Key fields | Relationships |
|---|---|---|
| `brokers` | code, adapter_version, supported_asset_classes | reference catalog |
| `broker_accounts` | external_account_id, authorization_status, sync_status | N:1 `users`/`brokers`; parent of positions/orders/cash ledger |
| `broker_credentials` | access_token_encrypted, encryption_key_id | 1:1 `broker_accounts`; no role has broad SELECT |
| `broker_sync_log` | outcome, latency_ms, error_code | N:1 `broker_accounts`; partitioned monthly |

### `market` — instruments & calendars
| Table | Key fields | Relationships |
|---|---|---|
| `exchanges` | code, timezone | parent of instruments, calendars |
| `instruments` | symbol, asset_class, is_tradable | N:1 `exchanges`; hottest read table in the schema |
| `market_calendars` | session_date, session_type, market_open/close | N:1 `exchanges` |
| `price_bars` | bar_time, interval, OHLCV | N:1 `instruments`; largest table by row count, partitioned daily |

### `strategy` — marketplace catalog
| Table | Key fields | Relationships |
|---|---|---|
| `categories` | code, name | N:M via `strategy_category_map` |
| `strategies` | slug, owner_type, lifecycle_stage, risk_rating, complexity_rating | parent of versions/reviews |
| `strategy_versions` | version_label, plugin_artifact_ref, lifecycle_stage | N:1 `strategies`; immutable once published |
| `strategy_category_map` | (junction) | N:M strategies↔categories |
| `strategy_parameters` | param_key, data_type, min/max | N:1 `strategy_versions` |
| `strategy_verifications` | verification_type, outcome | N:1 `strategy_versions` |
| `strategy_reviews` | rating, comment | N:1 `strategies`/`users` |

### `deployment` — per-user activation
| Table | Key fields | Relationships |
|---|---|---|
| `strategy_activations` | status, allocated_capital, environment (live/paper/backtest) | N:1 users/strategy_versions/broker_accounts; the row Trading Engine reads to know what to execute |
| `activation_parameters` | param_key, param_value | N:1 `strategy_activations`; validated against `strategy.strategy_parameters` |
| `activation_risk_limits` | max_position/exposure/daily_loss_pct | 1:1 `strategy_activations`; **copied snapshot**, not live-joined, so global risk changes never silently alter live automation |

### `trading` — orders & execution truth
| Table | Key fields | Relationships |
|---|---|---|
| `orders` | idempotency_key (UNIQUE), side, order_type, status, quantity | N:1 activation/user/broker_account/instrument; partitioned monthly |
| `order_state_transitions` | from_status, to_status, actor | N:1 `orders`; append-only |
| `executions` | broker_execution_ref (UNIQUE), quantity, price, fees | N:1 `orders`; feeds portfolio atomically |
| `risk_evaluations` | decision, rules_evaluated (JSONB) | N:1 `orders`; the "why was this rejected" record |

### `portfolio` — financial state of record
| Table | Key fields | Relationships |
|---|---|---|
| `positions` | quantity, avg_cost_basis | N:1 broker_account/instrument/activation; current state only, deleted+archived to history on close |
| `position_history` | (closed positions) | archival counterpart of `positions` |
| `cash_ledger` | entry_type, amount (signed) | N:1 `broker_accounts`; append-only, balance is `SUM()`, never a mutable column |
| `portfolio_snapshots` | cash_balance, market_value, total_equity | N:1 `broker_accounts`; nightly denormalized rollup for dashboards |
| `realized_pnl_events` | realized_pnl | N:1 position_history/activation; strategy-level P&L attribution |

### `simulation` — backtesting & paper trading
> Paper trading reuses `trading`/`portfolio` via the `environment` column — no
> separate schema. Backtesting is its own lightweight schema below.
> **Note:** backtesting has DB design but no signed-off functional requirements —
> see inconsistency noted in the original read-through. Confirm scope before
> building this; it's Phase 2 by default (§7).

| Table | Key fields | Relationships |
|---|---|---|
| `backtest_runs` | status, total_return_pct, max_drawdown_pct, sharpe_ratio | N:1 `strategy_versions` |
| `backtest_trades` | side, quantity, price, simulated_at | N:1 `backtest_runs`; only financial-shaped data eligible for hard deletion |

### `risk` — configurable rules
| Table | Key fields | Relationships |
|---|---|---|
| `risk_rules` | code, rule_definition (JSONB), severity | N:M via assignments; never hardcoded |
| `risk_rule_assignments` | scope_type (global/category/strategy/activation) | N:1 `risk_rules` |

### `notification`
| Table | Key fields | Relationships |
|---|---|---|
| `templates` | category, channel, locale | parent of notifications |
| `notifications` | category, channel, status | N:1 `users`/`templates`; partitioned monthly |

### `audit` — immutable trail
| Table | Key fields | Relationships |
|---|---|---|
| `audit_log` | entity_type, entity_id, action, actor_type, correlation_id | polymorphic, no physical FK by design; **no UPDATE/DELETE grant exists for any role** |
| `admin_action_log` | admin_user_id, action_code, is_super_admin_action | N:1 `admin_users` |

### `ops` — internal operations
| Table | Key fields | Relationships |
|---|---|---|
| `incidents` | severity, status (Detected→...→Archived) | parent of alerts |
| `alerts` | source, severity, acknowledged_at | N:1 `incidents` (nullable) |
| `feature_flags` | key, is_enabled, rollout_pct | N:1 `admin_users` |
| `broker_health_metrics` | (operational telemetry) | — |

### `platform`
| Table | Key fields | Relationships |
|---|---|---|
| `schema_migrations` | version history | — |

---

## 6. API Surface Summary

No literal endpoint paths exist in any source document — only service
responsibilities. This list is **service-level contracts**; draft literal
`/v1/...` routes (REST, chi) or `.proto` service definitions (gRPC, internal
Trading Engine) against it during Phase 0 scaffolding. Customer Portal and
Admin & Ops Platform expose REST/JSON; Trading Engine internals use gRPC.

**Customer Portal** (REST via chi)
- `SVC-CP-01` Identity & Onboarding — account creation, email verify, MFA enroll, agreements.
- `SVC-CP-02` Profile — personal/investment/risk/broker-linkage profile data.
- `SVC-CP-03` Dashboard Aggregation (BFF) — composes portfolio/automation/notification read model.
- `SVC-CP-04` Portfolio Read — holdings/positions/performance, sourced from TE events only.
- `SVC-CP-05` Strategy Marketplace — catalog, search/filter, docs, lifecycle/verification display.
- `SVC-CP-06` Strategy Configuration — captures/validates activation params, hands off to TE.
- `SVC-CP-07` Custom Strategy Builder — authoring surface (v1+, not MVP).
- `SVC-CP-08` Paper Trading — requests/displays simulated executions via TE paper mode.
- `SVC-CP-09` Manual Order — submits manual orders into the same OMS as automated orders.
- `SVC-CP-10` Notification Preference — per-category channel config.
- `SVC-CP-11` Reporting & Analytics — performance/risk/allocation/benchmark views.

**Trading Engine** (gRPC internal, never publicly reachable)
- `SVC-TE-01` Market Data — normalizes prices/candles/sessions behind a provider interface.
- `SVC-TE-02` Strategy Manager — loads config, tracks lifecycle stage.
- `SVC-TE-03` Strategy Execution Engine — compile-time strategy registry, continuous evaluation.
- `SVC-TE-04` Risk Engine — mandatory gate on every candidate order.
- `SVC-TE-05` Order Management (OMS) — creation/validation/state/reconciliation authority.
- `SVC-TE-06` Broker Adapter Layer — one adapter per broker (Alpaca first), consistent internal contract.
- `SVC-TE-07` Portfolio Engine — authoritative per-customer financial state.
- `SVC-TE-08` Trade Reconciliation — cross-checks OMS/Portfolio vs. broker-of-record.
- `SVC-TE-09` Execution Scheduler — market/exchange-calendar-aware timing.
- `SVC-TE-10` Execution Logger — structured telemetry, the explainability source.
- `SVC-TE-11` Notification Dispatcher — publishes to configured channels via NATS.
- `SVC-TE-12` Analytics Pipeline — feeds Portal reporting + Admin BI.

**Admin & Ops Platform** (REST via chi, internal-only)
- `SVC-AO-01` Access & RBAC — least-privilege role enforcement.
- `SVC-AO-02` Operations Dashboard — composite real-time health view.
- `SVC-AO-03` Customer Management — read-mostly lookup, sensitive fields masked.
- `SVC-AO-04` Strategy Operations Console — lifecycle/deploy/rollback/verification gating.
- `SVC-AO-05` Trading Operations Console — live order-flow/latency/risk-decision visibility.
- `SVC-AO-06` Broker & Market Data Ops — per-integration metrics, auto-fallback.
- `SVC-AO-07` Security Operations Center — auth/abuse/credential-misuse monitoring.
- `SVC-AO-08` Incident & Alert Management — structured lifecycle, severity routing.
- `SVC-AO-09` Infrastructure Monitoring — compute/storage/network/cert metrics.
- `SVC-AO-10` Deployment & Feature Flag — release history, rollback, flags.
- `SVC-AO-11` Audit Center — immutable, queryable admin/security action record.
- `SVC-AO-12` Business Intelligence — AUM/adoption/retention executive metrics.
- `SVC-AO-13` Emergency Control — elevated pause/suspend/maintenance-mode controls.

**Shared Platform**
- `SVC-PLAT-01` API Gateway — TLS termination, rate limiting, routing (AWS ALB + API Gateway, or an in-cluster gateway once on EKS).
- `SVC-PLAT-02` Identity Provider — customer + separate internal-staff SSO realm.
- `SVC-PLAT-03` Event Bus — NATS JetStream, durable, per-key-ordered.
- `SVC-PLAT-04` Secrets Manager/KMS — AWS Secrets Manager + AWS KMS.
- `SVC-PLAT-05` Observability — logs, metrics, traces (OpenTelemetry Go SDK → your choice of backend at setup time).
- `SVC-PLAT-06` Feature Flags — runtime toggles (v1+, not MVP).

---

## 7. Phased Build Plan

Each phase should be shippable and independently testable before the next starts.
The full vision in `/docs` describes a Stage-4, institutional-scale ecosystem —
these phases deliberately scope Phase 0 down to something one team can actually
build and prove correct. **Phase 0 runs locally via Docker Compose** (Go
services + Postgres + Redis + NATS containers) — EKS/Linkerd/multi-AZ are Phase
1+ concerns, not required to start.

### Phase 0 — MVP: single-broker, single-strategy, paper-only automation loop
**Goal:** prove the full authorize → execute → reconcile → notify → audit loop
works correctly and safely, before adding breadth.
- Auth: email/password + TOTP MFA. No OAuth yet.
- One broker adapter: Alpaca, paper trading endpoint only.
- Market data: Alpaca Market Data API (same account, no separate provider).
- 2–3 seeded strategies via the compile-time Go strategy registry (proves the
  interface contract without a real marketplace).
- Full activation workflow: Choose → Configure → Review Risk → Confirm → Activate
  (paper environment only).
- Trading Engine core: Strategy Manager, Strategy Execution Engine, Risk Engine
  (a handful of hard rules: max allocation %, max position size, daily loss cap),
  OMS with idempotent order creation, Broker Adapter Layer, Portfolio Engine,
  Execution Logger.
- Customer Portal (Next.js): dashboard, portfolio view, in-app notification list.
- One notification channel (email or in-app) for Trade Executed / Order Rejected
  / Automation Stopped.
- Audit log wired for auth, activation, order lifecycle, admin logins.
- Admin surface: a minimal read-only internal tool is enough — no full Admin &
  Ops Platform yet.

**Acceptance test:** a seeded user signs up, connects a paper Alpaca account,
activates a seeded strategy, and the system produces at least one full cycle —
signal → risk approval → order → fill → portfolio update → notification → audit
entry — with accurate resulting portfolio state.

### Phase 1 — v1: marketplace, manual trading, admin visibility, reporting
- Strategy Marketplace: discovery/search/filter, verification badges, lifecycle
  visibility, several curated strategies.
- Manual trading (market/limit/stop) through the same OMS/broker path.
- Paper vs. live toggle and side-by-side comparison.
- Multi-channel notifications (email + browser + webhook).
- Reporting & analytics (performance, allocation, drawdown, win/loss rate).
- Admin & Ops Platform v1 (Vite SPA): RBAC (Customer Support, Trading Ops,
  Platform Admin roles), operations dashboard, masked customer lookup, strategy
  operations console, basic incident/alert flow, audit center UI.
- Second broker adapter — proves the abstraction actually generalizes.
- Trade reconciliation service; backup/point-in-time-recovery drill.
- Move deployment target from Docker Compose to Amazon EKS.

**Acceptance test:** a user browses ≥5 strategies, places a manual limit order,
and compares paper vs. live performance; an admin looks up that user (PII
masked), sees their strategy assignment and audit trail, and acknowledges a test
alert.

### Phase 2 — Stretch / Ecosystem
- Custom Strategy Builder (rule-based → visual → sandboxed dynamic execution,
  e.g. WASM via `wazero`, per the Go implementation note in §4).
- Backtesting engine — **only after functional requirements are actually written
  for it**.
- Full Security Operations Center, feature flags, Linkerd service mesh,
  blue/green deploys, multi-AZ/multi-region HA/DR.
- AI-assisted features (recommendations, anomaly detection) — always additive,
  never required for the platform to function (NFR-AI-001).
- Marketplace ecosystem: community strategies at scale — creator attribution
  on public user-authored strategies (blends, `custom_rule_v1`), ratings/
  reviews beyond the current like-count, and admin moderation/reporting for
  user-submitted public strategies. **Revenue share and white-label/developer
  platform are explicitly excluded from this bullet** (2026-08-21 product
  decision): revenue share doesn't start until the company reaches roughly a
  $1M valuation — strategy creators aren't paid before then, so no payout
  ledger or payment-gateway-for-payouts work happens now — and white-label
  has no defined scope yet (public API? full multi-tenant rebrand? unclear,
  revisit once there's a real signal for what a partner would need). Neither
  gets a spec or gets built until its trigger condition is actually met.
- Also build here (moved out of the old "Phase 1.5" framing below, since none
  of it needs real users to exist first): the real payment gateway + trial-cap
  enforcement (7-day window, strategy-count cap, trade-count cap — see Phase
  3's **Payment gateway**/**Access mechanic** bullets for the exact shape),
  the objection-handling FAQ, the landing page messaging-wedge copy, and the
  pricing design/gating logic (Founding Live tier). All of it is pure
  engineering/copywriting, testable against synthetic accounts.
- Regulatory/compliance tooling for specific confirmed jurisdictions; KYC vendor
  integration (Persona).

**Acceptance test:** each item above is built and tested against
synthetic/internal data before Phase 3 begins — no Phase 2 item is gated on
having real users first (per the 2026-08-21 product decision below).

### Phase 3 — Growth & Real-User Validation
**Goal:** go from zero real users to a validated base of paying customers, now
that every planned feature (Phase 0–2, the full Ecosystem stretch list
included) is already built and tested against synthetic data. This phase is
deliberately LAST rather than interleaved with the build phases, per an
explicit product decision (2026-08-21): finish building everything before
ever facing a real customer, so no build-phase acceptance test is left
waiting on real-world activity that hasn't happened yet. Adapted from an
external growth-strategy writeup (video-transcript synthesis, drafted
2026-08) to this codebase's actual state — the writeup's own Phase 0-3
numbering is folded into this one phase, and its waitlist/early-access
mechanic is replaced per an explicit product decision (2026-08-13) in favor
of open signup + a time-boxed paper trial.

The bullets below mix two kinds of work: pure engineering (payment gateway,
trial caps, FAQ copy, messaging copy, pricing design — call these out
explicitly as **already built in Phase 2**, don't rebuild them here) and
things that literally cannot happen before a real launch (reaching actual
people, actual referral usage, actual testimonials, actual revenue-share
payouts to actual creators, an actual white-label partner) — kept together
here because they're one continuous go-to-market motion, even though only
the second kind is what makes this phase have to run last.

- **ICP:** 22–35, salaried/self-employed, already trading manually on
  Zerodha/Groww/Upstox — lost money to panic-selling or is tired of
  unverified Telegram/Instagram "tip" channels; ₹5,000–₹50,000 in risk
  capital; curious about automation, doesn't code.
- **Access mechanic:** open registration, no waitlist gate — `EARLY_ACCESS_MODE`/
  `waitlist_signups` (see §6/`config.go`) are not part of this phase's plan.
  `Profile.Phone`/`Profile.Email` are already captured at signup and cover
  the same lead-capture need a waitlist would have served. Paper trading is
  the trial hook, but capped, not the full product given away for free — a
  7-day window, a reduced strategy count, and a capped number of trades
  (exact numbers TBD). Built in Phase 2 (see that phase's own bullet); this
  phase is where the gate starts actually applying to real signups.
- **Payment gateway:** real billing — built in Phase 2 (no Razorpay/Stripe/
  subscription code existed anywhere in the backend before then); this phase
  is where day-8 access starts actually being payment-gated for real users
  hitting the trial caps, rather than another open trial.
- **Messaging wedge:** the landing page's Trust section is currently
  feature-led; for cold-traffic-facing copy, lead with one sharp pain point
  ("stop panic-selling — let a rule decide, not your emotions") instead of
  the full feature list. Copy written in Phase 2; shipped live here.
- **Objection-handling FAQ:** static copy, not a call script — "Is this
  legal?" (answerable now with the real `SEBIRegistration` filing-record
  table + Cashfree KYC, stronger than "an admin attests it"), "Can I lose
  money?", "What happens if the engine goes down?". Written in Phase 2;
  shipped live here.
- **First 10–30 users:** personal network + existing trading communities
  (r/IndianStreetBets, r/DalalStreetTalks, Indian FinTwit, TradingView
  India, algo-trading Telegram groups, Quora investing) — framed as a
  feedback request, never a pitch. Walk each user through their first paper
  trade personally; this rides on top of the existing static first-trade
  guide (`welcome-guide.tsx`'s `FIRST_TRADE_STEPS`/`FIRST_TRADE_BRANCHES`),
  not a rebuilt interactive tour — an interactive spotlight tour was already
  built and explicitly reverted per prior feedback; don't redo it. Get
  explicit permission to quote anyone who reports a good experience.
- **Content:** short-form video, one concept per video, in the existing
  doodle-animation channel style — the six marketplace strategy families
  (`FAMILY_ORDER`/`FAMILY_BLURB` in `marketplace/index.tsx`) are a
  ready-made topic list. "Build in public" posts showing the engine's real
  internals — a rejected order with its reason attached, per-automation/
  per-strategy P&L, Stop & Sell All — differentiated because almost nobody
  in this space shows their engine's internals.
- **Referral:** once a real user base exists, invite-a-friend gives both
  sides priority/a benefit. No referral code exists yet.
- **Social proof:** once 5–10 genuine user quotes exist, add them to the
  landing page's Trust section (currently zero testimonials) as case
  studies, not just feature bullets.
- **Pricing:** the capped 7-day paper trial above IS the free tier — not an
  indefinite "paper is always free" tier the way the original writeup
  assumed. A discounted "Founding Live" tier capped to the first ~100–200
  users stays gated behind confirmed Motilal Oswal Algo-ID/empanelment
  status. Never AUM- or performance-based pricing — stays clear of SEBI's
  stance against implied-return promises. Gating logic built in Phase 2.
- **Revenue share / white-label:** deliberately NOT part of this phase either
  — see Phase 2's marketplace-ecosystem bullet. Revenue share has its own
  later trigger (~$1M valuation) that has nothing to do with having real
  users yet; white-label has no defined scope at all yet. Both get their own
  phase/spec later, whenever their actual trigger condition is met.

**Acceptance test:** a real payment gateway gates access once a user hits the
7-day/strategy-count/trade-count trial caps; 10+ real users have paper-traded
at least one strategy after direct outreach (not ads); at least one piece of
FlowTrade-specific short-form content is published; and the landing page's
Trust section carries at least one real user quote.

---

## 8. Explicit Non-Goals for MVP (Phase 0)

- **No real-money trading.** Paper/sandbox only until a live-trading go/no-go
  decision is made separately and explicitly.
- **No multi-broker abstraction proof** beyond the one Alpaca adapter built.
- **No custom strategy builder.** Strategies are seeded via the compile-time
  registry, not user-authored.
- **No AI features** of any kind.
- **No mobile app.**
- **No EKS, Linkerd, multi-AZ, or multi-region deployment.** Docker Compose,
  single environment, standard TLS is acceptable for now — track this as
  deliberate tech debt, not an oversight.
- **No KYC/identity-verification vendor integration.** Stub the field/status;
  don't wire Persona (or anything else) yet.
- **No monetization/billing.**
- **No feature-flag system.** Env vars / flat config are fine.
- **No dedicated SOC or incident-management tooling** beyond the audit log and
  basic alerting.
