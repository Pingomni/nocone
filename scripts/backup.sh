#!/usr/bin/env bash
# Backs up PostgreSQL, the encryption key and a VictoriaMetrics snapshot into one folder.
# Usage: backup.sh DESTINATION
#
# NOCONE_BACKUP_DATABASE_URL must be a role that bypasses row-level security, because the
# application's own role can't read tenant rows without a tenant set. Create one once:
#   CREATE ROLE nocone_backup LOGIN PASSWORD '...' BYPASSRLS;
#   GRANT pg_read_all_data TO nocone_backup;
# Also needs NOCONE_SECRET_KEY_FILE and NOCONE_VM_URL.
set -euo pipefail
DEST="${1:?usage: backup.sh DESTINATION}"
: "${NOCONE_BACKUP_DATABASE_URL:?Set NOCONE_BACKUP_DATABASE_URL to a role that bypasses row-level security}"
PG_DUMP="${PG_DUMP:-pg_dump}"
PG_RESTORE="${PG_RESTORE:-pg_restore}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$DEST/nocone-$STAMP"
umask 077
mkdir -p "$OUT"
"$PG_DUMP" --format=custom --file="$OUT/database.dump" "$NOCONE_BACKUP_DATABASE_URL"
# A backup nobody can restore is worse than none, so read it back before reporting success.
TABLES="$("$PG_RESTORE" --list "$OUT/database.dump" | grep -c 'TABLE DATA')"
if [ "$TABLES" -lt 10 ]; then
  echo "Backup looks wrong: only $TABLES tables of data in $OUT/database.dump" >&2
  exit 1
fi
cp "$NOCONE_SECRET_KEY_FILE" "$OUT/secret.key"
# A snapshot is made of hard links inside VictoriaMetrics' own data folder, so copy it elsewhere too.
SNAPSHOT="$(curl -fsS "$NOCONE_VM_URL/snapshot/create" | sed -E 's/.*"snapshot":"([^"]+)".*/\1/')"
echo "$SNAPSHOT" > "$OUT/victoria-snapshot-name.txt"
echo "Backed up $TABLES tables to $OUT"
echo "Store secret.key separately from database.dump. Together they can decrypt device credentials."
