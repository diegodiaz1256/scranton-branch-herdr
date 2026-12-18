#!/usr/bin/env sh
# Build bin/sb: one static binary (CGO off, pure-Go SQLite). In a release
# archive (no source, bin/sb prebuilt) it only installs.
# build.sh --install also installs the copy agents run (~/.local/bin/sb); herdr's
# [[build]] step asks for it. A plain build never touches it, so a checkout
# under test does not replace the binary of a running office.
set -eu
install=; [ -z "${SB_INSTALL:-}" ] || install=1
case "${1:-}" in
  "") ;;
  --install) install=1 ;;
  *) echo "usage: $0 [--install]" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/.."
GO=${GO:-go}
if [ -d cmd/sb ]; then
  command -v "$GO" >/dev/null 2>&1 || { [ -x "$HOME/.local/opt/go/bin/go" ] && GO="$HOME/.local/opt/go/bin/go"; }
  command -v "$GO" >/dev/null 2>&1 || [ -x "$GO" ] || { echo "build.sh: Go is required (https://go.dev/dl), or install a release: scripts/install.sh" >&2; exit 1; }
fi
mkdir -p bin
if [ ! -d cmd/sb ] && [ -x bin/sb ]; then
  # A release archive (scripts/release.sh): bin/sb is already built.
  echo "using the prebuilt bin/sb ($(bin/sb version))"
else
  # The version from git (v1.2.3, or v1.2.3-4-gabc1234 after it).
  ver=$(git describe --tags --match 'v[0-9]*' --dirty 2>/dev/null | sed 's/^v//') || ver=
  ld="-s -w"; [ -z "$ver" ] || ld="$ld -X main.version=$ver"
  CGO_ENABLED=0 "$GO" build -trimpath -ldflags "$ld" -o bin/sb.new ./cmd/sb
  mv -f bin/sb.new bin/sb
  echo "built bin/sb ($(du -h bin/sb | cut -f1))"
fi
# Agents run the stable ~/.local/bin/sb when it exists (on WSL a repo under
# /mnt/c is slow to start from). Install a real copy, replaced atomically so
# running agents keep their old binary.
[ -n "$install" ] || exit 0
dst=${SB_INSTALL:-$HOME/.local/bin/sb}
mkdir -p "$(dirname "$dst")"
cp bin/sb "$dst.new" && chmod 755 "$dst.new" && mv -f "$dst.new" "$dst"
echo "installed $dst"
