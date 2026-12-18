#!/usr/bin/env sh
# install.sh: install a release of scranton-branch-herdr without Go.
#
#   curl -fsSL https://raw.githubusercontent.com/diegodiaz1256/scranton-branch-herdr/main/scripts/install.sh | sh
#   sh install.sh --version v0.2.0 --dir ~/plugins/scranton-branch
#
# It downloads the archive for this OS and CPU from the GitHub release,
# checks it against the release's SHA256SUMS, unpacks it as the plugin folder
# (default ~/.local/share/scranton-branch-herdr; the old one is kept as
# <dir>.old until the next install), installs ~/.local/bin/sb (or
# $SB_INSTALL) and prints the herdr command that links the plugin.
set -eu
repo=${SB_REPO:-diegodiaz1256/scranton-branch-herdr}
tag= dir=${SB_PLUGIN_DIR:-$HOME/.local/share/scranton-branch-herdr}
while [ $# -gt 0 ]; do
  case "$1" in
    --version) tag=${2:?--version needs a tag such as v0.2.0}; shift 2 ;;
    --version=*) tag=${1#*=}; shift ;;
    --dir) dir=${2:?--dir needs a folder}; shift 2 ;;
    --dir=*) dir=${1#*=}; shift ;;
    -h | --help) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "install.sh: unknown option $1 (--version vX.Y.Z, --dir DIR)" >&2; exit 2 ;;
  esac
done

case "$(uname -s)" in
  Linux) os=linux ;; # WSL too
  Darwin) os=darwin ;;
  *) echo "install.sh: $(uname -s) is not supported (Linux, WSL or macOS)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "install.sh: CPU $(uname -m) is not supported (amd64 or arm64)" >&2; exit 1 ;;
esac

if command -v curl >/dev/null 2>&1; then
  proto='=https'; case "${SB_RELEASE_URL:-}" in file://*) proto='=file' ;; esac
  fetch() { curl -fsSL --proto "$proto" -o "$2" "$1"; }
  latest() { curl -fsSLI --proto '=https' -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest"; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -q -O "$2" "$1"; }
  latest() { wget -q -S --max-redirect=5 -O /dev/null "https://github.com/$repo/releases/latest" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tail -n 1 | tr -d '\r'; }
else
  echo "install.sh: curl or wget is required" >&2; exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then sha() { sha256sum "$1" | cut -d' ' -f1; }
else sha() { shasum -a 256 "$1" | cut -d' ' -f1; }; fi

if [ -z "$tag" ]; then
  tag=$(latest | sed -n 's#.*/releases/tag/##p')
  [ -n "$tag" ] || { echo "install.sh: no release found for $repo (or pass --version)" >&2; exit 1; }
fi
case "$tag" in v*) ;; *) tag=v$tag ;; esac
name=scranton-branch-herdr_${tag#v}_${os}_${arch}
# SB_RELEASE_URL: a mirror, or file:///path/dist to test a local build.
base=${SB_RELEASE_URL:-https://github.com/$repo/releases/download/$tag}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
echo "downloading $name.tar.gz ($tag)"
fetch "$base/$name.tar.gz" "$tmp/$name.tar.gz" || { echo "install.sh: no $name.tar.gz in release $tag" >&2; exit 1; }
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || { echo "install.sh: release $tag has no SHA256SUMS" >&2; exit 1; }
want=$(awk -v f="$name.tar.gz" '$2 == f || $2 == "*"f { print $1 }' "$tmp/SHA256SUMS")
got=$(sha "$tmp/$name.tar.gz")
[ -n "$want" ] && [ "$want" = "$got" ] || { echo "install.sh: checksum mismatch for $name.tar.gz (want ${want:-none}, got $got)" >&2; exit 1; }
echo "checksum ok"

mkdir -p "$tmp/x"
tar -xzf "$tmp/$name.tar.gz" -C "$tmp/x"
[ -x "$tmp/x/$name/bin/sb" ] || { echo "install.sh: the archive has no bin/sb" >&2; exit 1; }
mkdir -p "$(dirname "$dir")"
rm -rf "$dir.old"
[ ! -e "$dir" ] || mv "$dir" "$dir.old"
mv "$tmp/x/$name" "$dir"
"$dir/scripts/build.sh" --install

cat <<EOF

$("$dir/bin/sb" version 2>/dev/null || echo "sb $tag") is in $dir
Next:
  herdr plugin link "$dir"     # once; an update to the same folder needs no relink
  sb doctor
EOF
case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) [ -n "${SB_INSTALL:-}" ] || echo "  (put ~/.local/bin on your PATH)" ;; esac
