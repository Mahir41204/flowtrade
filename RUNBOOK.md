# FlowTrade Runbook

Operational reference for running, monitoring, and recovering the FlowTrade
stack. See [`README.md`](README.md) for architecture/setup and
[`docs/SECURITY.md`](docs/SECURITY.md) for the security posture. This
document assumes the Phase 0 deployment shape from `CLAUDE.md`: a single
backend instance, one Postgres database, Docker Compose locally.

## Start / stop

### Local (Docker Compose — everything)

```bash
docker compose up -d
docker compose logs -f backend   # tail backend logs
docker compose down              # stop everything, keep the data volume
```

### Local (host processes — for active development)

```bash
# 1. Postgres only, in Docker (maps host :5433 -> container :5432)
docker compose up -d postgres

# 2. Backend
cd backend
DATABASE_URL="postgres://flowtrade:flowtrade_dev_only@localhost:5433/flowtrade?sslmode=disable" go run ./cmd/api

# 3. Frontend
cd frontend
npm run dev
```

Backend health check: `curl http://localhost:3000/health` → `{"status":"ok"}`.
Metrics (Prometheus text format): `curl http://localhost:3000/metrics`.

### Production

**Current status:** frontend is live at https://flowtrade.wystone.tech
(Cloudflare Worker + Custom Domain). Backend is built and configured but
**not yet deployed** — Cloudflare Containers (what it deploys as) requires
the Workers Paid plan, and this account is still on Free. Until that's
upgraded, `https://api.flowtrade.wystone.tech` (already reserved in
`cloudflare/backend/wrangler.jsonc`'s routes) won't resolve, and the live
site's login/trading features won't work — the marketing/legal pages will,
since those are fully static.

To finish the backend deploy once the account is on Workers Paid
(https://dash.cloudflare.com/?to=/:account/workers/plans, ~$5/mo covers a
`lite` container instance running continuously — see the cost breakdown
in this session's own reasoning, no other config changes needed):

```bash
cd cloudflare/backend
npx wrangler deploy
```

Secrets (`DATABASE_URL`, `JWT_SECRET`, `CREDENTIAL_ENCRYPTION_KEY`) are
already set on the `flowtrade-backend` Worker via `wrangler secret bulk`.
A local copy of record lives at `backend/.env.production` (gitignored —
never commit it). It points at a Supabase Postgres project via the
**Supavisor pooler** (`aws-1-ap-northeast-2.pooler.supabase.com:5432`),
not the direct `db.<ref>.supabase.co` host — that one is IPv6-only and
won't resolve from most IPv4-only environments, Cloudflare included.

Deliberately **not** configured yet, so a fresh deploy can't place a real
broker order or send real email until someone decides to turn those on:
- `MOTILAL_APP_KEY`/`MOTILAL_APP_SECRET`/`MOTILAL_ENVIRONMENT`/
  `MO_CLIENT_IP`/`MO_CLIENT_DEVICE_ID` — real Motilal Oswal credentials
  already exist in the *local dev* `backend/.env` (with
  `MOTILAL_ENVIRONMENT=production`, i.e. real money). Don't copy those
  into the production secrets without deciding that on purpose — every
  visitor who connects a broker and enables live trading on the public
  site would be placing real orders through them.
- `SMTP_*` — unset means verification/password-reset emails silently
  no-op, and unlike dev there's no `dev_link` fallback in production (see
  `auth.go`'s `devLinkForResponse`). New user registration is blocked at
  the verify-email step until this is set and the Worker is redeployed
  (`wrangler secret put SMTP_HOST`, etc., then `wrangler deploy` again).

**Early access gate**: `EARLY_ACCESS_MODE=true` + `EARLY_ACCESS_OWNER_EMAIL`
restrict `Register`/`Login` to that one email plus any account already
holding the `admin` role — everyone else gets a friendly "still in
development, we'd love to have you as an early customer" response (no real
account, no session) and their email lands in the `waitlist_signups` table
(`Source` is `"register"` or `"login"`, `AttemptCount`/`LastAttemptAt` track
repeats via upsert rather than growing unbounded). Query the waitlist
directly against Supabase — there's no admin UI for it yet. Turn the gate
off by unsetting `EARLY_ACCESS_MODE` (or setting it to `false`) and
redeploying; nothing about it is one-way. See
`internal/config/config.go`'s `EarlyAccessMode` doc comment and
`handlers.AuthHandler`'s `earlyAccessAllowed`/`recordWaitlistSignup`.

Redeploying after a code change:
```bash
# Frontend
cd frontend && VITE_API_BASE_URL=https://api.flowtrade.wystone.tech npm run build && npx wrangler deploy

# Backend (once Workers Paid is active)
cd cloudflare/backend && npx wrangler deploy
```

---

For any other Go-binary/container host (Render, Fly, AWS, bare
`docker run`, etc.) instead of Cloudflare Containers: it's a single Go
binary/container (`backend/Dockerfile`) — start it, point it at a
reachable Postgres via `DATABASE_URL`, and it migrates its own schema on
boot (`models.Migrate`, then `database.Backfill()` for any new columns
that need populating on existing rows). There is no separate migration
step to run by hand.

Graceful shutdown: the process traps `SIGTERM`/`SIGINT`, stops accepting
new HTTP connections, waits up to 30s for in-flight requests to finish,
then stops the background runtimes (simulation engine, live engine,
reconciliation scheduler, report scheduler) in that order. A `docker stop`
or a rolling deploy that sends `SIGTERM` and waits is safe; a hard kill
(`SIGKILL`, OOM) is not — it can interrupt a live engine tick mid-order.

## Required environment variables

See `backend/.env.example` for the full annotated list. The ones that
change behavior materially:

| Variable | Effect if missing/wrong |
|---|---|
| `DATABASE_URL` | Won't start. |
| `JWT_SECRET` | Dev: insecure default with a loud warning. **Production: refuses to start** if unset or under 32 chars. |
| `CORS_ALLOWED_ORIGINS` | Frontend requests get blocked by CORS; auth cookies won't be accepted cross-origin. |
| `PUBLIC_APP_URL` | Verification/password-reset emails link to the wrong host. |
| `CREDENTIAL_ENCRYPTION_KEY` | No one can enroll MFA or store broker credentials (`crypto.ErrKeyNotConfigured`); rest of the app is unaffected. |
| `MOTILAL_APP_KEY` / `MOTILAL_APP_SECRET` | Motilal Oswal connect flow fails; every other broker stays a labeled "not yet available" stub either way. |
| `MO_CLIENT_IP` / `MO_CLIENT_DEVICE_ID` | Dev/UAT: falls back to a placeholder. **Production with `MOTILAL_ENVIRONMENT=production`: refuses to start** rather than send a fake identity to a real-money broker call. |
| `SMTP_HOST` (+ `SMTP_*`) | Verification/reset/report emails silently no-op; in the response body a `dev_link` is returned instead so local dev still works. In-app notifications and webhook alerts are unaffected. |
| `STATIC_IP_CONFIRMED` | Record-keeping only — doesn't gate anything, it's an operator's note that a prerequisite was checked. |

## Log locations

- **Local host process**: stdout/stderr of the `go run` / built binary —
  structured JSON via `zap` (`zap.NewProduction()` in production mode,
  human-readable in dev). Redirect to a file yourself if running detached
  (see the dev-server note in this repo's Claude memory, or just use
  `docker compose logs`).
- **Docker Compose**: `docker compose logs -f backend` (or `postgres`).
- **Frontend**: Cloudflare Workers logs (`npx wrangler tail`) once
  deployed; `npm run dev`'s own terminal output locally.

## Health and metrics endpoints

- `GET /health` — liveness check, no auth, no DB query. Use for a load
  balancer / container orchestrator's health probe.
- `GET /metrics` — Prometheus text-exposition format, no auth (see
  `handlers.Metrics`'s doc comment). Exposes: process uptime, heap
  allocation, goroutine count, DB pool open/idle connections, pending
  order count, orders rejected in the last 24h, and whether the NSE
  session is currently open. **Restrict network access to this path**
  (reverse-proxy allowlist or firewall rule limiting it to your scrape
  network) in any deployment reachable from outside a trusted network —
  it reveals order volume and DB pool occupancy, which nothing else
  unauthenticated does.
- `GET /api/admin/system-stats` (admin JWT + MFA required) — the same
  data as `/metrics`, as JSON, for the admin System tab in the UI.

## Backups

```bash
# Local (Docker Compose):
docker compose exec postgres pg_dump -U flowtrade flowtrade > backup-$(date +%Y%m%d).sql

# Restore into a fresh database:
docker compose exec -T postgres psql -U flowtrade -d flowtrade < backup-20260101.sql
```

For a managed Postgres provider (RDS, Render, Supabase, etc.), use the
provider's own automated backup/point-in-time-recovery feature instead of
`pg_dump` on a schedule — it's the more reliable path in production. Given
the append-only design of `orders`, `trades`, `cash_ledger`, and
`audit_log` (see `CLAUDE.md`), a restore should never need to reconcile
conflicting edits to those tables, only replay what happened after the
backup point — the reconciliation sweep below will surface any resulting
drift against the broker automatically.

## Incident checklist

### Stop trading for one user

The **per-user kill switch** (`RiskSetting.KillSwitch`, toggled via the
user's own Risk Settings page or `POST /api/risk`) blocks every new order
— manual and automated — for that account only. `risk.CheckKillSwitch` is
the gate; it's checked on both the engine-generated and manual order
paths.

### Stop trading for everyone (platform-wide)

`POST /api/admin/halt-automations` (admin only) pauses every currently
`running` automation across every user and records `HaltedByAdminAt` on
each one it touched, plus an audit log entry
(`audit.ActionAdminHaltAutomations`). This does **not** touch automations
a user had already paused themselves.

To resume only what the halt paused (never an automation the user paused
on their own): `POST /api/admin/resume-automations`. See
`TestResumeAutomationsOnlyTouchesWhatItHalted` in
`backend/test/integration/admin_test.go` for the exact guarantee this
makes.

### Reconciliation drift (local state disagrees with the broker)

The background reconciliation sweep (`internal/reconcile`, started in
`cmd/api/main.go` alongside the engines) periodically cross-checks local
order/position records against Motilal Oswal for every connected user and
writes a reversal or adjustment row on drift — it never silently overwrites
history (append-only, per `CLAUDE.md`). To trigger a check on demand for
one connection instead of waiting for the next sweep:
`POST /api/brokers/:id/reconcile`. Review past runs:
`GET /api/brokers/:id/reconciliation`.

### Suspicious admin action / "who did that"

Every admin-sensitive action (halt-all, resume-all, KYC approve/reject,
SEBI status change, min-capital override) writes an `audit_log` row via
`internal/audit`. Every rejected order and risk-blocked action has a
queryable reason in `risk_evaluations` / `order_state_transitions` — see
`CLAUDE.md`'s Explainability rule. There is no code path that fails
silently by design; if one is found, it's a bug.

### Broker/market-data outage

- Yahoo Finance (market data) has no documented rate limit or SLA; the app
  self-imposes a rate limit (`livemarket.WithRateLimit`) and caches
  aggressively (stored `market_bars`, 20s quote / 45s candle caches) so a
  brief Yahoo outage degrades to stale-but-present data, not a hard
  failure, for most reads.
- Motilal Oswal outage: the live engine (`internal/engine/live.go`) will
  fail individual order attempts; it does not fabricate fills. Paper and
  live_sim automations are unaffected (they never call a real broker).

## CI

`.github/workflows/ci.yml` runs on every push to `main` and every PR:
backend `gofmt`/`go vet`/`go build`/`go test ./...` against a Postgres
service container, and frontend `tsc --noEmit`/unit tests/build. There is
no separate deploy step in CI — deployment is manual (see README.md's
Deployment section) until there's a second environment worth automating
promotion to.
