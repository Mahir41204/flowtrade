# RuleForge

An algorithmic trading platform: a React/TanStack Start frontend and a Go
risk-and-execution engine backend.

- **Frontend** (`frontend/`) -- TanStack Start (React), deploys to
  Cloudflare Workers.
- **Backend** (`backend/`) -- Go (Gin + GORM + Postgres), a single
  containerized service, deployable to Render, AWS, Fly.io, or similar.

See [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) for the full layout and
the reasoning behind it (including why this is a modular monolith rather
than literal microservices, and how live market data is deliberately kept
separate from the paper-trading engine's synthetic price feed). See
[`docs/SECURITY.md`](docs/SECURITY.md) for every security issue found and
fixed across this repo's restructuring passes.

## Status

This repo has been through three restructuring passes. The first: removed
all Lovable.dev-specific tooling from the frontend, merged the
previously-separate backend codebase into this repo, fixed the security
issues listed in `docs/SECURITY.md`, added CORS/rate-limiting/security
headers/token-type separation to the backend, added a test suite for both
frontend and backend, added Docker + docker-compose + CI, and wrote this
README.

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
quotes/candles (via Twelve Data, optional -- `TWELVE_DATA_API_KEY`) power a
new Watchlist page and dashboard widget, kept deliberately separate from
the paper-trading engine's synthetic price feed (see
`docs/ARCHITECTURE.md`'s "Live market data & watchlist" section for why).
Works with zero setup either way -- no key means the watchlist runs on the
same synthetic engine as everything else, honestly labeled as such.

## Prerequisites

- Node.js 22+ and npm 10+
- Go 1.25+ (`gin` v1.12.0, a direct dependency, requires it)
- Docker + Docker Compose (for local Postgres, and for building the
  backend's container image)

## Quickstart (local development)

```bash
# 1. Clone and install frontend deps (npm workspace -- run from repo root)
git clone <this-repo-url> ruleforge && cd ruleforge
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
go run ./cmd/api
```

## Running tests

```bash
# Frontend (Vitest + React Testing Library)
npm run test --workspace frontend

# Backend -- pure unit tests, no database needed
cd backend
go test ./test/unit/...

# Backend -- full suite including integration tests (needs Postgres)
docker compose up -d postgres
createdb -h localhost -U ruleforge ruleforge_test   # one-time, if it doesn't exist
export TEST_DATABASE_URL="postgres://ruleforge:ruleforge_dev_only@localhost:5432/ruleforge_test?sslmode=disable"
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

# Backend -- container image
docker build -t ruleforge-backend:latest ./backend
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

### Backend -> Render / AWS / Fly / etc.

The Dockerfile in `backend/` is what any of these will build. Whichever
host you use, set at minimum:

| Variable                | Notes                                                             |
| ------------------------ | ------------------------------------------------------------------ |
| `ENVIRONMENT`            | `production` -- this makes missing secrets a hard failure, not a silent insecure default |
| `DATABASE_URL`           | Your production Postgres connection string                         |
| `JWT_SECRET`             | 32+ random characters, e.g. `openssl rand -base64 48`               |
| `CORS_ALLOWED_ORIGINS`   | Your deployed frontend's origin, e.g. `https://ruleforge.pages.dev` |
| `PORT`                   | Usually set automatically by the platform                          |
| `TWELVE_DATA_API_KEY`    | Optional -- real watchlist/chart prices instead of synthetic. Free tier at [twelvedata.com/pricing](https://twelvedata.com/pricing) |

The app will refuse to start in production (`ENVIRONMENT=production`) if
`JWT_SECRET` or `DATABASE_URL` is missing or the secret is too short --
this is deliberate, see `docs/SECURITY.md` item #3.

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
