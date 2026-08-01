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
Metrics (Prometheus text format, needs `METRICS_TOKEN` set locally):
`curl -H "Authorization: Bearer $METRICS_TOKEN" http://localhost:3000/metrics`.

### Production

**Current status: all three tiers are live** (re-verified 2026-07-31, HTTP
200 from each):

| Tier | URL | Host |
|---|---|---|
| Frontend | https://flowtrade.wystone.tech | Cloudflare Worker + Custom Domain |
| Backend | https://api.flowtrade.wystone.tech | Render (`flowtrade-backend`) |
| Backend (direct) | https://flowtrade-backend.onrender.com | Render, bypasses the CNAME |

**How each redeploys:**

- **Backend** — Render service `flowtrade-backend`
  (`srv-d9l49hdg1s2s7382uhng`) builds `backend/Dockerfile` from the
  `main` branch of https://github.com/Mahir41204/flowtrade with
  `autoDeploy: yes`. **Any push to `main` redeploys it**; there is no
  separate command to run. `render.yaml` at the repo root describes the
  same service as a Blueprint, kept in sync for disaster recovery — it is
  not what's driving the live deploy.
- **Frontend** — not automatic, and there is no `deploy` npm script. From
  `frontend/`:
  ```
  VITE_API_BASE_URL=https://api.flowtrade.wystone.tech npm run build
  npx wrangler deploy
  ```
  `VITE_API_BASE_URL` is a Vite variable, so it is baked in at BUILD time
  — setting it on the Worker afterwards does nothing. `wrangler deploy`
  reads `frontend/wrangler.jsonc`, which Nitro's cloudflare-module preset
  merges with the build output; the `flowtrade.wystone.tech` Custom Domain
  is declared there, so Cloudflare re-provisions DNS/TLS on each deploy.

Free-tier caveat that still applies: Render's free web services spin down
after ~15 min idle and cold-start (~30-60s) on the next request, so the
background schedulers (8s engine tick, reconciliation, reports) pause
during idle stretches rather than running continuously. That matters most
for the session-timed strategies, which need to be evaluated inside
specific minutes of the NSE session — see the note in
`internal/engine/session_strategies.go`. A paid instance is the fix.

**Cloudflare Containers** (`cloudflare/backend/`) remains in the repo as a
fully built, `wrangler deploy --dry-run`-verified alternative backend
path, abandoned once the account turned out to be on the Free plan
(Containers needs Workers Paid). Not deleted, not active. See the git
history around 2026-07-29 if reviving it.

**Database**: both paths point at the same Supabase Postgres project via
the **Supavisor pooler** (`aws-1-ap-northeast-2.pooler.supabase.com:5432`),
not the direct `db.<ref>.supabase.co` host — that one is IPv6-only and
won't resolve from most IPv4-only environments (confirmed against this
session's own sandboxed environment). Migrations + all 25 strategies
already ran successfully against it.

**Motilal Oswal — live, via a dedicated static-IP relay.** Real production
`MOTILAL_APP_KEY`/`MOTILAL_APP_SECRET`/`MOTILAL_ENVIRONMENT=production`,
`MO_CLIENT_DEVICE_ID` (freshly generated — arbitrary stable identifier,
not tied to real hardware), and `MO_CLIENT_IP=3.111.160.237` are all set
on the Render service. Since Render's free/default tier has no static
outbound IP of its own, MO API traffic specifically (not the rest of the
app) is routed through **`infra/mo-proxy/`** — a ~150-line scoped HTTP
CONNECT proxy running as a systemd service on a dedicated AWS Lightsail
"Nano" instance (`ruleforge-mo-api`, `ap-south-1`/Mumbai) that already
existed with a static IP attached (created 2026-07-23, predates this
deploy effort). The proxy only relays to MO's two documented API hosts
(`openapi.motilaloswal.com`/`openapi.motilaloswaluat.com`) and requires a
shared-secret `Proxy-Authorization` header — verified directly (allowed
host tunnels through, disallowed host gets 403, bad auth gets 407) before
wiring it in. `MOTILAL_PROXY_URL` (backend env var) points the Go
client's HTTP transport at it; see `motilaloswal.Config.ProxyURL`'s doc
comment and `infra/mo-proxy/README.md` for the full deploy/redeploy
steps and firewall setup. `STATIC_IP_CONFIRMED=true` now, accurately.

