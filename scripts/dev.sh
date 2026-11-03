#!/usr/bin/env bash
# Starts or stops local PostgreSQL and VictoriaMetrics for development. No root or Docker needed.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DEV="$ROOT/.dev"
PG_HOME="${PG_HOME:-$HOME/.local/opt/pg16/usr}"
PG_BIN="$PG_HOME/lib/postgresql/16/bin"
VM_BIN="${VM_BIN:-$HOME/.local/bin/victoria-metrics}"
PG_PORT=55432
VM_PORT=8428
export LD_LIBRARY_PATH="$PG_HOME/lib/x86_64-linux-gnu${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

start() {
  mkdir -p "$DEV/run" "$DEV/log"
  if [ ! -f "$DEV/pg/PG_VERSION" ]; then
    umask 077
    head -c 24 /dev/urandom | base64 | tr -d '/+=' > "$DEV/pg.pass"
    "$PG_BIN/initdb" -D "$DEV/pg" -U postgres -A trust -L "$PG_HOME/share/postgresql/16" --encoding=UTF8 --locale=C.UTF-8 >/dev/null
    {
      echo "listen_addresses = '127.0.0.1'"
      echo "port = $PG_PORT"
      echo "unix_socket_directories = '$DEV/run'"
      echo "jit = off" # the optional JIT library isn't part of this minimal install
    } >> "$DEV/pg/postgresql.conf"
    printf 'local all postgres trust\nhost all all 127.0.0.1/32 scram-sha-256\n' > "$DEV/pg/pg_hba.conf"
    NEW_DB=1
  fi
  "$PG_BIN/pg_ctl" -D "$DEV/pg" -l "$DEV/log/postgres.log" -w status >/dev/null 2>&1 || \
    "$PG_BIN/pg_ctl" -D "$DEV/pg" -l "$DEV/log/postgres.log" -w start >/dev/null
  if [ "${NEW_DB:-0}" = 1 ]; then
    PASS="$(cat "$DEV/pg.pass")"
    "$PG_BIN/psql" -h "$DEV/run" -p $PG_PORT -U postgres -q <<SQL
CREATE ROLE nocone LOGIN PASSWORD '$PASS' NOSUPERUSER NOBYPASSRLS;
CREATE DATABASE nocone OWNER nocone;
CREATE DATABASE nocone_test OWNER nocone;
SQL
  fi
  if ! curl -fs "http://127.0.0.1:$VM_PORT/health" >/dev/null 2>&1; then
    nohup "$VM_BIN" -storageDataPath="$DEV/vm" -httpListenAddr="127.0.0.1:$VM_PORT" -retentionPeriod=30d \
      >"$DEV/log/victoria-metrics.log" 2>&1 &
    echo $! > "$DEV/run/vm.pid"
  fi
  if [ ! -f "$DEV/secret.key" ]; then
    umask 077
    head -c 32 /dev/urandom | base64 > "$DEV/secret.key"
  fi
  cat > "$DEV/env" <<ENV
export NOCONE_DATABASE_URL='postgres://nocone:$(cat "$DEV/pg.pass")@127.0.0.1:$PG_PORT/nocone?sslmode=disable'
export NOCONE_TEST_DATABASE_URL='postgres://nocone:$(cat "$DEV/pg.pass")@127.0.0.1:$PG_PORT/nocone_test?sslmode=disable'
export NOCONE_VM_URL='http://127.0.0.1:$VM_PORT'
export NOCONE_SECRET_KEY_FILE='$DEV/secret.key'
export NOCONE_LISTEN='127.0.0.1:8080'
export NOCONE_COOKIE_SECURE=false
export NOCONE_SYSLOG_UDP='127.0.0.1:1514'
export NOCONE_SYSLOG_TCP='127.0.0.1:1514'
export NOCONE_TRAP_LISTEN='127.0.0.1:1162'
ENV
  chmod 600 "$DEV/env"
  echo "Dev services running. Load settings with: source .dev/env"
}

stop() {
  [ -f "$DEV/run/vm.pid" ] && kill "$(cat "$DEV/run/vm.pid")" 2>/dev/null || true
  rm -f "$DEV/run/vm.pid"
  [ -f "$DEV/pg/PG_VERSION" ] && "$PG_BIN/pg_ctl" -D "$DEV/pg" -m fast -w stop >/dev/null 2>&1 || true
  echo "Dev services stopped."
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  *) echo "usage: $0 start|stop" >&2; exit 2 ;;
esac
