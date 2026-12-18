#!/usr/bin/env sh
# release.sh VERSION GOOS GOARCH [OUTDIR]: one release archive, as the
# release workflow (.github/workflows/release.yml) builds it.
#
#   scripts/release.sh v0.2.0 linux amd64          # -> dist/scranton-branch-herdr_0.2.0_linux_amd64.tar.gz
#
# The archive is a ready herdr plugin folder: herdr-plugin.toml (its version
# set to VERSION), bin/sb (static, CGO off, sb version prints VERSION),
# scripts/build.sh (which installs the prebuilt bin/sb instead of building),
# scripts/install.sh, README, LICENSE, NOTICE and docs. WSL uses the linux
# archives.
set -eu
[ $# -ge 3 ] || { echo "usage: $0 VERSION GOOS GOARCH [OUTDIR]" >&2; exit 2; }
tag=$1 goos=$2 goarch=$3
out=${4:-dist}
ver=${tag#v}
echo "$ver" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || { echo "release.sh: $tag is not a version such as v1.2.3 or v1.2.3-rc.1" >&2; exit 2; }
case "$goos/$goarch" in
  linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64) ;;
  *) echo "release.sh: $goos/$goarch is not a release target (linux|darwin, amd64|arm64)" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/.."
GO=${GO:-go}
case "$out" in /*) ;; *) out=$PWD/$out ;; esac
name=scranton-branch-herdr_${ver}_${goos}_${goarch}
stage=$out/$name
rm -rf "$stage" "$out/$name.tar.gz"
mkdir -p "$stage/bin" "$stage/scripts" "$stage/docs"

CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch "$GO" build -trimpath \
  -ldflags "-s -w -X main.version=$ver" -o "$stage/bin/sb" ./cmd/sb

sed "s/^version = \".*\"/version = \"$ver\"/" herdr-plugin.toml >"$stage/herdr-plugin.toml"
grep -q "^version = \"$ver\"$" "$stage/herdr-plugin.toml" || { echo "release.sh: no version line in herdr-plugin.toml" >&2; exit 1; }
cp scripts/build.sh scripts/install.sh "$stage/scripts/"
cp README.md LICENSE NOTICE "$stage/"
cp docs/*.md "$stage/docs/"
chmod 755 "$stage/bin/sb" "$stage/scripts/build.sh" "$stage/scripts/install.sh"

# Same bytes for the same commit: fixed owner, order and times (GNU tar,
# as on the release runner; any other tar still makes a valid archive).
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct 2>/dev/null || date +%s)}
if tar --version 2>/dev/null | grep -q 'GNU tar'; then
  tar -C "$out" --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" -cf - "$name" | gzip -n >"$out/$name.tar.gz"
else
  tar -C "$out" -cf - "$name" | gzip -n >"$out/$name.tar.gz"
fi
rm -rf "$stage"
echo "$out/$name.tar.gz"
