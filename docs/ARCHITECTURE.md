# Architecture

This describes FlowTrade as it's actually built today, not the original
vision. `docs/original-architecture-vision.md` (formerly `architecture.md`)
is the pre-implementation design document from before any code existed;
`SPEC.md` is the condensed, decision-bearing spec; this file is the "how
it's actually put together" reference the README points at. Where any of
these disagree, follow `SPEC.md` and `CLAUDE.md` — both are explicit that
they win over `/docs`.

## Modular monolith, not microservices

`SPEC.md` §3 and the original vision doc both describe a multi-service
architecture: a separate Customer Portal, Trading Engine, and Admin & Ops
Platform, each independently deployable, talking over gRPC and an event bus
(NATS JetStream). None of that exists. What's built is one Go binary
(`backend/`, `cmd/api/main.go`) serving one REST API, backed by one Postgres
database, with a single React/TanStack Start frontend (`frontend/`) serving
both the customer-facing app and the admin console from the same deploy.

This wasn't a partial implementation of the multi-service design — it's a
different, deliberate choice for this phase. A few reasons it holds up:

- **Nothing here needs independent scaling yet.** The three "applications"
  in the spec exist to let a trading-engine surge (say, market open) scale
  without also scaling the customer portal. At Phase 0's traffic, one
  process handles all of it with room to spare, and splitting now would add
  operational surface (service discovery, inter-service auth, distributed
  tracing) with no corresponding benefit.
- **A monolith doesn't mean the boundaries are gone.** The rules in
  `CLAUDE.md` that would matter most in a microservices world are enforced
  the same way here: no code path calls a broker adapter without going
  through the Risk Engine first, no strategy embeds logic in the execution
  loop, the ledger is the only writer of cash/position state. These are
  package boundaries (`internal/risk`, `internal/broker`, `internal/ledger`,
  `internal/engine`) instead of network boundaries, but they're still real
  and still enforced by code review, not convention.
