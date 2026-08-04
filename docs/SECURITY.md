# Security

The security posture of FlowTrade as it's actually built, grounded in the
code — not a checklist written before implementation. Where a control has a
known limitation, that's stated directly rather than implied away.

## Authentication & sessions

- **Password hashing**: bcrypt, cost 12 (`internal/auth/password.go`).
  `SPEC.md` §3 locks argon2id; this codebase uses bcrypt instead and always
  has — a stack deviation, not a regression, but worth naming since it's an
  explicit spec conflict CLAUDE.md's own rule says to surface rather than
  silently carry.
- **Split-token session model**: a 15-minute access JWT lives only in an
  in-memory JS variable on the frontend (`frontend/src/lib/api/http.ts`) —
  never localStorage, never a cookie script can read — so it disappears on
  every page reload by design. A 7-day refresh token lives in an httpOnly
  cookie (`SameSite=None; Secure` in production, scoped to `/api/auth` only)
  that JavaScript cannot read, write, or exfiltrate via XSS.
- **Revocation**: `models.User.TokenVersion` is a per-user counter embedded
  in every issued JWT. "Sign out everywhere" bumps it, invalidating every
  access and refresh token already in circulation — the tokens themselves
  are stateless and can't otherwise be recalled before their own expiry.
  Checked on every authenticated request via a 30-second TTL cache
  (`middleware/revocation.go`) rather than a query per request; a
  logged-out user's tokens stop working within at most 30 seconds on this
  instance, immediately on the instance that processed the logout itself.
- **Password reset / email verification tokens**: opaque, 256 bits of
  `crypto/rand`, SHA-256 hashed at rest (`internal/auth/tokens.go`) — a
  database read alone can't produce a working link, only the raw value
  mailed to the user can. One outstanding token at a time; a new request
  overwrites rather than accumulates.
- **Enumeration resistance**: `ForgotPassword` and `ResendVerification`
  return an identical response whether or not the address is registered.
  `Login`'s email-verification check runs only after the password is
  confirmed correct, so a wrong-password attempt never confirms an account
  exists.

## MFA (TOTP)

- RFC 6238, `internal/crypto`. Secret encrypted at rest with the same
  AES-256-GCM key as broker credentials (`CREDENTIAL_ENCRYPTION_KEY`) —
  never stored or returned in the clear after enrollment.
- Eight one-time backup codes, bcrypt-hashed, shown exactly once; a code is
  removed from the stored array the moment it's used, so it can never be
  replayed.
- **Mandatory for admin accounts** (`middleware.RequireMFAEnrolled`, gating
  the entire `/api/admin` route group) — the one role that can halt every
  automation on the platform, approve KYC, or flatten a user's real
  positions, and the one this codebase requires MFA for outright rather
  than leaving opt-in.
- **Per-challenge attempt limiting**: `VerifyMFALogin` bounds failed
  TOTP/backup-code guesses to 5 within a 5-minute window, keyed by user ID
  (not by IP, and not by the pending token — a brute force doesn't need to
  reuse either). Checked before the database read and before either code
  comparison, so an account past its budget costs nothing to keep guessing
  against: no query, no decrypt, no bcrypt walk over backup codes. Backed by
  `internal/ratelimit`'s shared Postgres table, so this holds across every
  replica, not just the one that saw the first wrong guess.

## Rate limiting

`middleware.RateLimit` is a fixed-window, per-IP limiter backed by
`internal/ratelimit`'s shared Postgres table — 10/min on the auth group
(register/login/refresh), 30/min on Motilal Oswal quote endpoints, 240/min
on general market data, 6/min on backtests. A single atomic UPSERT does the
reset-or-increment, so two replicas racing on the same (route, IP) pair
still see one consistent counter instead of each replica multiplying the
effective limit by the replica count, which is what an in-memory
implementation would do the moment this API runs as more than one instance
— see `CLAUDE.md`'s note on this. Fails open (allows the request) on a DB
error: this guards abuse/fairness, not a safety-critical trading gate.

`Retry-After` reflects the caller's actual remaining window, not a hardcoded
guess.

## Network-facing controls

- **CORS**: explicit origin allow-list from `CORS_ALLOWED_ORIGINS`, never a
  wildcard — required anyway once the refresh cookie carries credentials
  cross-origin, since the Fetch spec forbids pairing a wildcard origin with
  `Allow-Credentials`.
- **Trusted proxies**: empty by default, meaning gin trusts *no* proxy
  header and `c.ClientIP()` is the real TCP peer address. Every rate limiter
  in this API keys on that value; with gin's own default (trust everything)
  in place, both the auth brute-force guard and the market-data limiter
  were defeated by varying one header per request. Set `TRUSTED_PROXIES` to
  your load balancer's CIDR if this ever sits behind one.
- **Security headers** (`middleware.SecurityHeaders`): `X-Content-Type-
  Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-
  referrer`, and a strict `Content-Security-Policy: default-src 'none'` —
  this is a JSON API with no browsable UI of its own, so there's no
  legitimate reason to allow anything.
- **`/metrics`**: gated on a static bearer token (`METRICS_TOKEN`), not this
  app's session JWTs — a Prometheus scrape config can't run an interactive
  login. A missing or wrong token returns a plain 404, not 401/403, so an
  unauthenticated prober can't confirm the route exists. Endpoint exposes
  order volume and DB pool occupancy, which is exactly why it isn't left
  open by default (unset token = unreachable, not "open").

