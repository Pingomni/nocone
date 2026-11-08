#!/bin/sh
# Creates NOCOne's database role on first start of the postgres container. The role is ordinary
# (NOSUPERUSER NOBYPASSRLS), so row-level security applies to everything NOCOne does.
set -eu
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres -v pw="$NOCONE_DB_PASSWORD" <<'SQL'
CREATE ROLE nocone LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE PASSWORD :'pw';
CREATE DATABASE nocone OWNER nocone;
SQL