- **Email — configured, via Brevo's HTTPS API (not raw SMTP).** Account is
  the owner's own Brevo account ("CliniQFlow"). Raw SMTP
  (`smtp-relay.brevo.com:587`) was tried first and hangs indefinitely from
  Render's network — confirmed directly (Postgres on 5432 works fine from
  the same service, so it's specifically the SMTP port, not all non-443
  outbound traffic). Rather than debug which side is blocking it
  (Render's egress policy vs. Brevo's own anti-abuse filtering — root
  cause not confirmed either way), `BREVO_API_KEY` makes
  `alerts.SendEmail`/`SendEmailWithAttachment` post to
  `api.brevo.com/v3/smtp/email` over HTTPS instead, which works
  immediately (same port everything else the app does already uses).
  Takes priority over `SMTP_*` when both are set. `SMTP_FROM` is still
  used as the sender address (`pmahir2004@gmail.com`, confirmed an active
  verified sender via `GET https://api.brevo.com/v3/senders` — Brevo
  rejects sends from an unverified From address). The `SMTP_*` values
  remain set as a documented fallback/reference, not because they're
  actively used. `SMTP_USERNAME` is Brevo's separate SMTP login
  (`aae13e001@smtp-brevo.com` — NOT the account email; fetched via
  `GET https://api.brevo.com/v3/account`, `relay.data.userName`) in case
  unverified From address, so don't change this without checking that
  list first. Verification/password-reset emails now actually deliver.

**Early access gate**: `EARLY_ACCESS_MODE=true` + `EARLY_ACCESS_OWNER_EMAIL`
restrict `Register`/`Login` to that one email plus any account already
holding the `admin` role — everyone else gets a friendly "still in
development, we'd love to have you as an early customer" response (no real
account, no session) and their email lands in the `waitlist_signups` table
(`Source` is `"register"` or `"login"`, `AttemptCount`/`LastAttemptAt` track
repeats via upsert rather than growing unbounded). It's a plain Postgres
table (`waitlist_signups`, see `models.WaitlistSignup`) in the app's own
database — query it directly with `psql`; there's no admin UI for it yet.
Turn the gate off by setting `EARLY_ACCESS_MODE=false` in the Render
dashboard's env vars for `flowtrade-backend` and redeploying (or letting
auto-deploy pick it up); nothing about it is one-way. See
`internal/config/config.go`'s `EarlyAccessMode` doc comment and
`handlers.AuthHandler`'s `earlyAccessAllowed`/`recordWaitlistSignup`.

Redeploying after a code change:
```bash
# Frontend
cd frontend && VITE_API_BASE_URL=https://api.flowtrade.wystone.tech npm run build && npx wrangler deploy

# Backend -- Render: push to the connected branch, Render auto-deploys.
# Backend -- Cloudflare (if that path gets revived instead):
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
- `GET /metrics` — Prometheus text-exposition format, gated on a static
  bearer token (`METRICS_TOKEN` env var; send
  `Authorization: Bearer <token>`) rather than this app's session JWTs,
  since a scrape config can't run an interactive login. A missing/wrong
  token gets a plain 404, not 401/403. Exposes: process uptime, heap
  allocation, goroutine count, DB pool open/idle connections, pending
  order count, orders rejected in the last 24h, and whether the NSE
  session is currently open — order volume and DB pool occupancy are
  exactly why this isn't left open. See `handlers.Metrics`'s doc comment
  and `internal/config/config.go`'s doc comment on `MetricsToken`.
- `GET /api/admin/system-stats` (admin JWT + MFA required) — the same
  data as `/metrics`, as JSON, for the admin System tab in the UI.

## Backups & recovery

**Where production data actually lives:** a Supabase-hosted Postgres
instance (see `DATABASE_URL` in Render's env vars — `aws-1-ap-northeast-2.pooler.supabase.com`,
Supavisor session-mode pooler), not a self-hosted or Render-managed
database. This matters because Supabase's own continuous point-in-time
recovery is a **paid add-on** (Pro/Team plans, priced per retention window
— $100/mo for 7 days as of 2026), not something every Supabase project gets
for free. **Check your project's actual plan and whether PITR is enabled
under Database → Backups in the Supabase dashboard** — this runbook can't
see your billing tier and won't assume it for you. Without the add-on,
Supabase still takes automatic daily backups (retention depends on plan),
which is a real but coarser safety net than true PITR (up to ~24h of
possible data loss vs. the add-on's much tighter window).

Independent of whatever Supabase-side capability you have, this repo owns
its own **manual, owner-controlled backup/restore path** so recovery
doesn't depend entirely on trusting a third party's feature — that's what
`scripts/backup-db.sh` / `scripts/restore-db.sh` are for:

```bash
# Backup (schema-scoped to "public" -- see the script's own header for why):
DATABASE_URL="$PRODUCTION_DATABASE_URL" ./scripts/backup-db.sh ./backups

