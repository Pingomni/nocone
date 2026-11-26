#!/usr/bin/env bash
# Builds a release and signs it, so installations can update to it from Settings, Updates.
# Usage: scripts/release.sh VERSION
#
# The release key is read from NOCONE_RELEASE_KEY_FILE (default ~/.config/nocone/release.key).
# Installations only install packages signed with it, so keep a copy somewhere safe and offline:
# without it no installation can be updated from its settings page again.
#
# With the GitHub CLI signed in, add --publish to create the release in NOCONE_UPDATE_REPO
# (default Pingomni/nocone-releases, the public repository that holds only releases and the
# installer; the source stays in the private one). Otherwise the two files to attach to a release
# tagged vVERSION are printed at the end. NOCONE_RELEASE_NOTES is the release's text.
set -euo pipefail
VERSION="${1:?usage: release.sh VERSION [--publish]}"
PUBLISH="${2:-}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
export NOCONE_RELEASE_KEY_FILE="${NOCONE_RELEASE_KEY_FILE:-$HOME/.config/nocone/release.key}"
REPO="${NOCONE_UPDATE_REPO:-Pingomni/nocone-releases}"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "The version must look like 1.2.3." >&2; exit 1; }
[ -n "${NOCONE_RELEASE_KEY:-}" ] || [ -r "$NOCONE_RELEASE_KEY_FILE" ] || { echo "No release key at $NOCONE_RELEASE_KEY_FILE. Make one once with: nocone release keygen --out FILE" >&2; exit 1; }

(cd "$ROOT/web" && npm run build >/dev/null)
PACKAGE="$("$ROOT/scripts/build-deb.sh" "$VERSION")"
# The signing tool is the one just built, so it holds the same public key as the package does.
TOOL="$(mktemp)"
trap 'rm -f "$TOOL"' EXIT
CGO_ENABLED=0 go build -C "$ROOT" -o "$TOOL" ./cmd/nocone
"$TOOL" release sign --version "$VERSION" --package "$PACKAGE"
echo "Built and signed:"
echo "  $PACKAGE"
echo "  $PACKAGE.sig"
if [ "$PUBLISH" = "--publish" ]; then
  command -v gh >/dev/null || { echo "The GitHub CLI (gh) isn't installed, so nothing was published." >&2; exit 1; }
  # The installer people fetch with curl is the file on the repository's main branch, so it is
  # brought up to date first. The releases repository has no source, so notes are given, not generated.
  CURRENT="$(gh api "repos/$REPO/contents/install.sh" --jq .sha 2>/dev/null || true)"
  if [ "$(git -C "$ROOT" hash-object install.sh)" != "$CURRENT" ]; then
    gh api -X PUT "repos/$REPO/contents/install.sh" -f message="Installer for v$VERSION" -f branch=main \
      -f content="$(base64 -w0 "$ROOT/install.sh")" ${CURRENT:+-f sha="$CURRENT"} >/dev/null
  fi
  gh release create "v$VERSION" "$PACKAGE" "$PACKAGE.sig" "$ROOT/install.sh" --repo "$REPO" --target main --title "v$VERSION" --notes "${NOCONE_RELEASE_NOTES:-NOCOne $VERSION}"
  echo "Published to github.com/$REPO."
else
  echo "To publish: create a release tagged v$VERSION in github.com/$REPO and attach both files."
fi
