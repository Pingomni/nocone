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
cp "$ROOT/deploy/nocone.env.example" "$STAGE/etc/nocone/"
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
chmod 755 "$STAGE/DEBIAN/preinst"
dpkg-deb --root-owner-group --build "$STAGE" "$ROOT/dist/nocone_${VERSION}_amd64.deb" >/dev/null
echo "$ROOT/dist/nocone_${VERSION}_amd64.deb"
