# Backend tests

## Why these live in `backend/test/`, not the top-level `tests/` folder

Frontend tests live in the top-level `tests/frontend/`. Go tests for this
backend do not, for a language reason rather than a preference: Go's
`internal/` package visibility rule only allows code **inside this module's
own directory tree** to import `ruleforge/internal/...` packages. A test
file living in a sibling top-level folder (outside `backend/`) cannot
import them at all -- it's a compiler-enforced boundary, not a build
setting. So these tests live at `backend/test/`, clearly separated from
`internal/`, `cmd/`, and the handlers/middleware they exercise, which is
the closest thing to "a different test folder" Go allows for tests that
need access to unexported internals. `tests/backend/README.md` at the repo
root points here.

## Layout

```
backend/test/
  unit/          Pure logic, no database, no network. Always runs.
  integration/   Exercises real HTTP handlers against a real Postgres.
                 Skips automatically if TEST_DATABASE_URL isn't set.
  testutil/      Shared harness (DB connection + migration + truncation,
                 router construction, HTTP request helpers) used by
                 integration/.
```

## Running

```bash
# Unit tests only (no database required):
go test ./test/unit/...

# Everything, including integration tests, against the docker-compose Postgres:
docker compose up -d postgres
export TEST_DATABASE_URL="postgres://ruleforge:ruleforge_dev_only@localhost:5432/ruleforge_test?sslmode=disable"
createdb -h localhost -U ruleforge ruleforge_test 2>/dev/null || true
go test ./...

# With coverage:
go test ./... -coverprofile=coverage.out
go tool cover -html=coverage.out -o coverage.html
```

Use a **separate database** from the one the app itself runs against
(`ruleforge_test` above, not `ruleforge`) -- integration tests truncate
every table they touch between runs.

## What's covered, and how thoroughly

**Unit (`test/unit/`) -- no database, runs everywhere, always:**
- `jwt_test.go` -- token generation/validation, and specifically the
  access-vs-refresh distinction fixed in this restructure (a leaked refresh
  token can no longer be replayed as a bearer access token), rejection of
  `alg=none`, tampered signatures, and expired tokens.
- `password_test.go` -- bcrypt hashing/verification, salting.
- `risk_profiles_test.go` -- `DefaultRiskSetting` for all 10 named
  profiles (internal consistency, and that Aggressive is actually more
  aggressive than Conservative), `ApplyRiskConfigOverrides` (including that
  it cannot touch account-wide fields it has no field for).
- `risk_gates_test.go` -- the kill switch gate.
- `ratelimit_test.go` -- per-IP bucketing, window reset, independence
  between IPs.
- `livemarket_test.go` -- the live market data service's cache TTL
  (hit/expire), the token-bucket rate limiter (fallback to synthetic when
  exhausted), fallback on "not configured" and on unexpected provider
  errors, per-cache-key isolation for candles, and that concurrent callers
  share one cache entry (the whole point of a process-wide cache). Uses a
  fake `Provider` -- no real network access, no real Twelve Data key
  needed to run these.
- `cors_test.go` -- allow-list behavior, that a wildcard is never emitted,
  preflight handling.
- `jwtauth_test.go` -- `JWTAuth` and `RequireRole` middleware, including
  that a refresh token is rejected as a bearer token at the middleware
  layer too (defense in depth on top of the jwt_test.go check).
- `config_test.go` -- `LoadConfig`'s fail-fast behavior in production
  (missing/short `JWT_SECRET`, missing `DATABASE_URL`) via subprocess
  re-exec, since these paths call `os.Exit(1)` and can't be asserted on
  in-process. Also asserts development mode survives with defaults.

**Integration (`test/integration/`) -- real Postgres, real HTTP handlers:**
- `auth_test.go` -- register/login/refresh end to end, duplicate-email
  rejection, password-length rejection, and that login returns the
  *identical* error for "wrong password" and "email never registered" (so
  login can't be used to enumerate accounts).
- `risk_settings_test.go` -- the bounds-validation fix on `POST /api/risk`
  (out-of-range values rejected, all 10 real profile names accepted, an
  invalid profile name rejected, one user's update never affects another's
  settings).
- `idor_test.go` -- cross-user isolation on broker connections, positions,
  and user profiles.
- `watchlist_and_market_test.go` -- watchlist add/list/remove (including
  symbol normalization, duplicate/unknown-symbol rejection, and cross-user
  isolation) and the market quote/candles endpoints (unknown-symbol
  rejection, batch quotes with a mix of valid/invalid symbols, unsupported
  interval rejection). Runs with no `TWELVE_DATA_API_KEY` set, so every
  quote in these tests is asserted to come back `"source": "synthetic"` --
  this is what proves the no-API-key fallback path actually works end to
  end through the real HTTP handlers, not just in the service-level unit
  tests above.

### Known gaps (not yet covered)

The risk engine (`internal/risk/`) is larger than what's tested here.
`profiles.go` and the kill-switch gate in `gates.go` have direct unit
coverage; `pipeline.go` (end-to-end trade validation orchestration),
`sizing.go`, `exposure.go`, `drawdown.go`, `correlation.go`, `budget.go`,
and `volatility.go` do not yet. Several of those depend on
`internal/marketdata`'s synthetic price simulation, which would need
either dependency injection or a lot of fixture calibration to test
deterministically -- worth a follow-up pass rather than something to fake
coverage for here. Handlers not touched by `idor_test.go` (strategies,
automations, trades, orders, notifications, admin) haven't had their own
IDOR regression test written yet either, though the manual review in
`docs/SECURITY.md` covers what was checked by hand.

### A note on how these were validated

This backend targets Go 1.25 (see `go.mod`, required by the pinned `gin`
version). The sandbox these tests were authored in only had Go 1.22
available, and building a newer toolchain from source hit a bootstrap
version wall within the time available. Every test file here was checked
with `gofmt` (a real Go parser, not just a linter) so there are no syntax
errors, and every request/response shape, JSON field name, route, status
code, and struct field referenced was cross-checked line-by-line against
the actual handler/model source, not assumed -- but none of this has been
executed end-to-end. Run `go test ./...` locally before trusting it in CI.
