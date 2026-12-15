# DB Migrate: how the pieces talk

One Go binary, `me_db_migrate` (people run it as `meko db-migrate`), in three roles. Only the daemon holds state. The CLI and the MCP server
are thin clients of its API, and the daemon reaches Meko as an ordinary MCP client.

```mermaid
flowchart LR
  subgraph users["Who uses it"]
    browser["Person, browser<br/>the factory UI"]
    cli["Person, terminal<br/>meko db-migrate review, promote, ..."]
    session["Claude Code session"]
    mcp["meko db-migrate mcp<br/>stdio MCP server, 8 tools"]
  end

  subgraph meko["Meko Local (meko serve), linked to Meko Cloud from the test stage on"]
    web["Web listener<br/>proxies /ext/&lt;name&gt;/"]
    endpoint["/mcp endpoint<br/>the same tools any agent gets,<br/>Meko Cloud's amp_* tools among them"]
    packs[("Datapacks<br/>memories, artifacts, turns")]
  end

  subgraph daemon["me_db_migrate serve, the factory daemon"]
    api["HTTP API on a unix socket<br/>run/server.sock<br/>serves the embedded UI, pushes live updates"]
    client["Meko client<br/>internal/meko"]
    orch["Orchestrator and stage workers<br/>assess, plan, translate, test, apply, migrate, verify"]
    tasks["Agent tasks and headless answerer"]
  end

  subgraph home["Extension home: &lt;meko home&gt;/extensions/db-migrate/"]
    db[("factory.db (SQLite)<br/>queue, stage runs, objects, reviews,<br/>agent tasks, search log, events,<br/>rules index: exact signature to rule")]
    env["secret (0600): derives each cluster's password<br/>sources/ out/ logs/"]
  end

  subgraph outside["Outside systems"]
    mssql[("SQL Server sources")]
    cloud["Meko Cloud<br/>datapacks and Postgres"]
    amp[("Postgres clusters in Meko Cloud<br/>one per fleet, and its test branch")]
    claude["claude -p<br/>headless, no tools, no MCP"]
  end

  browser -->|"/ext/db-migrate/"| web
  web -->|"reverse proxy to the socket"| api
  cli -->|"HTTP over the socket, actor person:&lt;user&gt;"| api
  session -->|"spawns, stdio"| mcp
  mcp -->|"HTTP over the socket, actor agent:&lt;name&gt;"| api
  meko -.->|"lifecycle: meko db-migrate start, stop, status"| daemon
  client ==>|"MCP tools/call: JSON-RPC over loopback HTTP, Meko's client token"| endpoint
  endpoint ==> packs
  orch -->|"read-only login"| mssql
  endpoint ==>|"passes amp_* calls on, with its own cloud key"| cloud
  cloud -->|"makes and removes"| amp
  orch -->|"SQL over TLS, from an allow-listed address"| amp
  tasks -->|"one run per task"| claude
  daemon <-->|"only the daemon opens it"| home
```

Every client lands on the same HTTP API in the daemon, and the daemon alone touches SQLite, Meko,
the sources and the target. The target has no API of its own in this picture: the daemon asks Meko
for clusters and branches, and only the SQL goes straight to them. Solid arrows are requests, thick arrows are the daemon's calls into
Meko, and the dashed arrow is Meko's extension lifecycle.

## How people use it

There are three ways in: the web UI, the `meko db-migrate` CLI, and a Claude session that spawns
`meko db-migrate mcp` over stdio. The MCP server and the CLI hold no logic: each forwards the call to the
daemon's HTTP API. They differ only in the actor they send (`person:<user>` or `agent:<name>`),
which the daemon uses to refuse an agent the actions only a person may take: deciding a review,
promoting a rule, releasing a held migration, reading a database's connection string, deleting a
target cluster or a project and changing policy.

## Projects

Work is organized in projects. A project is one migration effort: its source databases, the policy
they run under and what the factory learns from them. Under a project are fleets, and a fleet is
a group of source databases that learn from each other. There is nothing below a fleet. A fleet's
name is unique in the factory, so a migration's id stays `fleet/name`.

A project is also a project in Meko, named "DB Migrate <project>", with four folders that hold its
datapacks. The prefix keeps a Meko project the user named `<project>` from being taken for it, or
deleted with it: the factory deletes only Meko projects it named.

| Meko folder | Datapack | Holds | Made |
|---|---|---|---|
| `policy` | `db-migrate/<project>/policy` | the run context and plan estimators, as versions | with the project |
| `fleets` | `db-migrate/<project>/fleet/<fleet>` | the fleet's rules and each migration's trail | with the fleet's first database |
| `targets` | `db-migrate/<project>/targets/<fleet>` | the fleet's target cluster | when the fleet's first database reaches test |
| `context-gaps` | `db-migrate/<project>/context-gaps` | context requests and the operations log | with the project |

