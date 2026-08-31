# FlowTrade

An algorithmic trading platform: a React/TanStack Start frontend and a Go
risk-and-execution engine backend.

- **Frontend** (`frontend/`) -- TanStack Start (React), deploys to
  Cloudflare Workers.
- **Backend** (`backend/`) -- Go (Gin + GORM + Postgres), a single
  containerized service. Runs in production as a Docker container on an
  Oracle Cloud VM (see [`infra/oracle-vm/README.md`](infra/oracle-vm/README.md));
  portable to any container host.

See [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) for the full layout and
the reasoning behind it (including why this is a modular monolith rather
than literal microservices, and how live market data is deliberately kept
separate from the paper-trading engine's synthetic price feed). See
[`docs/SECURITY.md`](docs/SECURITY.md) for the current security posture --
auth/session model, encryption at rest, rate limiting, audit logging, and
the known limitations that come with Phase 0's single-instance deployment.

## Status

This repo has been through three restructuring passes. The first: removed
all Lovable.dev-specific tooling from the frontend, merged the
previously-separate backend codebase into this repo, fixed a real set of
security issues (see `docs/SECURITY.md` for the resulting posture), added
CORS/rate-limiting/security headers/token-type separation to the backend,
added a test suite for both frontend and backend, added Docker +
docker-compose + CI, and wrote this README.

The second pass **removed Supabase entirely.** The frontend now talks only
to the Go backend; the trading simulation runs autonomously server-side
(`backend/internal/engine/`, ticking every 8 seconds regardless of whether
a browser is open) instead of in client-side JavaScript. See
`docs/ARCHITECTURE.md`'s "Data layer" section for exactly what changed and
why. The Go backend was originally provided as a partial slice ("2 of many
engines") -- what's here is wired up and tested, but backend features
outside what the frontend needs (the full `internal/risk` pipeline, for
instance) go deeper than this pass touched; see `backend/test/README.md`
for the honest coverage breakdown.

The third pass added **real-time market data and a watchlist.** Real NSE
quotes/candles power a new Watchlist page and dashboard widget, kept
deliberately separate from the paper-trading engine's synthetic price feed
at the time (see `docs/ARCHITECTURE.md`'s "Live market data & watchlist"
section for why).

The fourth pass replaced Twelve Data with **Yahoo Finance** as the live
market data source (`internal/livemarket/yahoo.go`) -- Twelve Data's free
tier excludes NSE entirely, so it could only ever serve synthetic prices
here. No API key required; `TWELVE_DATA_API_KEY` is now unused. It also
added Motilal Oswal as a **real broker integration** (`internal/broker/
motilaloswal`), with a portal-hosted login flow as the default (you log in
on MO's own page; this app never sees your password) and a password-based
flow as an opt-in fallback -- see `docs/motilal-oswal-openapi-reference.md`.

The fifth pass connected the previous two: the **synthetic price feed
powering strategy decisions was retired.** A background collector
(`internal/marketfeed`) now keeps a `market_bars` table current against
Yahoo for the full NSE stock universe plus the five ETFs standing in for
broad asset classes (domestic/international equity, gold, cash, gilts --
see `internal/marketdata/assets.go`), and the Strategy + Risk Engines read
from it. A data-availability gate (`engine.checkDataGate`) skips a tick
entirely rather than let a broken feed be misread as "sell everything," and
every strategy evaluation -- filled, rejected, or a no-op -- is now
recorded to an append-only `strategy_decisions` journal table with the
price, bar history depth, and the strategy's own numeric inputs at decision
time. Positions and orders are still simulated in FlowTrade's own ledger;
this pass made the *inputs* to those decisions real, not the fills
themselves.

## Prerequisites

- Node.js 22+ and npm 10+
- Go 1.25+ (`gin` v1.12.0, a direct dependency, requires it)
- Docker + Docker Compose (for local Postgres, and for building the
  backend's container image)

## Quickstart (local development)

```bash
# 1. Clone and install frontend deps (npm workspace -- run from repo root)
git clone <this-repo-url> flowtrade && cd flowtrade
npm install

# 2. Copy env files (already pre-filled with working local-dev values --
#    see the comments inside each for what to change before deploying)
cp frontend/.env.example frontend/.env   # or use the committed frontend/.env as-is
cp backend/.env.example backend/.env     # or use the committed backend/.env as-is

# 3. Start Postgres (+ the backend, containerized) for local dev
docker compose up -d

# 4. Run the frontend dev server (separate terminal)
npm run dev --workspace frontend
# -> http://localhost:8080

# Backend API is now up at http://localhost:3000 (from docker compose).
# Health check:
curl http://localhost:3000/health
```

If you'd rather run the backend directly on your host instead of in
Docker (faster iteration, e.g. with a debugger attached):

```bash
docker compose up -d postgres   # just the database
cd backend
go mod download
# .env's DATABASE_URL points at the Docker-network hostname "postgres",
# which only resolves from inside another container -- override it to the
# host-mapped port when running the binary directly on your machine.
DATABASE_URL="postgres://flowtrade:flowtrade_dev_only@localhost:5433/flowtrade?sslmode=disable" \
  go run ./cmd/api
```

## Running tests

```bash
# Frontend (Vitest + React Testing Library)
npm run test --workspace frontend

# Backend -- pure unit tests, no database needed
cd backend
go test ./test/unit/...

# Backend -- full suite including integration tests (needs Postgres).
# Note the 5433 host port -- docker-compose.yml maps 5433->5432 so this
# doesn't collide with a Postgres you may already have running locally.
docker compose up -d postgres
createdb -h localhost -p 5433 -U flowtrade flowtrade_test   # one-time, if it doesn't exist
export TEST_DATABASE_URL="postgres://flowtrade:flowtrade_dev_only@localhost:5433/flowtrade_test?sslmode=disable"
go test ./...
```

See [`tests/README.md`](tests/README.md) and
[`backend/test/README.md`](backend/test/README.md) for what's covered, and
[`tests/backend/README.md`](tests/backend/README.md) for why Go's tests
live inside `backend/` rather than the top-level `tests/` folder.

## Building for production

```bash
# Frontend -- outputs a Cloudflare Workers build to frontend/.output/
npm run build --workspace frontend

# Backend -- container image (production tags this flowtrade-api:vN)
docker build -t flowtrade-api:latest ./backend
```

## Deploying

### Frontend -> Cloudflare

```bash
cd frontend
npm run build
npx wrangler deploy
```

(or connect this repo directly in the Cloudflare dashboard for git-based
deploys). Set `VITE_API_BASE_URL` (see `frontend/.env.example`) in the
Cloudflare project settings to your **production** backend URL, not the
local-dev one committed here.

### Backend -> Oracle Cloud VM (Docker)

Production runs the `backend/Dockerfile` image as a single container
(`flowtrade-prod`) on an OCI Always-Free VM, behind Caddy for TLS. Setup,
box details, and the redeploy procedure are in
[`infra/oracle-vm/README.md`](infra/oracle-vm/README.md); the operational
view is in [`RUNBOOK.md`](RUNBOOK.md). There is no auto-deploy and no CI
deploy step — a redeploy is a manual rebuild-on-the-box + container swap.

The image is a plain single Go binary, so any container host works the
same way (bare `docker run`, Fly, AWS, …). Whichever host you use, set at
minimum:

| Variable                | Notes                                                             |
| ------------------------ | ------------------------------------------------------------------ |
| `ENVIRONMENT`            | `production` -- this makes missing secrets a hard failure, not a silent insecure default |
| `DATABASE_URL`           | Your production Postgres connection string                         |
| `JWT_SECRET`             | 32+ random characters, e.g. `openssl rand -base64 48`               |
| `CORS_ALLOWED_ORIGINS`   | Your deployed frontend's origin, e.g. `https://flowtrade.pages.dev` |
| `PORT`                   | Usually set automatically by the platform                          |
| `MOTILAL_APP_KEY` / `MOTILAL_APP_SECRET` | Optional -- enables the Motilal Oswal broker integration. From your MO developer portal, not a per-user credential |
| `CREDENTIAL_ENCRYPTION_KEY` | Required before anyone can connect Motilal Oswal or enroll MFA (encrypts stored session/credential data). `openssl rand -base64 32` |
| `PUBLIC_APP_URL`         | The links inside verification/password-reset emails point here. Defaults to the first `CORS_ALLOWED_ORIGINS` entry if unset |
| `MO_CLIENT_IP` / `MO_CLIENT_DEVICE_ID` | Required (hard fail-fast) once `MOTILAL_ENVIRONMENT=production` -- refuses to send a real-money order with a placeholder identity |

See [`RUNBOOK.md`](RUNBOOK.md) for the complete environment variable
reference, including what happens when each optional one is left unset.

Live market data (watchlist, charts, and the strategy/risk engines) comes
from Yahoo Finance with no API key required -- `TWELVE_DATA_API_KEY` is a
leftover config field from before the Yahoo switch and is no longer read
anywhere.

The app will refuse to start in production (`ENVIRONMENT=production`) if
`JWT_SECRET` or `DATABASE_URL` is missing or the secret is too short --
this is deliberate, see `docs/SECURITY.md`'s "Production hardening" section.

## Environment files

Every `.env` in this repo is for **local development only** and is
gitignored (`.env.example` files are committed and document every
variable). The frontend and backend each have their own -- see
`frontend/.env.example` and `backend/.env.example`.

## Monorepo notes for future contributors

- **npm workspaces**: run `npm install` from the repo root, not inside
  `frontend/`. This is what makes `tests/frontend/` (outside the
  `frontend/` package) able to resolve `node_modules` at all -- see the
  comment in `frontend/vitest.config.ts` if you're curious why.
- **Go internal packages**: backend tests live inside `backend/test/`,
  not the top-level `tests/`, because Go's `internal/` visibility rule
  requires it -- see `tests/backend/README.md`.
- Adding a new package to either side: `npm install <pkg> --workspace
  frontend` for the frontend, or `cd backend && go get <pkg>` for the
  backend.

## Operations

See [`RUNBOOK.md`](RUNBOOK.md) for start/stop commands, required
environment variables, backup/restore, the health and `/metrics`
endpoints, and an incident checklist (kill switch, platform-wide halt,
reconciliation drift). CI (`.github/workflows/ci.yml`) runs backend
build/vet/test and frontend typecheck/test/build on every push and PR.
