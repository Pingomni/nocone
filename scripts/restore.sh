#!/usr/bin/env bash
# Restores a backup's database into an empty database.
# Usage: restore.sh BACKUP_FOLDER ADMIN_DATABASE_URL
#
# Use a superuser connection, because rows are restored past row-level security. The role that
# owned the tables, normally nocone, must already exist on the target server.
set -euo pipefail
BACKUP="${1:?usage: restore.sh BACKUP_FOLDER ADMIN_DATABASE_URL}"
TARGET="${2:?usage: restore.sh BACKUP_FOLDER ADMIN_DATABASE_URL}"
PG_RESTORE="${PG_RESTORE:-pg_restore}"
"$PG_RESTORE" --exit-on-error --dbname="$TARGET" "$BACKUP/database.dump"
echo "Database restored. Now put $BACKUP/secret.key where NOCONE_SECRET_KEY_FILE points, and run: nocone migrate"
