# Voyager Migration Factory: the demo

The factory (`meko voyager`) migrates SQL Server databases, one or a fleet of them, to Postgres in Meko
Cloud: assess → plan → translate → test → apply → migrate → verify. What it learns (tested
translation rules, policy, traces, context requests) lives in Meko datapacks, so every migration
makes the next one cheaper.

The demo has one fleet that learns as it grows. Its first database, the sample `subscriptions`,
teaches two rules. Then three databases from a live SQL Server join the fleet: HRLite (easy),
OrdersCore (medium) and Fulfillment (hard, so the factory holds it). What OrdersCore teaches, with
the sample's rules, makes Fulfillment easy when you release it. Same binary, more context in Meko
at each step.

Nobody configures a target. Each fleet gets one Postgres cluster in the Meko Cloud this Meko is
linked to, with a database in it for each of the fleet's databases, and the factory makes it. The
demo starts with Meko not linked: the first database is assessed, planned and translated, its
translation can be read, and it waits at test. You link Meko Cloud then, once, and everything after
goes on by itself.

## What you need

- Linux x86-64 with Docker (for SQL Server), Go (the version in `../go.mod`), `jq` and `curl`.
- A logged-in Claude Code CLI (`claude`): the factory runs it headless (`claude -p`) to answer its
  agent tasks.
- A Meko Cloud account with 0.5 free Postgres cores, which is a free account's cap. You link it
  during the demo, not before.
- Internet access: the target clusters are in Meko Cloud, and each admits only this machine's
  public address.

## What runs where

| Piece | Where | Started by |
|---|---|---|
| Source: SQL Server 2022 with the sample databases, read-only login `mf_reader` | Docker container `mf-mssql`, `127.0.0.1:14333` | `setup/sqlserver-up.sh` |
| Meko Local, built from this checkout | port 17777 (web UI, MCP and API), data folder `~/.meko-vmf-demo`; apart from an installed Meko in `~/.meko` on 7777 | `meko start`; you link it to Meko Cloud during the demo (`meko cloud-link`) |
| **Voyager Migration Factory** (`me_voyager`, run as `meko voyager`) | `/ext/voyager-migration-factory/` in the Meko UI, and its own port for the demo, `http://127.0.0.1:17790/` | `meko extension install voyager-migration-factory` |
| Targets: one Postgres cluster per fleet with a database per migration, and a throwaway branch of it for tests | Meko Cloud, in the fleet's targets datapack, `vmf/<project>/targets/<fleet>` (its **Clusters** page) | the factory, at test |

`env.sh` sets every port, folder and password above; set the variable first to pick another
(`MEKO_PORT`, `MF_PORT`, `MSSQL_PORT`, `MSSQL_NAME`, `MF_MEKO_HOME`, `MSSQL_SA_PASSWORD`,
`MSSQL_READER_PASSWORD`). Everything listens on this computer only. To watch the demo from another
computer, set `MF_ADDR=0.0.0.0:17790` and `MEKO_ACCESS=remote` before setup, only on a network you
trust: neither has a login, and the factory shows a migrated database's connection string,
password included.

The sample databases are in `fleet/` (`schema.sql`, `stats.json` and deterministic seed data in
`seed.sql`); the factory's tests read them too. The demo uses hr_lite, orders_core and fulfillment;
the others are loaded too, to try, except crm_legacy (an export with CLR and a linked server),
which is only in `fleet/`. The sample, `subscriptions`, is built into the factory
(`../internal/samples/subscriptions`).

## Run it

From the extension's folder (`src/extensions/voyager-migration-factory`):

```bash
demo/setup/up.sh        # idempotent; a few minutes the first time (it builds Meko), seconds after
source demo/env.sh
```

Then follow **[RUN.md](RUN.md)**: its first section, *The demo at a glance*, has the steps in short.
A terminal and the three UIs (the factory, Meko and Meko Cloud) are all it takes.

## Useful commands

`meko voyager board` · `wait` · `tasks` · `review` · `log sample/subscriptions` (the Meko trace) · `rules` ·
`policy --fleet sample` · `gaps report` · `kpis` · `connection ID` (a migrated database's connection
string) · `delete-cluster --yes FLEET` · `reset --yes` (deletes every project, with the clusters
the factory made).

## Take it down

```bash
source demo/env.sh
meko voyager reset --yes          # the factory's clusters in Meko Cloud, its datapacks and its queue
meko stop
docker rm -f "$MSSQL_NAME"
rm -rf "$MEKO_HOME"          # this Meko's data folder
```
