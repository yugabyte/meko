#!/bin/sh
# Check a release tarball on this machine: it unpacks, says its version, passes its self-test (the
# UI embedded, SQLite working), and its server starts and serves Voyager's page on its socket, with
# a scratch Meko data folder. No Meko is needed: a meko on PATH runs the server through its _launch
# only if it knows voyager, else the server runs on its own.
#
#   scripts/smoke-release.sh <tarball> <version>
set -eu

if [ $# -ne 2 ]; then
  echo "usage: $0 <tarball> <version>" >&2
  exit 2
fi
tarball=$1
version=$2

# Short: the server's socket path has a length limit.
dir=$(mktemp -d /tmp/voyager-smoke.XXXXXX)
bin="$dir/voyager-$version/bin/me_voyager"
MEKO_HOME="$dir/meko"
export MEKO_HOME
# Its own port stays off, as for an installed factory: only the socket.
unset VOYAGER_ADDR
trap '"$bin" stop >/dev/null 2>&1 || true; rm -rf "$dir"' EXIT INT TERM

tar -xzf "$tarball" -C "$dir"
got=$("$bin" version --json)
case $got in
  *"\"version\":\"$version\""*) ;;
  *) echo "version --json said $got, not $version" >&2; exit 1 ;;
esac
"$bin" selftest >/dev/null
"$bin" start || { cat "$MEKO_HOME/extensions/voyager/logs/serve.out" >&2; exit 1; }
sock="$MEKO_HOME/extensions/voyager/run/server.sock"
page=$(curl -fsS --unix-socket "$sock" http://factory/)
case $page in
  *'<div id="root">'*) ;;
  *) echo "the page isn't the factory's UI" >&2; printf '%s\n' "$page" | head -5 >&2; exit 1 ;;
esac
"$bin" status >/dev/null
"$bin" stop
echo "voyager $version: ok"