# Restore into a fresh/target database:
./scripts/restore-db.sh ./backups/flowtrade-backup-20260801T000000Z.dump "$TARGET_DATABASE_URL"
```

**Drill performed 2026-08-01** (the exercise Phase 1's "backup/PITR drill"
item calls for, per `SPEC.md` §7 — not just this doc existing, an actual
run): dumped production's `public` schema (27 tables, 110 MB total database
size, dump completed in 36s producing a 22.5 MB file), restored it into an
isolated local scratch database (never production, never the shared local
dev `flowtrade`/`flowtrade_test` databases), and verified every one of the
27 tables' row counts matched the pre-dump baseline exactly — including
`market_bars` at 349,940 rows, the largest table. Spot-checked actual row
content too (the owner account's email + verification status), not just
counts, and it matched byte-for-byte. Restore completed in ~4 seconds
against the local dev database. Scratch database and dump file were both
deleted immediately after verification — the dump contains real user PII
and encrypted broker credentials, so it's not a file to leave lying around
once its one job (proving the mechanism works) is done.

**What this drill proves:** the backup file is genuinely restorable and
complete, and restore is fast enough (~4s locally, this size) that recovery
time isn't a practical concern at current data volume. **What it doesn't
replace:** continuous point-in-time recovery for the seconds-to-minutes
between a manual backup and an incident — that's what Supabase's paid PITR
add-on is for, if the recovery-point objective needs to be tighter than
"however often someone runs `backup-db.sh`." Recommendation: enable
Supabase PITR if the account's actual trading activity makes a day of
potential loss unacceptable; keep `backup-db.sh`/`restore-db.sh` regardless,
since they're the only part of this recovery story this app doesn't have to
trust a vendor for.

Given the append-only design of `orders`, `trades`, `strategy_decisions`,
and `audit_logs` (see `CLAUDE.md`) — this codebase has no literal
`cash_ledger` table; the paper/live-sim cash movement these append-only
tables record is owned by `internal/ledger` and applied to
`portfolios.cash` — a restore should never need to reconcile conflicting
edits to those tables, only replay what happened after the backup point —
the reconciliation sweep below will surface any resulting drift against the
broker automatically.

## Incident checklist

### Stop trading for one user

The **per-user kill switch** (`RiskSetting.KillSwitch`, toggled via the
user's own Risk Settings page or `POST /api/risk`) blocks every new order
— manual and automated — for that account only. `risk.CheckKillSwitch` is
the gate; it's checked on both the engine-generated and manual order
paths. It does **not** touch anything already resting or already filled;
see the flatten entry below for that.

### Emergency: close a user's real positions (flatten-all)

`handlers.FlattenHandler.FlattenAll` — described in its own doc comment as
"the single most consequential endpoint in this codebase" — cancels every
resting real-broker order and closes every open real-broker position for
one user, across every connected broker. It does **not** touch paper or
live-sim books, and it does **not** pause the user's automations: a live
automation can re-enter on its very next tick, so halt it first (or
immediately after) if that's not what you want.

Reachable from the admin UI as of the Customers tab: **Admin → Customers
→ search by email → select the user → "Emergency: flatten all real
positions"**, type the exact phrase `FLATTEN ALL POSITIONS`, confirm. Before
that tab existed this was curl-only:

```bash
curl -X POST https://api.flowtrade.example/api/admin/users/<userId>/flatten \
  -H "Authorization: Bearer <admin JWT>" \
  -H "Content-Type: application/json" \
  -d '{"confirm": "FLATTEN ALL POSITIONS"}'
```

Every cancel and close goes through the same broker adapter and Risk Engine
(`risk.ValidateManual`) any other manual order does — including the kill
switch, which blocks a flatten's closing sells exactly like it would any
other sell if the target user's own kill switch is armed. Best-effort per
connection and per order: one broker call failing doesn't abort the run, and
the response plus the audit entry (`audit.ActionAdminFlattenAll`) both carry
a full per-connection breakdown of what closed and what didn't.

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
SEBI status change, min-capital override, portfolio deposit) writes an
`audit_logs` row via `internal/audit`. Every rejected order and risk-blocked
action has a queryable reason in `risk_events` (the risk engine's own
approve/reject decisions, with the full stage-by-stage evaluation in its
`payload` column) and `strategy_decisions` (the trade journal — one row per
candidate signal a strategy produced, filled or not) — see `CLAUDE.md`'s
Explainability rule. There is no code path that fails silently by design;
if one is found, it's a bug.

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
