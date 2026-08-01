#!/usr/bin/env bash
# Dumps the application schema (public) from DATABASE_URL into a
# timestamped pg_dump custom-format file. Read-only against the source --
# see restore-db.sh for the matching restore half, and RUNBOOK.md's
# "Backups & recovery" section for the drill this pair was built to run
# and a walkthrough of the actual result.
#
# Usage:
#   DATABASE_URL="postgres://user:pass@host:port/db?sslmode=require" ./scripts/backup-db.sh [output-dir]
#
# Deliberately schema-scoped to "public": on a Supabase-hosted database
# specifically, an unscoped dump also pulls Supabase's own internal
# auth/storage/realtime schemas, which this app doesn't own, doesn't need
# restored, and may not have full permissions or a stable schema for
# across Supabase's own version upgrades. If the app's database ever moves
# off Supabase and the "public" scoping stops being necessary, this is the
# line to change.
set -euo pipefail

if [ -z "${DATABASE_URL:-}" ]; then
  echo "DATABASE_URL is not set -- see this script's own header comment for usage." >&2
  exit 1
fi

OUT_DIR="${1:-.}"
mkdir -p "$OUT_DIR"
STAMP="$(date +%Y%m%dT%H%M%SZ)"
OUT_FILE="$OUT_DIR/flowtrade-backup-$STAMP.dump"

echo "Dumping public schema from DATABASE_URL to $OUT_FILE ..."
pg_dump "$DATABASE_URL" --schema=public --format=custom --file="$OUT_FILE"
echo "Done: $(du -h "$OUT_FILE" | cut -f1) written to $OUT_FILE"
echo "This file contains real user data (encrypted credentials, KYC status, PII) --"
echo "store it somewhere access-controlled, never commit it, and delete it once it's"
echo "no longer needed for the retention window you're keeping."
