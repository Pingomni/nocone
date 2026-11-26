#!/usr/bin/env bash
# Builds a .deb with only dpkg-deb. Usage: build-deb.sh VERSION
set -euo pipefail
VERSION="${1:?usage: build-deb.sh VERSION}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
mkdir -p "$STAGE/DEBIAN" "$STAGE/usr/bin" "$STAGE/lib/systemd/system" "$STAGE/etc/nocone" "$ROOT/dist"
CGO_ENABLED=0 go build -C "$ROOT" -trimpath -ldflags="-s -w -X github.com/Pingomni/nocone/internal/buildinfo.Version=$VERSION" -o "$STAGE/usr/bin/nocone" ./cmd/nocone
CGO_ENABLED=0 go build -C "$ROOT" -trimpath -ldflags="-s -w" -o "$STAGE/usr/bin/nocone-agent" ./cmd/nocone-agent
cp "$ROOT/deploy/systemd/nocone.service" "$STAGE/lib/systemd/system/"
cp "$ROOT/deploy/systemd/nocone-collector.service" "$STAGE/lib/systemd/system/"
cp "$ROOT/deploy/systemd/nocone-update.path" "$ROOT/deploy/systemd/nocone-update.service" "$STAGE/lib/systemd/system/"
cp "$ROOT/deploy/nocone.env.example" "$STAGE/etc/nocone/"
# The log store, which nocone.service starts and keeps syslog in. Shipped as its publisher
# released it, with its license.
LOGSTORE="$("$ROOT/scripts/fetch-logstore.sh")"
mkdir -p "$STAGE/usr/lib/nocone" "$STAGE/usr/share/doc/nocone/third-party"
install -m 755 "$LOGSTORE" "$STAGE/usr/lib/nocone/victoria-logs"
cp "$ROOT/deploy/systemd/nocone-logs.service" "$STAGE/lib/systemd/system/"
cp "$ROOT/deploy/third-party/VictoriaLogs-LICENSE" "$ROOT/deploy/third-party/README.md" "$STAGE/usr/share/doc/nocone/third-party/"
# For servers that NOCOne watches over SNMP: their systemd services. See docs/operations.md.
mkdir -p "$STAGE/usr/share/nocone/snmp"
install -m 755 "$ROOT/deploy/snmp/nocone-service-states" "$STAGE/usr/share/nocone/snmp/"
install -m 755 "$ROOT/deploy/snmp/nocone-app-stats" "$STAGE/usr/share/nocone/snmp/"
install -m 755 "$ROOT/deploy/snmp/nocone-versions" "$STAGE/usr/share/nocone/snmp/"
cat > "$STAGE/DEBIAN/control" <<CONTROL
Package: nocone
Version: $VERSION
Section: net
Priority: optional
Architecture: amd64
Maintainer: PingOmni <support@pingomni.com>
Recommends: postgresql
Description: Self-hosted network monitoring
 Discovers devices, polls them over SNMP, graphs traffic and raises alerts.
CONTROL
cp "$ROOT/deploy/preinstall.sh" "$STAGE/DEBIAN/preinst"
cp "$ROOT/deploy/postinstall.sh" "$STAGE/DEBIAN/postinst"
chmod 755 "$STAGE/DEBIAN/preinst" "$STAGE/DEBIAN/postinst"
dpkg-deb --root-owner-group --build "$STAGE" "$ROOT/dist/nocone_${VERSION}_amd64.deb" >/dev/null
echo "$ROOT/dist/nocone_${VERSION}_amd64.deb"
