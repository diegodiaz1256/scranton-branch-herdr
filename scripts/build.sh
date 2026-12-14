#!/usr/bin/env sh
# Build bin/sb: one static binary (CGO off, pure-Go SQLite).
# build.sh --install also refreshes the installed copy agents run; herdr's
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
command -v "$GO" >/dev/null 2>&1 || { [ -x "$HOME/.local/opt/go/bin/go" ] && GO="$HOME/.local/opt/go/bin/go"; }
command -v "$GO" >/dev/null 2>&1 || [ -x "$GO" ] || { echo "build.sh: Go is required (https://go.dev/dl)" >&2; exit 1; }
mkdir -p bin
CGO_ENABLED=0 "$GO" build -trimpath -ldflags "-s -w" -o bin/sb.new ./cmd/sb
mv -f bin/sb.new bin/sb
echo "built bin/sb ($(du -h bin/sb | cut -f1))"
# Agents run the stable ~/.local/bin/sb when it exists (on WSL a repo under
# /mnt/c is slow to start from). Refresh an existing install with a real
# copy, replaced atomically so running agents keep their old binary.
[ -n "$install" ] || exit 0
dst=${SB_INSTALL:-$HOME/.local/bin/sb}
if [ -e "$dst" ] || [ -L "$dst" ]; then
  cp bin/sb "$dst.new" && chmod 755 "$dst.new" && mv -f "$dst.new" "$dst"
  echo "installed $dst"
fi
