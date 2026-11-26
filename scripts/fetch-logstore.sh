#!/usr/bin/env bash
# Fetches the log store that NOCOne's packages carry, checks it against its publisher's checksum,
# and prints the path of the program. Usage: fetch-logstore.sh
# The version and checksum are pinned here; deploy/third-party/README.md names the version too.
set -euo pipefail
VERSION="1.54.0"
SHA256="739e78c82294520b6079bc8a6ae32a1f9fb95a543092929a53a2fe9ab7383016"
URL="https://github.com/VictoriaMetrics/VictoriaLogs/releases/download/v${VERSION}/victoria-logs-linux-amd64-v${VERSION}.tar.gz"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIR="$ROOT/dist/third-party/victoria-logs-$VERSION"
if [ ! -x "$DIR/victoria-logs" ]; then
  mkdir -p "$DIR"
  WORK="$(mktemp -d)"
  trap 'rm -rf "$WORK"' EXIT
  curl -fsSL --retry 2 -o "$WORK/vl.tar.gz" "$URL"
  echo "$SHA256  $WORK/vl.tar.gz" | sha256sum -c --quiet - >&2 || { echo "The VictoriaLogs download doesn't match its published checksum." >&2; exit 1; }
  tar -xzf "$WORK/vl.tar.gz" -C "$WORK" victoria-logs-prod
  install -m 755 "$WORK/victoria-logs-prod" "$DIR/victoria-logs"
fi
echo "$DIR/victoria-logs"
