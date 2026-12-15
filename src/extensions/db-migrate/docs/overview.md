# DB Migrate: the overview

One Go binary, `me_db_migrate` (people run it as `meko db-migrate`), in three roles. Only the daemon holds state. The CLI and the MCP server
are thin clients of its API, and the daemon reaches Meko as an ordinary MCP client.

![The factory's pieces: people reach the db-migrate daemon through the UI, the CLI or meko db-migrate mcp; the daemon keeps its state in SQLite, calls Meko's MCP endpoint for datapacks and targets, reads SQL Server and writes to Postgres clusters in Meko Cloud](overview.svg)

Every client lands on the same HTTP API in the daemon, and the daemon alone touches SQLite, Meko,
the sources and the target. Nobody configures the target: the daemon asks Meko for a cluster, Meko
asks Meko Cloud, and only the SQL goes straight to the cluster.

In the diagram, green boxes are the factory's own parts, thin arrows are requests, blue arrows are
the daemon's calls into Meko, and the dashed arrow is Meko's extension lifecycle.
[architecture.md](architecture.md) has the same picture in more detail, with each stage and the
data each part keeps.

## How people use it

Three ways in: the web UI, the `db-migrate` CLI, and a Claude session that spawns `meko db-migrate mcp` over
stdio. `meko db-migrate mcp` is not a separate program: it is the same CLI, with a subcommand that speaks
MCP over stdin and stdout instead of printing to a terminal. Neither holds any logic. Each turns a
command or a tool call into a REST call on the daemon's HTTP API, over the unix socket, and prints
or returns the JSON it gets back.

## UI and backend

`meko db-migrate start` detaches `me_db_migrate serve`, which runs the API, the orchestrator and the answerer in
one process. The React UI is embedded in the binary, so there is no separate web server. It
listens on a unix socket because that is how Meko hosts an extension's UI: Meko's web listener
proxies `/ext/<name>/` to the socket the extension names.

## Where data lives

One SQLite file, `factory.db`, in the extension's folder inside Meko's data folder. It is separate
from Meko's own database: the two processes never open each other's files, and the factory reaches
Meko's data only through MCP calls. It holds the queue, stage state, reviews, agent tasks and the
rules index. Each rule is also written to a Meko datapack as a memory plus artifact, but lookups
read the table.

## How it talks to Meko

Over Meko's MCP endpoint, like any agent: JSON-RPC `tools/call` on loopback HTTP with Meko's
client token. Being an extension adds only two things: the lifecycle (Meko runs `meko db-migrate start`,
`stop` and `status`) and the UI proxy. There is no private API.

## Where migrations go

To Postgres in Meko Cloud: one cluster per fleet, in the fleet's targets datapack, with a database
in it for each migration. The user gives no target. The daemon holds no Meko Cloud credential: it
calls Meko's `amp_*` tools on the same `/mcp` endpoint, and a Meko linked to Meko Cloud passes them
on with its own key. An unlinked Meko has no such tools: databases are still submitted, assessed,
planned and translated, and wait at test, where the board says to link it.

## How it reaches a cluster

With a normal Postgres connection over TLS. Each endpoint is public but admits only this
computer's public address, which the daemon finds once per run (or takes from `DB_MIGRATE_ALLOWED_CIDRS`).
The password is derived from the `secret` file and the cluster's name, so none is stored; the UI
shows the connection string to a person on request, and no agent tool does.

## What limits it

The account's Postgres cores. A fleet's cluster holds 0.25, and its test branch, which the fleet's
test runs share, 0.25 more while it lives; policy can set other sizes. So a fleet of any size fits
a free account's 0.5 cores. A new fleet's cluster is made only when it fits with one test endpoint
to spare; otherwise its databases wait in the queue and the board says what they wait for. A
cluster stays until a person deletes it, with every database in it.