## Encryption at rest

AES-256-GCM (`internal/crypto`, keyed by `CREDENTIAL_ENCRYPTION_KEY`) for
every genuinely sensitive value this app stores:

- Broker credentials (`models.BrokerCredential`) when a user opts into the
  direct (password-based) connect flow.
- The MFA TOTP secret.
- KYC identity fields (PAN, date of birth) — encrypted columns
  (`PANEncrypted`/`DOBEncrypted`), never serialized in any API response.
  The API returns only a masked derivation (`models.MaskPAN`, e.g.
  `XXXXX1234X`) computed server-side; the full value never leaves the
  server, and no admin endpoint anywhere decrypts and returns it. Legacy
  plaintext columns (`PAN`/`DOB`) exist only so
  `database.MigratePlaintextKYC` can find and clear pre-encryption rows;
  application code never reads or writes them.

Deliberately has no default of any kind, dev included: a real brokerage
password or government ID sitting behind a well-known fallback key is a
materially different risk than, say, `JWT_SECRET`'s dev-only fallback
(which only protects this app's own session tokens). Unset means MFA
enrollment and broker credential storage refuse outright
(`crypto.ErrKeyNotConfigured`) rather than falling back to anything.

## Authorization & IDOR protection

Every resource-scoped handler filters by the authenticated caller's own
`user_id` — there is no endpoint that takes a resource ID from the caller
and trusts it without an ownership check. Automated coverage:
`backend/test/integration/idor_test.go` — broker connections, positions,
and profile read/write are all asserted isolated per user, on top of the
per-feature isolation tests in the other integration suites (e.g. manual
trades, KYC review).

Admin routes require `role = admin` **and** enrolled MFA, checked
independently — a compromised regular-user session can't reach the admin
surface no matter what, and an admin account without MFA enrolled can't
reach it either.

## Audit trail

`internal/audit` — every privileged and security-consequential action
writes an append-only row to `audit_logs`: actor, role, IP, user agent,
before/after JSONB snapshots, timestamp. Covers admin actions (halt-all,
resume-all, KYC decisions, SEBI status changes, min-capital overrides,
flatten-all), auth events (logout-all, password reset, MFA enable/disable,
email verification), automation status/capital changes, broker
disconnects, and portfolio deposits. Writes are best-effort in the sense
that a failure is logged, never returned to the caller — an audit write
must never be the reason a legitimate action fails — but a failure is
logged at error level, since a silently missing audit row is its own
incident.

## Idempotency (order & side-effect safety)

Every order-creation path uses a unique `idempotency_key` with
`INSERT ... ON CONFLICT DO NOTHING`. On paths that reach a real broker
(manual live orders, admin flatten-all), the key is additionally checked
**before** the broker call — the `ON CONFLICT` clause alone only guards the
local database row; by itself it does nothing to stop a retried request
from reaching the broker a second time. A duplicate local row is a bug; a
duplicate real order is a much more expensive one.

## Production hardening

- The app refuses to start in production (`ENVIRONMENT=production`) if
  `JWT_SECRET` is unset or under 32 characters, or if `DATABASE_URL` is
  unset — a missing secret never silently falls back to a well-known
  default (`internal/config/config.go`).
- A production Motilal Oswal integration refuses to start if
  `MO_CLIENT_IP`/`MO_CLIENT_DEVICE_ID` are unset — sending a real-money
  broker call with a placeholder client identity is a hard failure, not a
  warning, once `MOTILAL_ENVIRONMENT=production`.
- Distroless, non-root container (`backend/Dockerfile`) — no shell, no
  package manager, nothing an attacker with code execution could use to
  pull in more tools.
- Graceful shutdown drains in-flight requests before the background
  runtimes (engine, reconciliation, reports) stop, with real HTTP
  timeouts on the server itself (no unbounded Slowloris-style connections).

## Known limitations (tracked deliberately, not silently)

- **Live-market-data quote/candle cache is per-replica**: `internal/livemarket`'s
  20s/45s TTL cache stays in-process, deliberately -- the request budget it
  draws against (`internal/ratelimit`'s token bucket) is shared across
  replicas, so a duplicate cache just costs a slightly lower hit rate, not a
  multiplied limit. Rate limiting itself (this section) and MFA guess
  limiting are already shared. See `CLAUDE.md`.
- **No WAF / DDoS layer** in front of the API — this is an application-
  level security posture, not a network-edge one.
- **KYC is self-attested, human-reviewed** — not a real KRA (KYC
  Registration Agency) integration, and `SPEC.md` still explicitly stubs a
  full one for Phase 2 (Persona or similar). What's real today:
  `internal/kyc/cashfree` can optionally check a submitted PAN against
  Cashfree's Verification Suite API ("ready but not activated" like the
  Upstox broker adapter — `CASHFREE_CLIENT_ID`/`SECRET` are unset in every
  environment, so this is currently inert) and shows the reviewer whether
  the PAN is real/active and whether the name matches. That's evidence for
  the human decision in `ReviewKYC`, not a replacement for it — nothing
  auto-approves or auto-rejects from a vendor result.
- **SEBI algo-registration status is an operator attestation**, set by an
  admin (audit-logged), not a verified regulatory fact — see
  `models.Strategy.SEBIRegistrationStatus`'s own doc comment.
