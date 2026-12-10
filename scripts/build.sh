#!/usr/bin/env sh
# Build bin/sb: one static binary (CGO off, pure-Go SQLite).
set -eu
cd "$(dirname "$0")/.."
GO=${GO:-go}
command -v "$GO" >/dev/null 2>&1 || { [ -x "$HOME/.local/opt/go/bin/go" ] && GO="$HOME/.local/opt/go/bin/go"; }
command -v "$GO" >/dev/null 2>&1 || [ -x "$GO" ] || { echo "build.sh: Go is required (https://go.dev/dl)" >&2; exit 1; }
mkdir -p bin
CGO_ENABLED=0 "$GO" build -trimpath -ldflags "-s -w" -o bin/sb ./cmd/sb
echo "built bin/sb ($(du -h bin/sb | cut -f1))"
