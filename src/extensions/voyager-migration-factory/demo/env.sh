# Shared settings for the demo scripts. Source it: . demo/env.sh (from the extension's folder,
# src/extensions/voyager-migration-factory in the meko repo).
MF_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)   # the extension's folder
export MF_ROOT
MF_REPO=$(cd "$MF_ROOT/../../.." && pwd)                    # the meko checkout it is in
export MF_REPO
export MF_NET=${MF_NET:-mf-net}                             # docker network for SQL Server
export MSSQL_NAME=${MSSQL_NAME:-mf-mssql}                   # SQL Server's container
export MSSQL_PORT=${MSSQL_PORT:-14333}
# The local SQL Server's passwords: made-up defaults for a container on 127.0.0.1. Set your own.
export MSSQL_SA_PASSWORD=${MSSQL_SA_PASSWORD:-MfDemo#2026}
export MSSQL_READER_PASSWORD=${MSSQL_READER_PASSWORD:-MfReader#2026}
export MF_NODE_DIR=$MF_ROOT/.tools/node-v22.18.0-linux-x64
export MEKO_NODE=$MF_NODE_DIR/bin/node                     # Meko's context engine needs Node 22.13 or newer
export MEKO_SRC=$MF_REPO/src/meko
export MF_EXT_SRC=$MF_ROOT
# The source builds first: meko and meko-cli from this checkout, me_voyager from the extension's own
# bin/ (nothing of this build is linked into ~/.local/bin, which an installed Meko uses).
export PATH=$MEKO_SRC/bin:$MF_ROOT/bin:$HOME/.local/bin:$PATH

# This Meko is a source build, kept apart from an installed Meko on this host (~/.meko, port 7777):
# its own data folder and its own ports. MEKO_HOME selects everything else (pid and port files,
# sockets, token, certificates, the extension registry, the factory's folder). Unix sockets live
# under it, and a socket's path can't be longer than about 103 bytes (the factory's is MEKO_HOME
# plus 52), so it is a short path in the home folder. MF_MEKO_HOME picks another.
export MEKO_HOME=${MF_MEKO_HOME:-$HOME/.meko-vmf-demo}
export MEKO_PORT=${MEKO_PORT:-17777}                 # Meko's one port: web UI, /ext/voyager-migration-factory/, MCP and API
export MEKO_URL=http://127.0.0.1:${MEKO_PORT}/mcp    # what the factory talks to
export MEKO_UPDATE_CHANNEL=off                       # a source build: no update checks
export MEKO_CALL_HOME=false                          # no usage stats from a source build
export MF_PORT=${MF_PORT:-17790}                     # the factory's own UI/API
# An installed Meko's variables, if the shell has them, must not leak into this one's commands.
unset MEKO_MCP_URL MEKO_API_KEY MEKO_TOKEN
docker network inspect "$MF_NET" >/dev/null 2>&1 || docker network create "$MF_NET" >/dev/null

# The connection the demo submits with: the source's read-only login. There is no target to
# configure: migrations go to Postgres in the Meko Cloud this Meko is linked to.
export MF_MSSQL_DSN="sqlserver://mf_reader:$(jq -rn --arg p "$MSSQL_READER_PASSWORD" '$p|@uri')@127.0.0.1:${MSSQL_PORT}"
# The factory's own UI/API port. Installed, the factory has none: Meko's web UI is its one way in.
# The demo turns it on, on 127.0.0.1 (this computer only). MF_ADDR=0.0.0.0:$MF_PORT lets the demo
# be watched from another computer, but anyone who can reach that address can read a migrated
# database's connection string, password included.
export MF_ADDR=${MF_ADDR:-127.0.0.1:${MF_PORT}}
