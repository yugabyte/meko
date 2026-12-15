#!/usr/bin/env bash
# Start SQL Server 2022 in Docker ($MSSQL_NAME, 127.0.0.1:$MSSQL_PORT; db-migrate-mssql and 14333 by default) with the sample fleet loaded and seeded:
# every sample in demo/fleet except crm_legacy (CLR, linked server: an export only). The demo
# migrates three of them (demo/RUN.md); the others are there to try.
# Creates the read-only login the factory uses (db_migrate_reader). Idempotent: --reset drops and reloads.
#
#   demo/setup/sqlserver-up.sh [--reset]
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/../env.sh"
SAMPLES=$DB_MIGRATE_ROOT/demo/fleet
NAME=$MSSQL_NAME
SQLCMD=(docker exec -i "$NAME" /opt/mssql-tools18/bin/sqlcmd -S localhost -U sa -P "$MSSQL_SA_PASSWORD" -C -b -I)

if [ "${1:-}" = --reset ]; then docker rm -f "$NAME" >/dev/null 2>&1 || true; fi
if ! docker ps -q --filter "name=^${NAME}$" | grep -q .; then
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  docker run -d --name "$NAME" --hostname "$NAME" --network "$DB_MIGRATE_NET" -p 127.0.0.1:${MSSQL_PORT}:1433 \
    -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD="$MSSQL_SA_PASSWORD" -e MSSQL_PID=Developer \
    mcr.microsoft.com/mssql/server:2022-latest >/dev/null
fi
for _ in $(seq 1 60); do "${SQLCMD[@]}" -Q "select 1" >/dev/null 2>&1 && break; sleep 2; done
"${SQLCMD[@]}" -Q "select 1" >/dev/null

quiet() { local out; out=$("$@" 2>&1) || { echo "$out" >&2; return 1; }; }
load() { # load <dir>: schema.sql then seed.sql, skipped when the database exists
  local dir=$1 db
  db=$(sed -n 's/^USE \[\(.*\)\]/\1/p' "$dir/schema.sql" | head -1)
  if "${SQLCMD[@]}" -h -1 -Q "set nocount on; select name from sys.databases where name='$db'" | grep -q "$db"; then
    echo "sqlserver-up: $db already loaded"; return
  fi
  # Case-sensitive by default: the columns an export marks COLLATE ..._CI_AS are the case-insensitive ones.
  "${SQLCMD[@]}" -Q "create database [$db] collate Latin1_General_100_CS_AS" >/dev/null
  quiet "${SQLCMD[@]}" -d "$db" < "$dir/schema.sql"
  [ ! -f "$dir/seed.sql" ] || quiet "${SQLCMD[@]}" -d "$db" < "$dir/seed.sql"
  "${SQLCMD[@]}" -d "$db" -Q "if not exists (select 1 from sys.database_principals where name='db_migrate_reader')
      create user db_migrate_reader for login db_migrate_reader; alter role db_datareader add member db_migrate_reader;
      grant view definition to db_migrate_reader; grant view database state to db_migrate_reader;" >/dev/null
  echo "sqlserver-up: loaded $db"
}

"${SQLCMD[@]}" -Q "if not exists (select 1 from sys.server_principals where name='db_migrate_reader')
  create login db_migrate_reader with password='$MSSQL_READER_PASSWORD', check_policy=off" >/dev/null
for dir in "$SAMPLES"/*/; do
  case "$dir" in */crm_legacy/) continue ;; esac
  load "${dir%/}"
done
echo "sqlserver-up: SQL Server ready at 127.0.0.1:${MSSQL_PORT} (read-only login db_migrate_reader)"
