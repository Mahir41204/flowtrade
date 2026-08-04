# CLAUDE.md

Guidance for Claude Code working in this repo. Read `SPEC.md` first every
session — it's the condensed, decision-bearing spec. `/docs` holds the original
four source documents (description, SRS, architecture, DB design) for reference
only; if `/docs` and `SPEC.md` disagree, **`SPEC.md` wins** — it reflects
decisions actually made.

**Repo state:** the app is built and runnable. `backend/` is a Go service
(~19k LOC) and `frontend/` is a TanStack Start app (~9k LOC), with a Docker
Compose stack in `docker-compose.yml`. This file previously said "nothing is
scaffolded yet", which stopped being true many passes ago.

## Stack (as actually built)

Go 1.25 · PostgreSQL 16 · **Gin** (REST) · **GORM** (`AutoMigrate`, no
separate migration tool) · **TanStack Start / React** (single customer +
admin app, deploys to Cloudflare Workers) · **Motilal Oswal** (the one real
broker adapter) · **Yahoo Finance** (market data, no API key).

`SPEC.md` §3 locks a *different* stack — chi, gRPC, pgx+sqlc, golang-migrate,
Redis, NATS JetStream, Next.js + separate Vite admin app, EKS, Alpaca. None of
that is in use. Treat the list above as what exists and `SPEC.md` §3 as an
aspiration that was not followed; don't "restore" the spec'd stack without
explicit direction, and don't assume a spec'd component (Redis, NATS, sqlc)
is available.

Two consequences worth knowing before changing anything:

- **There are no migration files.** Schema changes happen through
  `models.Migrate`'s `AutoMigrate`. AutoMigrate adds columns but never
  populates them, so any new column that needs a value for existing rows also
  needs a step in `internal/database/backfill.go`.
- **Rate limiting is shared, market-data quote/candle caches are still
  in-process.** Per-IP request throttling, MFA guess limiting, and the
  live-market-data provider's request budget all moved to a Postgres-backed
  shared counter (`internal/ratelimit`), so a second replica no longer
  doubles any of those. The quote/candle cache in `internal/livemarket`
  stays per-replica on purpose — see `Service`'s doc comment: correctness
  only depends on the *limiter* being shared, and backing the cache too
  would add a DB round-trip to the hottest read path in the app for no
  correctness benefit at this app's current scale.

## Current phase

We are in **Phase 0 (MVP)** per `SPEC.md` §7 — runs locally via Docker Compose,
no EKS/Linkerd/multi-AZ yet. Don't build Phase 1/Stretch features (marketplace
at scale, custom strategy builder, backtesting, SOC, feature flags,
multi-broker, AI features, mobile) unless explicitly asked, even if `/docs`
describes them — they're real but not now.

## Non-negotiable architectural rules

These hold at every phase, including MVP. Don't relax them for convenience:

- **Strategy plugin boundary.** Every strategy implements the shared `Strategy`
  Go interface and self-registers via a compile-time registry (`init()`) — see
  `SPEC.md` §4 for why we don't use Go's native `plugin` package. Never embed
  strategy logic directly in the execution engine's core loop.
- **Mandatory Risk Engine gate.** Every candidate order passes through the Risk
  Engine before it can reach a broker. No code path calls a broker adapter
  directly from strategy or portal code. Two entry points, and both are load-
  bearing: `risk.Validate` for engine-generated signals (which it also SIZES),
  and `risk.ValidateManual` for user-submitted orders (which checks the
  quantity the user chose without resizing it). If you add a third way for an
  order to come into existence, it needs one of these in front of it.
- **Real prices only.** Nothing may be filled, sized, or booked against
  `marketdata.PriceAtAny` — that's a seeded random walk kept for cold-boot
  charts. `engine.tradeablePrice` and `handlers.executionPrice` are the guards;
  no real bar means no order.
- **Reference series are inputs, never holdings.** `marketdata.ReferenceSeries`
  (today the US indices `US500`/`USTECH`) is real collected data that exists
  only so a rule can read it — `engine.GlobalCueGap` needs to know what
  happened overnight. These keys are deliberately absent from `NSESymbols` and
  `AssetClasses` so `SymbolMap`/`IsAssetKey` miss them, and `engine.splitTargets`
  drops any target naming one. Don't "fix" that by adding one to the tradeable
  universe — they aren't instruments this platform can buy.
- **Whole shares.** NSE cash equity has no fractional quantity. Quantities are
  floored in the Risk Engine (`risk.RoundBuyQty` / `RoundSellQty`), never at
  the display layer.
- **Single Broker Adapter Layer.** All broker communication goes through one
  adapter interface. Adding a broker later must never require touching
  strategy/risk/OMS code.
- **Idempotent order creation.** Every order-creation path uses the
  `idempotency_key` column with `INSERT ... ON CONFLICT DO NOTHING` via
  `sqlc`/`pgx`. A duplicate order is a critical bug; a delayed order is
  acceptable.
