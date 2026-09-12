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

**Current status: both tiers live** (backend re-verified 2026-08-30, HTTP
200 with a `Via: 1.1 Caddy` header):

| Tier | URL | Host |
|---|---|---|
| Frontend | https://flowtrade.wystone.tech | Cloudflare Worker + Custom Domain |
| Backend | https://api.flowtrade.wystone.tech | Oracle Cloud VM (Caddy → `flowtrade-prod` Docker container) |

The backend moved off Render entirely on 2026-08-29. It now runs as a
Docker container on an OCI Always-Free VM — see
[`infra/oracle-vm/README.md`](infra/oracle-vm/README.md) for the full
setup, box details (Ampere A1, Ubuntu 26.04 aarch64, 4 OCPU / 24 GB,
`ap-mumbai-1`, reserved IP `92.4.82.160`), and redeploy steps.

**How each redeploys** — neither is automatic; there is no CI deploy step:

- **Backend** — SSH to the OCI VM, rebuild the image on the box from the
  target commit's `backend/` source, and swap the container. Full
  commands in [`infra/oracle-vm/README.md`](infra/oracle-vm/README.md)
  ("Redeploying after a code change"). In short:
  ```bash
  KEY=<path to the OCI ssh private key>; VER=vN
  git archive --format=tar.gz -o /tmp/backend-src.tar.gz HEAD:backend
  scp -i "$KEY" /tmp/backend-src.tar.gz ubuntu@92.4.82.160:/tmp/
  ssh -i "$KEY" ubuntu@92.4.82.160 'rm -rf ~/flowtrade-backend && mkdir -p ~/flowtrade-backend/backend && tar xzf /tmp/backend-src.tar.gz -C ~/flowtrade-backend/backend'
  ssh -i "$KEY" ubuntu@92.4.82.160 "cd ~/flowtrade-backend/backend && sudo docker build -t flowtrade-api:$VER ."
  ssh -i "$KEY" ubuntu@92.4.82.160 "sudo docker rm -f flowtrade-prod && sudo docker run -d --name flowtrade-prod --restart unless-stopped --env-file /opt/flowtrade/flowtrade-prod.env -p 127.0.0.1:3000:3000 flowtrade-api:$VER"
  curl -s https://api.flowtrade.wystone.tech/health
  ```
  The swap drops the API for a few seconds (single binary, no rolling
  deploy) — do it outside a live engine tick. Roll back by re-running the
  last step with a previous `flowtrade-api:vN` tag.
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

The OCI VM is always-on, so the background schedulers (8s engine tick,
reconciliation, reports, backtest sweeps) run continuously — the
Render-era idle-spindown that used to pause them, and the session-timed
strategies' sensitivity to it (see
`internal/engine/session_strategies.go`), no longer apply.

**Cloudflare Containers** (`cloudflare/backend/`) remains in the repo as a
fully built, `wrangler deploy --dry-run`-verified alternative backend
path, abandoned once the account turned out to be on the Free plan
(Containers needs Workers Paid). Not deleted, not active. See the git
history around 2026-07-29 if reviving it.

**Database**: the backend points at a Supabase Postgres project via the
**Supavisor pooler** (`aws-1-ap-northeast-2.pooler.supabase.com:5432`),
not the direct `db.<ref>.supabase.co` host — that one is IPv6-only and
won't resolve from most IPv4-only environments (confirmed against this
session's own sandboxed environment). Migrations + all 25 strategies
already ran successfully against it.

