#!/usr/bin/env sh
set -eu

# Pinned Wails v3 CLI wrapper. The CLI is built into the repository-local
# .tools directory so CI and local development use the same version without
# relying on a globally installed wails3 binary.
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
TOOLS_DIR="$ROOT/.tools"
WAILS3_VERSION="${WAILS3_VERSION:-v3.1.0}"
BIN="$TOOLS_DIR/wails3"
GO_BIN=$(command -v go 2>/dev/null || echo /usr/local/go/bin/go)

if [ ! -x "$BIN" ]; then
  mkdir -p "$TOOLS_DIR"
  # Build the CLI for the host OS even when the caller set GOOS=windows for
  # bindings/build operations; go install refuses cross-compiled binaries when
  # GOBIN is set. On Linux, the server build tag also avoids GTK/WebKitGTK.
  HOST_OS=$("$GO_BIN" env GOHOSTOS)
  HOST_ARCH=$("$GO_BIN" env GOHOSTARCH)
  if [ "$(uname -s)" = "Linux" ]; then
    GOOS="$HOST_OS" GOARCH="$HOST_ARCH" GOBIN="$TOOLS_DIR" CGO_ENABLED=0 \
      "$GO_BIN" install -tags server \
      "github.com/wailsapp/wails/v3/cmd/wails3@${WAILS3_VERSION}"
  else
    GOOS="$HOST_OS" GOARCH="$HOST_ARCH" GOBIN="$TOOLS_DIR" \
      "$GO_BIN" install \
      "github.com/wailsapp/wails/v3/cmd/wails3@${WAILS3_VERSION}"
  fi
fi

# Make the pinned CLI visible to nested Taskfile commands.
export PATH="$TOOLS_DIR:$PATH"
exec "$BIN" "$@"
