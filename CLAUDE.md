# CLAUDE.md

Guidance for Claude Code working in this repo. Read `SPEC.md` first every
session — it's the condensed, decision-bearing spec. `/docs` holds the original
four source documents (description, SRS, architecture, DB design) for reference
only; if `/docs` and `SPEC.md` disagree, **`SPEC.md` wins** — it reflects
decisions actually made.

**Repo state:** nothing is scaffolded yet. The tree currently contains only
`SPEC.md`, `/docs`, and this file — no `go.mod`, Docker Compose stack,
migrations, `.proto` files, or frontend projects exist. The "Repo structure"
and "Commands" sections below describe the target shape from the locked stack,
not something runnable today. When asked to start building, scaffold from
Phase 0 of `SPEC.md` §7 rather than assuming any of it is already in place.

## Stack (locked — see SPEC.md §3 for the full table and rationale)

Go 1.22+ · PostgreSQL 16+ · `chi` (REST) · gRPC (internal Trading Engine) ·
`pgx` + `sqlc` (no ORM) · `golang-migrate` · Redis · NATS JetStream (event bus)
· Next.js (Customer Portal) · React/Vite (Admin & Ops Platform) · AWS
(EKS/Secrets Manager/KMS, Phase 1+) · Alpaca Markets (first broker + market
data). Don't relitigate these without explicit direction.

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
  directly from strategy or portal code.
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
- **Portfolio state is broker-derived, never assumed.** Positions/cash update
  only from confirmed broker responses.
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