**Motilal Oswal — live, via a dedicated static-IP relay.** Real production
`MOTILAL_APP_KEY`/`MOTILAL_APP_SECRET`/`MOTILAL_ENVIRONMENT=production`,
`MO_CLIENT_DEVICE_ID` (freshly generated — arbitrary stable identifier,
not tied to real hardware), and `MO_CLIENT_IP=3.111.160.237` are all set
in the container env file on the OCI VM. MO has that Lightsail IP on file,
so MO API traffic specifically (not the rest of the app) is routed through
**`infra/mo-proxy/`** regardless of where the backend runs — a ~150-line scoped HTTP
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
  (`smtp-relay.brevo.com:587`) was tried first on the old Render host and
  hung indefinitely there (Postgres on 5432 worked fine from the same
  service, so it was specifically the SMTP port). Rather than debug which
  side was blocking it (host egress policy vs. Brevo's own anti-abuse
  filtering — root cause never confirmed), `BREVO_API_KEY` makes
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

  **"Password-reset emails aren't arriving" — how to diagnose.** The
  `sendAuthLink` path (verification + reset) is fire-and-forget and always
  answers the caller with a generic "check your email" so it can't be used
  to enumerate accounts — which also means a broken provider is invisible
  from the outside. To see what's actually happening:
  1. Admin panel → Alerts tab → **Send test email** (`POST
     /api/admin/email/test`, trading-ops scope). It sends one real email
     through the configured transport and shows the concrete result,
     including the raw Brevo error (`402` = daily quota, `401` = bad key,
     `"sender not valid"` = `SMTP_FROM` no longer a verified Brevo sender).
  2. A hard send failure also raises a critical **OpsAlert**
     (`source=email_delivery`) and logs `auth: failed to send email` in
     `docker logs flowtrade-prod`.
  3. If the test email reports `sent:true` but nothing arrives, it's
     deliverability, not the app: check spam, and note that a reset for the
     **owner's own address** is a From==To send (`pmahir2004@gmail.com` both
     ways) that Gmail routinely hides or drops — test with a different
     recipient to confirm the pipeline. `BREVO_API_URL` can point at Brevo's
     regional endpoint or a relay if ever needed.

**Early access gate**: `EARLY_ACCESS_MODE=true` + `EARLY_ACCESS_OWNER_EMAIL`
restrict `Register`/`Login` to that one email plus any account already
holding the `admin` role — everyone else gets a friendly "still in
development, we'd love to have you as an early customer" response (no real
account, no session) and their email lands in the `waitlist_signups` table
(`Source` is `"register"` or `"login"`, `AttemptCount`/`LastAttemptAt` track
repeats via upsert rather than growing unbounded). It's a plain Postgres
table (`waitlist_signups`, see `models.WaitlistSignup`) in the app's own
database — query it directly with `psql`; there's no admin UI for it yet.
It defaults to off (`config.go` sets `EARLY_ACCESS_MODE=false`), and the
container env file currently leaves it that way — registration is open. To
turn it back on, add `EARLY_ACCESS_MODE=true` to the env file on the OCI
VM and re-run the container swap (below); nothing about it is one-way. See
`internal/config/config.go`'s `EarlyAccessMode` doc comment and
`handlers.AuthHandler`'s `earlyAccessAllowed`/`recordWaitlistSignup`.

Redeploying after a code change:
```bash
# Frontend
cd frontend && VITE_API_BASE_URL=https://api.flowtrade.wystone.tech npm run build && npx wrangler deploy

# Backend -- SSH to the OCI VM, rebuild the image on the box, swap the
# container. Full steps: infra/oracle-vm/README.md ("Redeploying after a
# code change"), also summarised under "How each redeploys" above.
```

---

Portability: it's a single Go binary/container (`backend/Dockerfile`), so
any container host works the same way (the OCI VM runs it with bare
`sudo docker run`; Fly/AWS/etc. would be no different) — start it, point
it at a reachable Postgres via `DATABASE_URL`, and it migrates its own
schema on boot (`models.Migrate`, then `database.Backfill()` for any new
columns that need populating on existing rows). There is no separate
migration step to run by hand.

Graceful shutdown: the process traps `SIGTERM`/`SIGINT`, stops accepting
new HTTP connections, waits up to 30s for in-flight requests to finish,
then stops the background runtimes (simulation engine, live engine,
reconciliation scheduler, report scheduler) in that order. A `docker stop`
or a rolling deploy that sends `SIGTERM` and waits is safe; a hard kill
(`SIGKILL`, OOM) is not — it can interrupt a live engine tick mid-order.

### Splitting API and worker roles (optional)

