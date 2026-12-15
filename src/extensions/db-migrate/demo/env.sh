# Shared settings for the demo scripts. Source it: . demo/env.sh (from the extension's folder,
# src/extensions/voyager in the meko repo).
VOYAGER_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd) # the extension's folder
export VOYAGER_ROOT
VOYAGER_REPO=$(cd "$VOYAGER_ROOT/../../.." && pwd)   # the meko checkout it is in
export VOYAGER_REPO
export VOYAGER_NET=${VOYAGER_NET:-voyager-net}       # docker network for SQL Server
export MSSQL_NAME=${MSSQL_NAME:-voyager-mssql}       # SQL Server's container
export MSSQL_PORT=${MSSQL_PORT:-14333}
# The local SQL Server's passwords: made-up defaults for a container on 127.0.0.1. Set your own.
export MSSQL_SA_PASSWORD=${MSSQL_SA_PASSWORD:-MfDemo#2026}
export MSSQL_READER_PASSWORD=${MSSQL_READER_PASSWORD:-MfReader#2026}
export VOYAGER_NODE_DIR=$VOYAGER_ROOT/.tools/node-v22.18.0-linux-x64
export MEKO_NODE=$VOYAGER_NODE_DIR/bin/node          # Meko's context engine needs Node 22.13 or newer
export MEKO_SRC=$VOYAGER_REPO/src/meko
export VOYAGER_EXT_SRC=$VOYAGER_ROOT
# The source builds first: meko and meko-cli from this checkout, me_voyager from the extension's own
# bin/ (nothing of this build is linked into ~/.local/bin, which an installed Meko uses).
export PATH=$MEKO_SRC/bin:$VOYAGER_ROOT/bin:$HOME/.local/bin:$PATH

# This Meko is a source build, kept apart from an installed Meko on this host (~/.meko, port 7777):
# its own data folder and its own ports. MEKO_HOME selects everything else (pid and port files,
# sockets, token, certificates, the extension registry, the factory's folder). Unix sockets live
# under it, and a socket's path can't be longer than about 103 bytes (the factory's is MEKO_HOME
# plus 35), so it is a short path in the home folder. VOYAGER_MEKO_HOME picks another.
export MEKO_HOME=${VOYAGER_MEKO_HOME:-$HOME/.meko-voyager-demo}
export MEKO_PORT=${MEKO_PORT:-17777}                 # Meko's one port: web UI, /ext/voyager/, MCP and API
export MEKO_URL=http://127.0.0.1:${MEKO_PORT}/mcp    # what the factory talks to
export MEKO_UPDATE_CHANNEL=off                       # a source build: no update checks
export MEKO_CALL_HOME=false                          # no usage stats from a source build
export VOYAGER_PORT=${VOYAGER_PORT:-17790}           # the factory's own UI/API
# An installed Meko's variables, if the shell has them, must not leak into this one's commands.
unset MEKO_MCP_URL MEKO_API_KEY MEKO_TOKEN
docker network inspect "$VOYAGER_NET" >/dev/null 2>&1 || docker network create "$VOYAGER_NET" >/dev/null

# The connection the demo submits with: the source's read-only login. There is no target to
# configure: migrations go to Postgres in the Meko Cloud this Meko is linked to.
export VOYAGER_MSSQL_DSN="sqlserver://voyager_reader:$(jq -rn --arg p "$MSSQL_READER_PASSWORD" '$p|@uri')@127.0.0.1:${MSSQL_PORT}"
# The factory's own UI/API port. Installed, the factory has none: Meko's web UI is its one way in.
# The demo turns it on, on 127.0.0.1 (this computer only). VOYAGER_ADDR=0.0.0.0:$VOYAGER_PORT lets the
# demo be watched from another computer, but anyone who can reach that address can read a migrated
# database's connection string, password included.
export VOYAGER_ADDR=${VOYAGER_ADDR:-127.0.0.1:${VOYAGER_PORT}}
