#!/usr/bin/env bash
# Fails if a dependency uses a license not on the allowed list. Meant for CI.
set -euo pipefail
ALLOWED="Apache-2.0,BSD-2-Clause,BSD-3-Clause,ISC,MIT,MPL-2.0,0BSD,Unlicense,CC0-1.0,BlueOak-1.0.0,Python-2.0,CC-BY-4.0"
go run github.com/google/go-licenses/v2@latest check ./... --allowed_licenses="$ALLOWED" --ignore github.com/Pingomni/nocone
npx --yes license-checker-rseidelsohn@4 --production --start web --onlyAllow "$(echo "$ALLOWED" | sed 's/,/;/g')" --excludePrivatePackages --summary
