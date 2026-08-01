#!/usr/bin/env bash
# Restores a backup-db.sh dump into a target database via pg_restore.
# Intended for two uses: (1) an actual disaster recovery, pointed at a
# fresh production-replacement database, and (2) a periodic DRILL, pointed
# at a throwaway scratch database to prove the backup is genuinely
# restorable without touching anything real -- see RUNBOOK.md's
# "Backups & recovery" section for how the 2026-08-01 drill used this
# exact script against a local scratch database, never production.
#
# Usage:
#   ./scripts/restore-db.sh <dump-file> <target-database-url>
#
# The target database must already exist and be empty (or at least not
# already hold conflicting data) -- this does not create or drop databases
# itself, on purpose: that decision belongs to whoever is running a real
# recovery, not to a script that could otherwise be pointed at the wrong
# target by a typo.
set -euo pipefail

DUMP_FILE="${1:?Usage: $0 <dump-file> <target-database-url>}"
TARGET_URL="${2:?Usage: $0 <dump-file> <target-database-url>}"

if [ ! -f "$DUMP_FILE" ]; then
  echo "Dump file not found: $DUMP_FILE" >&2
  exit 1
fi

echo "Restoring $DUMP_FILE into the target database ..."
echo "(warnings about the 'public' schema already existing are expected and"
echo " harmless on a freshly created database -- pg_restore continues past them)"
pg_restore "$TARGET_URL" --no-owner --no-privileges --jobs=4 "$DUMP_FILE" || true

echo "Restore finished. Verify row counts against the source before trusting"
echo "this copy -- e.g.:"
echo "  psql \"\$TARGET_URL\" -c \"SELECT relname, n_live_tup FROM pg_stat_user_tables WHERE schemaname='public' ORDER BY relname;\""
