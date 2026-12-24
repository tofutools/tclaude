#!/usr/bin/env bash
# Unpack the newest backup into a new, empty folder and check it. Nothing is
# started and the real home folder is not touched.
#
#   scripts/backup/restore-check.sh /path/to/repository /path/to/empty-folder
set -euo pipefail
umask 077
repo=${1:?usage: restore-check.sh <restic repository> <empty folder>}
out=${2:?usage: restore-check.sh <restic repository> <empty folder>}
mkdir -p "$out"
[ -z "$(ls -A "$out")" ] || { echo "$out is not empty" >&2; exit 1; }

restic -r "$repo" restore latest --tag tclaude-fleet --target "$out"
db=$(find "$out" -path '*/.tclaude/data/backup-stage/db.sqlite' -print -quit)
[ -n "$db" ] || { echo "no database in the backup" >&2; exit 1; }
mv "$db" "$(dirname "$(dirname "$db")")/db.sqlite"
rmdir "$(dirname "$db")"
db=$(dirname "$(dirname "$db")")/db.sqlite

[ "$(sqlite3 -readonly "$db" 'pragma integrity_check')" = ok ] ||
  { echo "the database is damaged" >&2; exit 1; }
echo "database ok"
for t in agents agent_groups agent_group_members agent_permissions agent_messages group_tasks agent_cron_jobs; do
  printf '%-22s %s\n' "$t" "$(sqlite3 -readonly "$db" "select count(*) from $t")"
done
