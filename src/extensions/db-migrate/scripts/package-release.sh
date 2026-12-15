#!/bin/sh
# Assemble a release tarball, which Meko installs and updates (meko extension install
# db-migrate, meko extension update db-migrate).
#
#   scripts/package-release.sh <version> <linux|darwin> <x64|arm64> <out-dir>
#
# Expects the UI to be built (make web: cmd/db-migrate/web/dist), which the binary embeds. The factory
# is pure Go (SQLite through modernc.org/sqlite, no cgo), so one machine cross-compiles every
# platform. Produces <out-dir>/db-migrate-<version>-<platform>-<arch>.tar.gz with:
#
#   db-migrate-<version>/
#     bin/me_db_migrate     the program Meko runs (meko db-migrate <command>), UI included
#     LICENSE
#     VERSION
set -eu

if [ $# -ne 4 ]; then
  echo "usage: $0 <version> <linux|darwin> <x64|arm64> <out-dir>" >&2
  exit 2
fi
version=$1
platform=$2
arch=$3
out_dir=$4

case $platform in
  linux|darwin) ;;
  *) echo "unsupported platform: $platform" >&2; exit 2 ;;
esac
case $arch in
  x64) goarch=amd64 ;;
  arm64) goarch=arm64 ;;
  *) echo "unsupported arch: $arch" >&2; exit 2 ;;
esac

repo=$(cd "$(dirname "$0")/.." && pwd)
[ -f "$repo/cmd/db-migrate/web/dist/index.html" ] || { echo "missing cmd/db-migrate/web/dist (run make web first)" >&2; exit 1; }

name="db-migrate-$version"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT INT TERM
root="$stage/$name"
mkdir -p "$root/bin"

# -trimpath: no build machine's paths in the binary.
(cd "$repo" && CGO_ENABLED=0 GOOS=$platform GOARCH=$goarch go build -trimpath \
  -ldflags "-s -w -X main.Version=$version" -o "$root/bin/me_db_migrate" ./cmd/db-migrate)
# The license covers the whole repo, so it sits at the root, above src/extensions.
cp "$repo/../../../LICENSE" "$root/LICENSE"
printf '%s\n' "$version" > "$root/VERSION"

mkdir -p "$out_dir"
tarball="$out_dir/$name-$platform-$arch.tar.gz"
# COPYFILE_DISABLE keeps macOS tar from adding ._ metadata files.
COPYFILE_DISABLE=1 tar -C "$stage" -czf "$tarball" "$name"
echo "$tarball"