The global translation rules are not a project's. They live in one datapack per source database
type (`db-migrate/translations/sqlserver`), filed in a Meko project of its own, "DB Migrate translations",
because a datapack sits in one Meko project at most and every project reads them. The UI doesn't
show that project: a user sees "global" rules.

- **Names.** A Meko project doesn't namespace datapack names, which are unique across Meko, so
  the `db-migrate/<project>/` prefix stays (and `DB_MIGRATE_PACK_PREFIX` in front of it, for test isolation).
  Every datapack the extension makes starts with `db-migrate/`, which is how `db-migrate reset` finds
  them. No project may be called `translations`: it would own `db-migrate/translations/`, where the
  global rules live, and deleting it would delete them.
- **Name lengths.** Meko takes datapack names of 60 characters at most. Project and fleet names are
  2 to 30 characters each, so a project's own datapacks always fit, but the longest name a fleet
  gets, `db-migrate/<project>/targets/<fleet>`, leaves the two names 40 characters together. Submit
  refuses a new fleet name that doesn't fit before it stores or copies anything
  (`Env.CheckFleetFits`), and says how long a fleet name can be in that project. Test branches,
  `db-migrate-<tag>-<ms>`, keep 37 characters of their tag, so they are at most 62 characters.
- **A Meko without projects.** The project tools (`project_create`, `project_add_datapack`, ...)
  are missing on some deployments. The factory then makes the same datapacks unfiled, and
  everything else works the same.
- **Policy and scheduling are a project's.** The orchestrator runs one pass per project with that
  project's run context: its worker slots, its ordering, how far its pipeline goes, who answers
  its agent tasks. A fleet can override settings for itself. What projects share is the account's
  Postgres cores.
- **Source connections.** A connection string a project submitted with is kept for it in
  `factory.db`, so the next submission, or an agent, can name it (`saved:NAME`) without the
  password. It never goes to Meko.
- **Deleting a project** deletes its target clusters, its datapacks with everything in them, its
  Meko project and its queue. Rules it promoted to global stay. Only datapacks this account owns
  are used or deleted: one shared with it is never the factory's, whatever its name.
- **Meko Cloud.** A project and its fleets need no link to Meko Cloud. Unlinked, their datapacks
  are on this computer, and a datapack made before the link stays there after it. Meko Cloud makes
  a cluster only in a datapack it holds, so a fleet's cluster has a datapack of its own, made
  when the fleet's first database reaches test. Test needs the link, so that datapack is always in
  Meko Cloud. Every fleet has one, whether Meko was linked before or after it was made: one layout.
  After the link the board recommends moving the earlier datapacks with Meko's Cloud Sync, when
  this Meko has it. Nothing waits on that.
- **Two Meko projects.** A project made before the link has its Meko project on this computer.
  Datapacks made after the link are filed in a Meko project of the same name ("DB Migrate <project>")
  in Meko Cloud, which the factory makes then. Deleting the project deletes the one Meko's tools
  reach at that moment.

## UI and backend

