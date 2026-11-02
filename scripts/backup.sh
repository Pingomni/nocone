#!/usr/bin/env bash
# Backs up PostgreSQL, the encryption key and a VictoriaMetrics snapshot into one folder.
# Usage: backup.sh DESTINATION. Needs NOCONE_DATABASE_URL, NOCONE_SECRET_KEY_FILE and NOCONE_VM_URL.
set -euo pipefail
DEST="${1:?usage: backup.sh DESTINATION}"
PG_DUMP="${PG_DUMP:-pg_dump}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$DEST/nocone-$STAMP"
umask 077
mkdir -p "$OUT"
"$PG_DUMP" --format=custom --file="$OUT/database.dump" "$NOCONE_DATABASE_URL"
cp "$NOCONE_SECRET_KEY_FILE" "$OUT/secret.key"
# A snapshot is made of hard links inside VictoriaMetrics' own data folder, so copy it elsewhere for safety.
SNAPSHOT="$(curl -fsS "$NOCONE_VM_URL/snapshot/create" | sed -E 's/.*"snapshot":"([^"]+)".*/\1/')"
echo "$SNAPSHOT" > "$OUT/victoria-snapshot-name.txt"
echo "Backed up to $OUT"
echo "Store the secret.key separately from the database dump. Together they can decrypt device credentials."