**Not in use today** — the single `flowtrade-prod` container runs
everything (HTTP server + every engine/scheduler) in one process, exactly
as it always has. `ROLE` (default `monolith`) exists so that can change
later without a rewrite, if HTTP traffic and background-job load ever need
to scale independently:

| `ROLE` | Runs |
|---|---|
| `monolith` (default) | HTTP server + every engine/scheduler — today's behavior. |
| `api` | HTTP server only. No engine ticks, no reconciliation/report/backtest/surveillance sweeps, no market-bar collector. |
| `worker` | Every engine/scheduler, no HTTP server. |

To split: run a second container from the same image with `ROLE=worker`
and no published port, and set `ROLE=api` on the existing `flowtrade-prod`
container — both pointed at the same `DATABASE_URL`. Scale each
independently from there (a second host, once one VM isn't enough).

**Before running more than one `worker` replica**, note that only the two
engine ticks (simulation/live) hold a `singleton.TryAcquire` advisory
lock (see `internal/singleton`) — the reconciliation/report/backtest/
surveillance schedulers and the rate-limit-bucket cleanup do not. A single
`worker` replica is safe today; a second one would double-fire those four
sweeps until they're given the same lock treatment. `api` scales to any
number of replicas without this caveat — nothing it runs assumes a single
writer beyond what's already true of the monolith today (the in-memory
token-revocation cache is already per-replica by design, see
`middleware.StartCleanup`'s doc comment).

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
| `ROLE` | Defaults to `monolith` (everything, in one process). `api`/`worker` split the process — see "Splitting API and worker roles" above. An invalid value refuses to start. |

## Log locations

- **Local host process**: stdout/stderr of the `go run` / built binary —
  structured JSON via `zap` (`zap.NewProduction()` in production mode,
  human-readable in dev). Redirect to a file yourself if running detached
  (see the dev-server note in this repo's Claude memory, or just use
  `docker compose logs`).
- **Docker Compose**: `docker compose logs -f backend` (or `postgres`).
- **Production backend (OCI VM)**: `ssh ubuntu@92.4.82.160 'sudo docker
  logs -f flowtrade-prod'` — same structured zap JSON. Caddy's own log:
  `sudo journalctl -u caddy -f`.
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
instance (see `DATABASE_URL` in the container env file on the OCI VM —
`aws-1-ap-northeast-2.pooler.supabase.com`, Supavisor session-mode
pooler), not a database on the app's own VM. This matters because
Supabase's own continuous point-in-time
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

### Suspected data breach

Not a drill checklist to memorize the exact order of — the point is what to
touch and what to check, before anyone decides on notification obligations
(that's a legal question, not an engineering one; get counsel involved
early, not after the technical response).

**What's actually sensitive here**, so triage can scope the exposure
honestly rather than assuming either "nothing to worry about" or "everything
leaked":

- Passwords: bcrypt-hashed (`auth.HashPassword`), never stored or logged in
  plain text anywhere in this codebase.
- Broker credentials (password, DOB, TOTP secret for direct-login
  connections): AES-256-encrypted at rest (`internal/crypto`,
  `CREDENTIAL_ENCRYPTION_KEY`) — a database-only leak does **not** expose
  these in plain text; a leak of the encryption key itself (env var,
  secrets manager, a process memory dump) is the scenario that does.
- PAN and date of birth (`models.Profile`): stored for KYC, masked in every
  admin-facing view (see the admin-privacy memory/`internal/kyc` — full
  values are never returned through the API to anyone but the profile's own
  owner).
- Session tokens (JWT access/refresh): short-lived (15 min access, 7 day
  refresh) and revocable — see "Suspicious admin action" above and
  `auth.Claims.TokenVersion`. A leaked token is bounded by TTL and can be
  killed instantly with `POST /api/auth/logout` (bumps `TokenVersion`,
  invalidating every outstanding token for that user).
- Email/phone/full name: not encrypted at rest (ordinary PII, not a secret).

**First few minutes:**

1. Identify the actual exposure before acting: a leaked `DATABASE_URL` is a
   different (and much larger) event than a leaked `CREDENTIAL_ENCRYPTION_KEY`,
   which is different again from a compromised admin account. Check
   `audit_logs` for anomalous admin activity and `risk_events`/
   `strategy_decisions` for anomalous trading activity in the affected
   window — both are append-only and can't have been altered to hide
   themselves.
2. Rotate whatever was actually exposed: `JWT_SECRET` (invalidates every
   session platform-wide the instant it changes — plan for that user
   impact, don't do it reflexively), `CREDENTIAL_ENCRYPTION_KEY` (existing
   encrypted broker credentials become unreadable with a new key — every
   affected user needs to reconnect their broker; there is no
   re-encryption migration for this today), `DATABASE_URL`/the Postgres
   password itself, or any individual admin account's password + forced
   MFA re-enrollment, depending on what triggered this.
3. If a broker-side credential may be compromised (not just this app's
   encrypted copy of it, but reason to think the underlying broker
   password/TOTP itself is exposed): tell the affected user directly to
   change it at their broker. This app has no ability to do that on their
   behalf.
4. Once the exposure is bounded, decide on user/regulator notification with
   counsel — this depends on what data category was exposed and to whom,
   which is exactly what step 1 exists to establish first.

**Third parties that may need their own notification**, depending on what
was exposed: Supabase (database host), Oracle Cloud (app host), AWS
Lightsail (the `mo-proxy` relay host), Persona/Cashfree (if
identity-verification data specifically was exposed), Razorpay (if
billing/payment data specifically was exposed). None of these hold this
app's own encryption keys or JWT secret — those live only in this app's own
environment variables.

## CI

`.github/workflows/ci.yml` runs on every push to `main` and every PR:
backend `gofmt`/`go vet`/`go build`/`go test ./...` against a Postgres
service container, and frontend `tsc --noEmit`/unit tests/build. There is
no separate deploy step in CI — deployment is manual (see README.md's
Deployment section) until there's a second environment worth automating
promotion to.

### Running the backend integration suite locally

`backend/test/integration` (143 tests) and a handful of `backend/test/unit`
tests need a real Postgres reachable via `TEST_DATABASE_URL` — every one of
them calls `t.Skip()` immediately without it (see
`backend/internal/testdb/db.go`), so `go test ./...` passes locally even
when this suite never actually ran. CI always sets `TEST_DATABASE_URL`
against its own service container; get the same coverage locally with:

```bash
eval "$(./scripts/test-db.sh)"   # starts/reuses a disposable postgres:17-alpine container, prints the export
cd backend && go test ./...
```

`./scripts/test-db.sh down` stops and removes the container. It's a
separate container from Docker Compose's own `postgres` dev-database
service on purpose — running the test suite should never touch a
developer's own local dev data.

### Running the end-to-end suite locally

`tests/e2e/golden-path.spec.ts` (Playwright) drives a real Chromium browser
through register → verify email (via the dev-only verify link, same escape
hatch the frontend UI itself renders when no real inbox is configured) →
log in → verify phone → deposit paper cash → deploy a real seeded
marketplace strategy → confirm it shows up running in Automations. It stops
there rather than waiting for an actual filled position -- see the spec's
own comment for why (real prices only, no way to force a signal
deterministically against whatever market data happens to be seeded).

Needs the same Postgres Docker Compose already starts, on the same port
`playwright.config.ts` hardcodes (5433) -- its `webServer` entries start the
backend and frontend dev servers themselves, so nothing else needs to be
running first:

```bash
docker compose up -d postgres
cd frontend && npx playwright install --with-deps chromium   # first run only
npm run test:e2e
```

CI runs this in its own `e2e` job (separate Postgres service, separate from
the `backend`/`frontend` jobs) on every push/PR; a failure uploads
`playwright-report/` as a build artifact.

### Smoke-testing a deploy

`/health` only proves the process came up — it has no database check at
all. `./scripts/smoke-test.sh [base-url]` adds one more check that
actually exercises the database and auth handler chain (a
deliberately-wrong login attempt, expecting 401 — or 429 if the script
has run against the same URL recently). Run it by hand after a deploy:

```bash
./scripts/smoke-test.sh https://api.flowtrade.wystone.tech
```
