#!/usr/bin/env bash
# Post-deploy smoke test: /health plus one real authenticated round-trip.
#
# /health alone (Render's own healthCheckPath, see render.yaml) only proves
# the HTTP server itself came up -- handlers.Metrics/routes.go's /health
# handler is a hardcoded {"status":"ok"}, with no database check at all.
# A process that boots fine but can't reach Postgres (a bad DATABASE_URL
# after a rotation, a Supabase pooler outage) passes /health and fails
# every real request. This adds one more check that actually exercises the
# database and the auth handler chain: POST /api/auth/login with
# deliberately wrong credentials against a real-shaped email. No stored
# test account or secret is needed -- a healthy deploy answers "401
# invalid credentials"; a broken one answers with a 5xx, a timeout, or
# hangs.
#
# Usage:
#   ./scripts/smoke-test.sh [base-url]
#   BASE_URL="https://flowtrade-backend.onrender.com" ./scripts/smoke-test.sh
#
# base-url defaults to http://localhost:3000 if neither the argument nor
# BASE_URL is given. Exits non-zero (and prints which check failed) on any
# failure, so this is safe to wire into a deploy pipeline's own
# pass/fail gate later -- see W2-06 in the FlowTrade roadmap for the
# original motivation.
set -euo pipefail

BASE_URL="${1:-${BASE_URL:-http://localhost:3000}}"
BASE_URL="${BASE_URL%/}"

fail() {
  echo "SMOKE TEST FAILED: $1" >&2
  exit 1
}

echo "Smoke-testing $BASE_URL ..."

echo "-> GET /health"
health_status="$(curl -sS -o /tmp/smoke-health.json -w '%{http_code}' "$BASE_URL/health" || echo "000")"
if [ "$health_status" != "200" ]; then
  fail "GET /health returned HTTP $health_status (want 200) -- the process may not have started at all. Body: $(cat /tmp/smoke-health.json 2>/dev/null || echo '<no body>')"
fi
if ! grep -q '"status"[[:space:]]*:[[:space:]]*"ok"' /tmp/smoke-health.json; then
  fail "GET /health returned 200 but the body didn't contain the expected status:ok field: $(cat /tmp/smoke-health.json)"
fi
echo "   ok"

echo "-> POST /api/auth/login (deliberately wrong credentials -- proves DB + auth chain, not just the HTTP server)"
login_status="$(curl -sS -o /tmp/smoke-login.json -w '%{http_code}' \
  -X POST -H 'Content-Type: application/json' \
  -d '{"email":"smoke-test-nonexistent-account@example.com","password":"definitely-wrong"}' \
  "$BASE_URL/api/auth/login" || echo "000")"
# 401 (the normal case) or 429 are BOTH a healthy signal here: this script
# uses the same fake email every run, so running it repeatedly in a short
# window can legitimately trip handlers.loginAttemptsExceeded's own
# per-account limiter (5 wrong attempts / 15 min) -- and getting a 429
# back still proves the request reached a real handler backed by a real
# database (the rate limiter's own counter lives in Postgres), which is
# exactly what this check exists to verify. Anything else (5xx, a
# connection failure/timeout) is the actual failure mode.
if [ "$login_status" != "401" ] && [ "$login_status" != "429" ]; then
  fail "POST /api/auth/login with wrong credentials returned HTTP $login_status (want 401, or 429 if this script has run recently) -- \
this usually means the database is unreachable, or the auth handler chain is broken, even though \
/health passed. Body: $(cat /tmp/smoke-login.json 2>/dev/null || echo '<no body>')"
fi
echo "   ok (HTTP $login_status)"

rm -f /tmp/smoke-health.json /tmp/smoke-login.json
echo "Smoke test passed: $BASE_URL is serving real requests."