`meko db-migrate start` detaches `me_db_migrate serve`, which runs the API, the orchestrator and the answerer in
one process. The React UI is embedded in the binary, so there is no separate web server. The
daemon listens on a unix socket because that is how Meko hosts an extension's UI: Meko's web
listener proxies `/ext/<name>/` to the socket the extension names. Every response refuses framing
and every `/api/` response is `no-store`; a request that changes something (any method but GET and
HEAD) is refused when its `Origin` or `Sec-Fetch-Site` says another site sent it (Meko passes the
browser's on), and the `DB_MIGRATE_ADDR` port refuses a `Host` that isn't a loopback name. An `/api/`
path no route takes is a JSON 404.

## What runs in the daemon

- **The orchestrator** reads each project's run context (its policy) every cycle and admits its
  migrations, simplest first, within that project's slot budget.
- **Stage workers** do only deterministic work: parsing, signatures, exact rule lookups, applying
  rule templates, DDL, the data copy and verification. They never call a model themselves.
- **Agent tasks** are everything that needs a model: drafting a translation for a construct no
  rule covers, for one. A task can be answered by a Claude session over the MCP server or by the
  headless answerer, which runs `claude -p` per task. Whoever answers, the worker tests the answer
  before it is used, and the trace records who answered. The headless answerer always runs the
  `claude` on this computer, without the factory's `MEKO_TOKEN` and `MEKO_URL`, and the provider
  answerer reads its key only from an `ANTHROPIC_*` variable: a project's policy is shared through
  Meko, so it names no program and no other variable. A task an answerer gives back unanswered (a
  missing or signed-out `claude`, a refused key) waits before anyone can claim it again, 10 s
  doubling up to 5 minutes; after 8 tries it is failed with the last error, which the Tasks page
  shows, and its database fails with it until a person retries it.

## Where data lives

One SQLite file, `factory.db`, in the extension's folder inside Meko's data folder. It is separate
from Meko's own database: the two processes never open each other's files, and the factory reaches
Meko's data only through MCP calls. It holds the queue, stage state, reviews, agent tasks and the
rules index, and the source logins, so it and its `-wal` and `-shm` files are owner-only (0600),
like the socket in `run/`. Each rule is also written to a Meko datapack as a memory plus an artifact, which keeps
it visible and promotable there, but lookups read the table: a rule is found by its exact
signature, which a semantic search can't promise among many similar rules.

## The stages

A database goes through seven stages, the same whether or not Meko is linked to Meko Cloud:

| Stage | What it does | Needs |
|---|---|---|
| assess | reads the schema, looks up a rule for every construct, classes it easy, medium or hard | the source |
| plan | estimates sizes, copy time and effort | nothing |
| translate | writes the whole PostgreSQL schema: tables from rules, an agent's draft for each construct no rule covers and each code object | agents |
| test | makes the fleet's target cluster if it has none and the database in it, runs every object on a branch of it, saves the rules that pass, opens reviews, compiles the schema | Meko Cloud, cores, agents |
| apply | applies the tested schema to the target | Meko Cloud |
| migrate | copies the data | Meko Cloud, a live source |
| verify | compares source and target | Meko Cloud, a live source |

- **Translate writes, test proves.** Translate has no Postgres. It asks the agent each question
  once and keeps the answer as a draft. It saves no rule and opens no review: a rule is saved only
  once its test passes, and a person is asked to review only what comes with test results.
- **A draft is test's first answer.** An agent task is found by its model, system prompt and
  prompt. Test asks the same questions, so it gets translate's answers back without a new task,
  and files one only for a retry after a failed test. That holds while both stages say the same
  about the target: the list of extensions in the prompts is the one the factory last read from a
  cluster (kept in its settings), or the one Meko Cloud's Postgres ships with.
- **Drafts are per database.** Two databases of a fleet that meet the same unknown construct before
  either is tested each draft it. The second one starts from a rule only once the first one's
  test saved it.
- **What each stage wrote is kept.** Translate leaves `translate.json` and `schema.draft.pg.sql`,
  test `test.json` and `schema.pg.sql` (which apply reads), with one row per table and code
  object in both, so the database page shows an object in translate and then in test.

## Schema files and the sample

A database read from schema files (origin `export`: no source connection) has no rows. Migrate
and verify need live rows, so for such a database the migration finishes at apply.

- **No new status.** It stays `APPLIED`. "Finished" is derived: `VERIFIED`, or `APPLIED` from
  files (`factory.Finished`). The board row carries `finished`, its migrate and verify pips are
  `skipped` from the start, and fleet and project summaries count it in `finished`. A separate
  status was rejected: it would touch the orchestrator, the KPIs, `meko db-migrate wait` and every status
  switch for a difference that only the display needs. The orchestrator still skips migrate and
  verify for a migration with no live source (`orchestrator/run.go`), as before.
- **One input shape.** Submit copies `schema.sql` (and `stats.json`, if any) into
  `sources/<fleet>/<name>/`, the folder where live extraction writes its own two files. Every later
  stage reads that copy, so a folder moved or edited after submit can't break plan or translate.
- **Checked at submit.** `stages.CheckSubmit` resolves the folder (a sample's, or the person's
  with `~` expanded) and reads it, and `Factory.Submit` checks every item before it queues any.
- **stats.json is optional.** `loadStats` returns nil when the file is absent, and plan marks the
  sizes and copy time `size_not_estimated`.
- **The sample** (`internal/samples`) is `subscriptions` embedded with `go:embed`. `serve` writes
  it to `samples/subscriptions/` and writes a file again when it differs from the binary's (a
  person's own files there are left alone). `GET /api/samples` describes it for the Submit dialog,
  and `SubmitReq.Sample` names it. Its `stats.json` describes a database of 1,204 rows and 80 KB.
  It is medium on purpose: the built-in rules cover all of it but `EOMONTH` (learned when its
  tests pass) and a multi-statement table-valued function (a person reviews it), which the demo
  promotes to the fleet. The demo's live databases (`demo/fleet`) are also what the tests read.

## Waiting for Meko Cloud

Nothing before test needs Meko Cloud, so a project is made and databases are submitted, assessed,
planned and translated on an unlinked Meko. The link is a precondition of test, checked where
cores are: the orchestrator starts test only while Meko is linked (and, for a fleet whose cluster
isn't made yet, while it fits the account's cores). Until then the database rests at `TRANSLATED` with
why in `waiting_for`, and the board counts the ones waiting.

- **One link releases them all.** The orchestrator looks every few seconds whether the link
  changed. When it has, it says so in an event, which starts a cycle and refreshes the pages: the
  waiting databases start test within seconds, with no restart.
- **A lost link is a wait.** Apply, migrate and verify start only while Meko is linked. A stage
  from test on that stops while Meko isn't linked goes back to where it started and waits with the
  same reason; it isn't marked failed.
- **Only a person links.** Linking is Meko's own page (Settings › Meko Cloud) or `meko cloud-link`.
  The factory's pages link there, and its MCP server tells an agent to pass the message on.

## Where migrations go

Every fleet has one Postgres cluster in Meko Cloud, in its fleet's targets datapack, and
every migration of the fleet lands in a database of its own in it. The user gives no target and
can't choose one. In code the target is an interface, `target.Provider` (clusters, test branches,
the compute budget), with one implementation, `amp`, so another kind of target can be added
without touching the stages.

