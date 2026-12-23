#!/usr/bin/env sh
set -eu

# Generate Wails v3 bindings for the Windows desktop target. The service
# packages are Windows-only, so the generator must see GOOS=windows even when
# this runs on Linux CI.
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
GOOS="${GOOS:-windows}" GOARCH="${GOARCH:-amd64}" \
  ./scripts/wails3.sh generate bindings \
  -d "$ROOT/frontend/bindings" -ts -i -clean "$@"
