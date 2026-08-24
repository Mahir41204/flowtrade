#!/usr/bin/env bash
# Starts (or reuses) a disposable Postgres container for running this
# repo's backend test suite locally -- the 143 tests in
# backend/test/integration otherwise only ever run in CI (see
# .github/workflows/ci.yml), because every one of them skips immediately
# with "TEST_DATABASE_URL is not set" outside it (see
# backend/test/testutil/db.go / backend/internal/testdb). Prints an
# `export TEST_DATABASE_URL=...` line once the container is ready to
# accept connections.
#
# Deliberately a SEPARATE container from docker-compose.yml's own
# "postgres" dev-database service, not a reuse of it: running the test
# suite must never touch a developer's own local dev data. (testdb's own
# per-test-binary isolated schema, see internal/testdb/db.go, protects
# against different test runs colliding with EACH OTHER inside the same
# database -- it doesn't protect against pointing the wrong database at
# the wrong purpose by mistake, which a shared container would risk.)
# postgres:17-alpine matches .github/workflows/ci.yml's own version.
#
# Usage:
#   ./scripts/test-db.sh              # start (or reuse) the container, print the export line
#   ./scripts/test-db.sh down         # stop and remove it
#
# From backend/, in one step:
#   eval "$(../scripts/test-db.sh)"
#   go test ./...
set -euo pipefail

CONTAINER_NAME="flowtrade-test-postgres"
TEST_PORT="5434"
TEST_DB="flowtrade_test"
TEST_USER="flowtrade"
TEST_PASSWORD="flowtrade_test_only"

if ! command -v docker >/dev/null 2>&1; then
  echo "docker is not installed or not on PATH -- see this script's own header comment for what it needs." >&2
  exit 1
fi

if [ "${1:-}" = "down" ]; then
  echo "Stopping and removing $CONTAINER_NAME ..." >&2
  docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true
  exit 0
fi

if docker ps --format '{{.Names}}' | grep -qx "$CONTAINER_NAME"; then
  : # already running -- nothing to do
elif docker ps -a --format '{{.Names}}' | grep -qx "$CONTAINER_NAME"; then
  echo "Starting existing $CONTAINER_NAME container ..." >&2
  docker start "$CONTAINER_NAME" >/dev/null
else
  echo "Creating $CONTAINER_NAME (postgres:17-alpine, matching .github/workflows/ci.yml) ..." >&2
  docker run -d --name "$CONTAINER_NAME" \
    -e POSTGRES_USER="$TEST_USER" \
    -e POSTGRES_PASSWORD="$TEST_PASSWORD" \
    -e POSTGRES_DB="$TEST_DB" \
    -p "$TEST_PORT:5432" \
    postgres:17-alpine >/dev/null
fi

echo "Waiting for Postgres to accept connections ..." >&2
ready=""
for _ in $(seq 1 30); do
  if docker exec "$CONTAINER_NAME" pg_isready -U "$TEST_USER" -d "$TEST_DB" >/dev/null 2>&1; then
    ready="1"
    break
  fi
  sleep 1
done
if [ -z "$ready" ]; then
  echo "Postgres in $CONTAINER_NAME did not become ready in time -- check 'docker logs $CONTAINER_NAME'." >&2
  exit 1
fi

# The only line on stdout -- everything above is progress/status on
# stderr, so `eval "$(./scripts/test-db.sh)"` sets exactly one variable
# and nothing else leaks into the calling shell.
echo "export TEST_DATABASE_URL=\"postgres://$TEST_USER:$TEST_PASSWORD@localhost:$TEST_PORT/$TEST_DB?sslmode=disable\""