- **Append-only financial and audit records.** Never `UPDATE` or `DELETE` a
  historical fact (orders, executions, cash ledger entries, audit log).
  Corrections are new, linked rows.
- **Portfolio state is broker-derived, never assumed.** For live mode,
  positions/cash come from the broker every tick and are never simulated
  locally. The paper/live-sim ledger is separate and owned entirely by
  `internal/ledger` — every write goes through one row-locked transaction, so
  the engine tick and a manual order can't race each other into a lost update.
- **Simulated inputs can't allocate money.** A strategy whose inputs are
  generated (`models.DataQualitySimulatedFundamentals` — Magic Formula and
  Piotroski, which rank real securities on invented financials) is refused in
  any mode but paper.
- **Three-application boundary.** Customer Portal never executes trades or
  talks to a broker directly. Trading Engine never gets a public-facing
  endpoint. Admin & Ops Platform never becomes reachable by customer auth.
- **Explainability.** Every rejected order, stopped automation, or triggered
  alert should have a queryable reason attached (`risk_evaluations`,
  `order_state_transitions`, `audit_log`) — don't build a path that fails
  silently.

## Naming & schema conventions

- Schemas/tables: `snake_case`, singular schema name, plural table name
  (`trading.orders`).
- Primary keys: `UUID`, `DEFAULT gen_random_uuid()`, surrogate — never expose
  sequential integer IDs.
- Money and quantities: `NUMERIC(p,s)`, explicit scale — never `FLOAT`/`DOUBLE`.
- Timestamps: `TIMESTAMPTZ`, stored UTC; convert to user timezone at the
  presentation layer only.
- Enums: `CHECK` constraints on a `TEXT` column, not native Postgres `ENUM`
  types (keeps migrations online-safe). Canonical enum values are listed in
  `SPEC.md` §2 (lifecycle stages, order status) — use those exact strings.
- Mutable tables involved in concurrent writes: include `version INTEGER` for
  optimistic locking.
- Immutable/append-only tables (audit, executions, order_state_transitions,
  cash_ledger): no `updated_at`, no `UPDATE`/`DELETE` grants for any
  application role.
- One authoritative owner per fact. If a service needs another service's data,
  it reads a published NATS event/projection — never another service's tables
  directly.

## Go conventions

- Package layout mirrors DB bounded contexts (see repo structure below) — one
  `internal/<context>` package per schema (`identity`, `customer`, `broker`,
  `market`, `strategy`, `deployment`, `trading`, `portfolio`, `simulation`,
  `risk`, `notification`, `audit`, `ops`).
- Errors: use wrapped/sentinel errors (`fmt.Errorf("...: %w", err)`) internally;
  map to the shared JSON error envelope (`SPEC.md` §3) only at the HTTP/gRPC
  boundary. Never leak a raw Go error string to a client response.
- Config: typed struct populated from env vars (`envconfig` or `viper`); `.env`
  for local dev only, never committed.
- All `sqlc` queries live next to their `.sql` source in the owning package;
  regenerate with `sqlc generate` after any query or schema change (see
  Commands below).
- gRPC service definitions (`.proto`) live in `/proto`, one file per `SVC-TE-*`
  service; regenerate stubs with `buf generate` (or `protoc`) after changes.

## Repo structure (target layout)

```
/cmd/<service-name>/main.go   — one entrypoint per deployable service
/internal/<context>/          — business logic, one package per bounded context
/internal/platform/           — shared cross-cutting (NATS client, secrets, observability)
/db/migrations/                — golang-migrate SQL migrations
/db/queries/                    — sqlc source .sql files
/proto/                          — protobuf definitions for internal gRPC contracts
/web/portal/                      — Next.js Customer Portal frontend
/web/admin/                        — Vite Admin & Ops Platform frontend
/deploy/compose/                     — Phase 0 Docker Compose stack
/deploy/eks/                           — Phase 1+ Kubernetes manifests/Helm
```

## Commands

_Fill in exact flags once the repo is scaffolded — these are the expected shape
given the locked stack._

```bash
# Dev server (Phase 0 — Docker Compose stack: Postgres, Redis, NATS, services)
docker compose -f deploy/compose/docker-compose.yml up

# Run a single Go service locally
go run ./cmd/<service-name>

# Run tests
go test ./...

# Lint / format
golangci-lint run
gofmt -l .

# Build
go build ./...

# DB migrations
migrate -path db/migrations -database "$DATABASE_URL" up

# Regenerate sqlc queries
sqlc generate

# Regenerate gRPC stubs
buf generate
```

## Working style

- Prefer the smallest change that satisfies the current `SPEC.md` phase.
- When a source doc (`/docs`) and `SPEC.md` conflict, follow `SPEC.md` and
  mention the conflict rather than silently reconciling it.
- When asked for something in Phase 1/Stretch scope, confirm before building —
  don't assume "the docs eventually want this" means "build it now."