- **The three-application boundary is honored where it actually matters.**
  Customer-facing auth and admin auth are still separate concerns
  (`middleware.RequireRole("admin")` plus mandatory MFA gates the admin
  route group; nothing about a regular user's session lets them reach it).
  The gap from the spec is deployment topology, not the security boundary
  itself.
- **Splitting later is still possible**, because the boundaries are already
  package-shaped. `internal/engine` (the two runtimes described below)
  could become its own deployable with no code path calling a broker
  directly from outside `internal/broker`, `internal/risk`, or
  `internal/ledger` to unwind first.

## Data layer

Every piece of application state lives in Postgres, read and written by the
Go backend — there is no client-side data layer beyond React Query's own
request cache. This wasn't always true: an earlier pass had the paper-
trading simulation running as client-side JavaScript against Supabase,
which meant the "engine" only evaluated while a browser tab happened to be
open, and simulated fills existed only in that tab's own state.

That's gone. The simulation now runs autonomously server-side
(`internal/engine`, ticking every 8 seconds regardless of whether anyone is
looking at the app), Supabase has been removed entirely, and the frontend
talks to nothing but this Go API. `frontend/src/lib/engine/` — a client-side
reimplementation of risk and strategy logic left over from that era — was
dead code by the time of this pass (imported by nothing except its own
tests) and has been deleted rather than kept "for reference."

## Two execution runtimes, not one

`internal/engine` runs two independent tickers rather than one shared loop:

- **`SimulationRuntime`** (`engine.go`) ticks every 8 seconds and evaluates
  every `paper`/`live_sim` automation. No network calls, no broker — it's a
  tight in-process loop over stored market data, and its own tests run
  without a live database dependency beyond fixture setup.
- **`LiveRuntime`** (`live.go`) ticks every 60 seconds and evaluates only
  `mode = "live"` automations — the ones placing real broker orders. It's
  deliberately isolated from the fast loop: a slow or hung broker HTTP call
  must never delay every other user's paper/live-sim evaluation in the same
  tick. Both runtimes tick once immediately on `Start()` (not just on the
  first ticker fire) so a restart or cold wake doesn't leave automations
  unevaluated for a full interval.

Positions and cash for `live` mode are **never** stored locally — they're
read from the broker every tick (`LiveRuntime.liveState`). `paper` and
`live_sim` share a local ledger (`internal/ledger`) that owns every cash and
position write behind one row-locked transaction, specifically because two
independent code paths (the engine tick and a manual order) used to each
implement the same buy/sell arithmetic by hand and could race into a lost
update.

## Strategy plugin boundary

Every strategy — 25 seeded today, across momentum, trend, mean-reversion,
factor, allocation, and session-timed families — implements one
`StrategyFunc` signature and self-registers into `StrategyRegistry` via
`init()` (see `CLAUDE.md` for why Go's native `plugin` package was rejected:
toolchain-matching fragility, Linux-only, can't unload). The execution loop
in `engine.go`/`live.go` never branches on which strategy it's running;
adding one is a new file plus a registry entry, never an edit to the tick
loop itself.

## The Risk Engine gate

Two entry points, and CLAUDE.md's rule is absolute: no third way for an
order to exist.

- **`risk.Validate`** — for engine-generated signals. Sizes the position
  (Step 11 of the pipeline) in addition to gating it.
- **`risk.ValidateManual`** — for user-submitted orders. Gates the
  submitted quantity without resizing it; silently changing a user's
  quantity would place a different order than the one they asked for.

Both run the same staged pipeline (kill switch → suspension → circuit
breaker → exposure → correlation → volatility → risk budget → sizing →
post-sizing revalidation), with one documented asymmetry: a signal that
*reduces or closes* a position skips everything except the kill switch,
because these controls exist to stop risk from growing, not to trap someone
mid-exit.

## Broker Adapter Layer

One interface (`internal/broker.Broker`), one real implementation
(`internal/broker/motilaloswal`), and a labeled stub for every other broker
name the Connect flow accepts (`broker.RegisterStubs`) — a stub reports
`ErrNotImplemented` rather than silently doing nothing. Adding a second real
broker means implementing the interface, not touching strategy, risk, or
OMS code.

Motilal Oswal supports two connect flows: **hosted login** (default — the
user authenticates on MO's own page, this app never sees the password,
session expires daily at 6 AM IST) and **direct** (opt-in — password/DOB/TOTP
secret captured once, encrypted at rest, used for silent daily re-auth).

## Live market data & watchlist

Real NSE quotes and candles (`internal/livemarket`, Yahoo Finance, no API
key) power the Watchlist page and dashboard widgets, and are kept
**deliberately separate** from what feeds strategy/risk decisions. A
background collector (`internal/marketfeed`) persists OHLCV bars to
`market_bars`, polling only during the 09:15–15:30 IST session and sleeping
through to the next open — which is what makes "chart freezes at the
close, resumes at the next open" fall out for free rather than needing
special-cased logic.

`marketdata.PriceAtAny` — a seeded random-walk generator — still exists,
but only as a cold-boot fallback so a brand-new chart isn't blank before the
collector's first backfill completes. It is not reachable from any fill,
sizing, or booking path: `engine.tradeablePrice` and
`handlers.executionPrice` are the two guards that refuse to act on a
synthetic price, on both the automated and manual order paths. Recorded
P&L, and any slippage measured against it, would be meaningless against a
fabricated price — this boundary is what keeps that from happening even
once the market gate and data gate (below) have already passed.

## Data gate and market gate

Before any strategy is asked to generate a signal, two checks run once per
tick, not once per signal:

- **Market gate** (`risk.CheckMarketGate`) — is NSE actually open right now
  (session hours, weekday, published holiday calendar), and has a
  market-wide circuit breaker tripped (10/15/20% index move)?
- **Data gate** (`engine.checkDataGate`) — does at least half the tracked
  universe have enough real history to evaluate at all? This exists because
  "no data" and "no signal" look identical to a ranking strategy: with a
  broken feed, every symbol gets skipped and a momentum-style strategy would
  emit a zero target weight for its entire book — which the Risk Engine
  would happily approve, since selling to cash reduces exposure on every
  axis it checks. A data outage would otherwise read as "liquidate
  everything." The gate makes the safe response — do nothing — the only
  reachable one.

## Reference series vs. tradeable universe vs. asset-class proxies

Three distinct symbol categories, kept apart on purpose:

- **`marketdata.NSESymbols`** — individual stocks a strategy can actually
  buy.
- **`marketdata.AssetClasses`** — broad-allocation sleeves (domestic/
  international equity, gold, silver, cash, gilts) backed by real NSE-listed
  ETFs, for the two strategies (Dual Momentum GEM, Permanent Portfolio) that
  trade asset classes rather than single names.
- **`marketdata.ReferenceSeriesList`** — real, collected data (today: US
  large-cap and tech indices) that exists purely as a rule INPUT for one
  strategy (`GlobalCueGap`, reading the overnight global move) and is
  deliberately absent from the other two lists, so nothing in the order
  path can ever mistake "data I read" for "something I can hold."
  `engine.splitTargets` drops any strategy target naming one, centrally,
  rather than trusting every strategy to get this right independently.

## Idempotency

Every order-creation path — engine fills, live-runtime fills, manual
orders, resting-order fills, admin flatten-all — sets an
`idempotency_key` and inserts with `ON CONFLICT (idempotency_key) DO
NOTHING`. Where it matters most (a retried request that would otherwise
reach a real broker call twice — `handlers.placeViaBroker`,
`FlattenHandler.FlattenAll`), the idempotency key is also checked **before**
the broker call, not just relied on for the database insert afterward: the
`ON CONFLICT` clause alone only prevents a duplicate local row, it does
nothing to stop the broker call itself from running twice.

## What's genuinely still Phase 0-shaped

Per `CLAUDE.md`'s own framing: single backend instance in practice today
(Docker Compose locally, no EKS/service mesh), though rate limiting and MFA
guess limiting are already Postgres-backed and replica-safe
(`internal/ratelimit`) — only the live-market-data quote/candle cache stays
deliberately per-replica, since the request budget it draws against is what
actually needs to be shared, and is. No migration tool
(`models.Migrate`'s `AutoMigrate` plus `internal/database/backfill.go` for
anything AutoMigrate can't populate on its own). These are tracked as
deliberate tech debt for this phase, not oversights.