- **No credential.** `amp` calls Meko's `amp_*` tools on the same `/mcp` endpoint as everything
  else. A Meko linked to Meko Cloud passes them on with its own key. An unlinked Meko has no such
  tools, which is why test waits for the link.
- **Clusters.** The test stage of a fleet's first database makes the cluster (`db-migrate-<fleet>`), with
  a public endpoint that admits only the factory's address. Databases of the fleet that reach test
  at the same time take turns, so it is made once; each records the cluster in its own row. The
  password is derived from the factory's `secret` file and the cluster's name, so none is stored,
  and the fleet's databases share the one `admin` login. A database submitted again keeps the
  cluster and gets a new, empty database.
- **Databases.** Each migration gets an empty database, `db_migrate_<fleet>_<name>`. Two names of a fleet
  can come to the same database name (`sales-eu` and `sales_eu`): the second one gets 8 characters
  of its id's hash at the end, so test never drops another migration's database.
- **The test branch.** Tests run on a copy-on-write branch of the cluster with its own endpoint.
  A fleet has one at a time: the first test run makes it (about a minute), the runs that come
  while it lives join it, and the last one out drops it. Each run works in scratch databases named
  after its own database, so runs don't see each other. Branches a stopped factory left behind
  are dropped the first time the fleet tests again, not after `sandbox.branch_ttl_minutes`: on a
  small account they hold the only cores there are to test on. A branch whose delete failed is
  dropped the same way, by the next run.
- **Cores.** The factory asks for each endpoint's size: `target.cluster_cores` for a cluster and
  `sandbox.branch_cores` for a test branch, 0.25 each unless policy says otherwise. So a fleet
  takes 0.5 cores while it is tested and 0.25 after, whatever the number of its databases, and a
  free account's 0.5 cores hold one fleet. Two limits apply: `sandbox.core_cap` (the factory's
  share for test branches) and the account's own budget, which also counts the clusters. A new
  fleet's cluster is admitted only when it fits with one test endpoint to spare, so the clusters
  can never take every core and leave nothing to test on. Admission counts by fleet, not by
  cluster name (fleets `sales_eu` and `sales-eu` both have a cluster called `db-migrate-sales-eu`, each in
  its own datapack), and with the fleet's own policy. A fleet that doesn't fit waits at test, and
  the board says why and which clusters hold the cores. A cluster keeps the size it was made
  with.
- **Cleanup.** A cluster stays until a person deletes it, or its project. Deleting it is the
  fleet's action (Settings with the fleet chosen, or `meko db-migrate delete-cluster --yes FLEET`; no MCP
  tool): it takes every database of the fleet, is refused while one of them runs a stage, and none starts
  one until the delete is over. A
  migration that hadn't finished goes back to translated, and test makes the fleet a new cluster.
  `meko db-migrate reset` deletes them all.
- **Clusters made per migration.** Before this layout each migration had a cluster of its own
  (`db-migrate-<fleet>-<name>`). Such a migration keeps it, and the fleet's delete removes it too.

## How it talks to Meko

Over Meko's MCP endpoint, like any agent: JSON-RPC `tools/call` on loopback HTTP with Meko's client
token. Being an extension adds only two things: the lifecycle (Meko runs `meko db-migrate start`, `stop`
and `status`) and the UI proxy. There is no private API.

Meko's endpoint does not route an extension's tools, so a Claude session that works with the
factory has two MCP servers configured side by side: `meko db-migrate mcp` and Meko's own.
