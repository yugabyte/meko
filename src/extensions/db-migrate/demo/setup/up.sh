#!/usr/bin/env bash
# Bring the whole demo environment up (idempotent):
#   1. SQL Server with the sample databases (read-only login db_migrate_reader)
#   2. Meko (a source build of this checkout's src/meko) and DB Migrate
#      extension (me_db_migrate, built from this folder; run as meko db-migrate)
# There is no target to set up: migrations go to Postgres in Meko Cloud. Nothing before the test
# stage needs it, so this Meko isn't linked here: you link it to your Meko Cloud account during the
# demo, when the first database waits at test (the last lines say how). Only you can sign in.
#
# This Meko is a source build with its own data folder and ports (demo/env.sh: MEKO_HOME,
# MEKO_PORT, DB_MIGRATE_PORT). An installed Meko on this host (~/.meko, port 7777) is never
# touched.
#
#   demo/setup/up.sh
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/../env.sh"
step() { printf '\n== %s\n' "$*"; }
die() { echo "up.sh: $*" >&2; exit 1; }

# Refuse to run against the default Meko: the commands must be the source builds and the data
# folder must not be the default Meko's.
[ -n "${MEKO_HOME:-}" ] || die "MEKO_HOME isn't set (demo/env.sh sets it)"
# canon is a folder with its links resolved, or the path as given when it doesn't exist yet
# (realpath -m is GNU's only).
canon() { if [ -d "$1" ]; then (cd "$1" && pwd -P); else printf '%s\n' "${1%/}"; fi; }
case "$(canon "$MEKO_HOME")" in
  "$(canon "$HOME/.meko")") die "MEKO_HOME is ~/.meko, the default Meko's data folder" ;;
esac
[ ${#MEKO_HOME} -le 48 ] || die "MEKO_HOME ($MEKO_HOME) is too long for its sockets: set DB_MIGRATE_MEKO_HOME to a path of 48 bytes or fewer"
for p in "$MEKO_PORT" "$DB_MIGRATE_PORT"; do
  [ "$p" != 7777 ] || die "port 7777 is the default Meko's; pick another in demo/env.sh"
done

step "SQL Server with the sample databases"
"$HERE/sqlserver-up.sh"

step "Meko"
# Node 22 for Meko's context engine and both UI builds, kept in .tools/ (the extension's Makefile looks there too).
[ -x "$DB_MIGRATE_NODE_DIR/bin/node" ] || sh "$DB_MIGRATE_REPO/scripts/release/fetch-node.sh" 22.18.0 "$DB_MIGRATE_ROOT/.tools" linux-x64
# meko itself every time (Go rebuilds only what changed, so a pulled change to Meko, such as its
# extension catalog, is never left out); its two Node builds only when they're missing.
if [ ! -f "$MEKO_SRC/context_engine/dist/main.js" ] || [ ! -f "$MEKO_SRC/web_ui/dist/index.html" ]; then
  (cd "$MEKO_SRC" && PATH="$DB_MIGRATE_NODE_DIR/bin:$PATH" make build context_engine web_ui)
else
  (cd "$MEKO_SRC" && make build >/dev/null)
fi
# The web UI's access: local (127.0.0.1 only) by default. MEKO_ACCESS=remote puts it on every
# address over HTTPS (self-signed) with no login: only on a network you trust.
[ "$(command -v meko)" = "$MEKO_SRC/bin/meko" ] || die "meko on PATH is $(command -v meko), not the source build"
if [ ! -f "$MEKO_HOME/web.toml" ]; then
  mkdir -p "$MEKO_HOME"; chmod 700 "$MEKO_HOME"
  printf '[web]\naccess = "%s"\n' "${MEKO_ACCESS:-local}" > "$MEKO_HOME/web.toml"
fi
# The embedding models (46 MB): copied from the default Meko's folder if it has them (read only),
# instead of downloading them again.
if [ ! -d "$MEKO_HOME/models" ] && [ -d "$HOME/.meko/models" ]; then cp -r "$HOME/.meko/models" "$MEKO_HOME/models"; fi
meko status >/dev/null 2>&1 || meko start
for _ in $(seq 1 60); do   # its rows go to stderr; read them whole (grep -q + pipefail would SIGPIPE meko)
  case "$(meko status 2>&1)" in *"Context engine"*ready*) break ;; esac; sleep 2
done

step "DB Migrate (meko db-migrate)"
(cd "$DB_MIGRATE_ROOT" && make install >/dev/null)
[ "$(command -v me_db_migrate)" = "$DB_MIGRATE_ROOT/bin/me_db_migrate" ] || die "me_db_migrate on PATH is $(command -v me_db_migrate), not the source build"
case "$(meko extension list 2>&1)" in *"DB Migrate"*running*) ;; *) meko extension install db-migrate -- --non-interactive ;; esac
meko db-migrate restart >/dev/null
meko db-migrate status

# This host's address: hostname -I is Linux's, ipconfig macOS's.
ip=$(hostname -I 2>/dev/null | awk '{print $1}') || true
[ -n "$ip" ] || ip=$(ipconfig getifaddr en0 2>/dev/null) || true
[ -n "$ip" ] || ip=127.0.0.1
cat <<EOF

Ready.
  Factory UI   http://${DB_MIGRATE_ADDR/0.0.0.0/$ip}/   (also /ext/db-migrate/ in the Meko UI)
  Meko UI      meko ui prints its link (port ${MEKO_PORT})
  Demo         demo/RUN.md
  Data folder  $MEKO_HOME   (an installed Meko in ~/.meko on port 7777 is separate and untouched)
EOF

# Migrations are tested in, and go to, Postgres in Meko Cloud. Nothing before the test stage needs
# it: this Meko is linked during the demo, when the first database waits there. Only you can sign in.
if [ "$(meko token --json 2>/dev/null | jq -r '.cloud.linked' 2>/dev/null)" = true ]; then
  echo "  Meko Cloud   linked"
else
  cat <<EOT
  Meko Cloud   not linked. Databases are assessed, planned and translated without it, and wait at
               test. Link it when the demo gets there (demo/RUN.md, step 11):
                 meko cloud-link        sign in with your browser (or pipe an API key in)
               or in the Meko UI: Settings › Meko Cloud. The factory goes on by itself.
EOT
fi
