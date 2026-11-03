#!/usr/bin/env bash
# Builds a bundle to carry to a network without internet access. Usage: build-airgap.sh VERSION
set -euo pipefail
VERSION="${1:?usage: build-airgap.sh VERSION}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
NAME="nocone-$VERSION-airgap"
mkdir -p "$STAGE/$NAME/agents"
"$ROOT/scripts/build-deb.sh" "$VERSION" >/dev/null
cp "$ROOT/dist/nocone_${VERSION}_amd64.deb" "$STAGE/$NAME/"
for target in linux/amd64 linux/arm64 freebsd/amd64 windows/amd64; do
  os="${target%/*}"
  arch="${target#*/}"
  suffix=""
  [ "$os" = windows ] && suffix=".exe"
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -C "$ROOT" -trimpath -ldflags="-s -w" -o "$STAGE/$NAME/agents/nocone-agent-$os-$arch$suffix" ./cmd/nocone-agent
done
cp -r "$ROOT/docs/install.md" "$ROOT/docs/operations.md" "$ROOT/deploy/grafana" "$ROOT/deploy/nocone.env.example" "$STAGE/$NAME/"
# Not included: PostgreSQL and VictoriaMetrics, which come from their own projects.
cat > "$STAGE/$NAME/README.txt" <<README
NOCOne $VERSION for networks without internet access.

You also need PostgreSQL 15 or newer and VictoriaMetrics, from their own projects.
Install the .deb, then follow install.md. Agents for other systems are in agents/.
Check the bundle first: sha256sum -c SHA256SUMS
README
(cd "$STAGE/$NAME" && find . -type f ! -name SHA256SUMS | sort | xargs sha256sum > SHA256SUMS)
tar -czf "$ROOT/dist/$NAME.tar.gz" -C "$STAGE" "$NAME"
echo "$ROOT/dist/$NAME.tar.gz"
