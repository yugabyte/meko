# DB Migrate

A Meko extension, run as `meko db-migrate`, that migrates SQL Server databases, one or a fleet of them, to
Postgres in Meko Cloud. Each migration goes through seven stages (assess, plan, translate, test, apply, migrate, verify),
simplest first within a slot budget. What the factory learns (tested translation rules, policy, traces)
lives in Meko datapacks, so each migration makes the next one cheaper: a construct that needed a
person's review once is translated with no prompt the next time it shows up.

**This is a preview,** with no stability promise. It runs beside Meko Local. Install it with
`meko extension install db-migrate`, or pick `db-migrate` at the end of a first Meko install. To try it end to end, follow the demo: [demo/README.md](demo/README.md). Meko needn't be
linked to Meko Cloud to start: databases are assessed, planned and translated without it, and
wait at test until it is.

## Where migrations go

Nobody configures a target. Each fleet gets one Postgres cluster in the Meko Cloud that Meko is
linked to, in a datapack for the fleet's targets, and each of its databases is a database in that
cluster. The factory makes the cluster when the fleet's first database reaches test. The factory holds no Meko Cloud credential: it asks Meko, which passes the request on.

- **Linking.** Link Meko in its Settings › Meko Cloud, or with `meko cloud-link`. Until then a
  database goes as far as translate, so its translation can be read, and waits at test. The board
  says how many are waiting. One link lets them all go on, with no restart.
- **Cores.** A fleet's cluster holds 0.25 of the account's Postgres cores, and its test branch 0.25
  more while its databases are tested (all of them on the one branch). So one fleet, with any
  number of databases, fits a free account's 0.5 cores; the standard tier's 2 hold seven. A fleet
  that doesn't fit waits, and the board says what it waits for. Policy sets both sizes
  (`target.cluster_cores`, `sandbox.branch_cores`); a cluster keeps the size it was made with. A
  fleet keeps its cluster until you delete it, with every database in it (Settings, with the
  fleet chosen, or `meko db-migrate delete-cluster --yes FLEET`).
- **Reaching the clusters.** Each endpoint admits only this computer's public address, which the
  factory finds by asking `https://checkip.amazonaws.com`. Set `DB_MIGRATE_ALLOWED_CIDRS` (comma-separated
  CIDRs, none broader than /24) for a host behind a NAT pool or a proxy. An endpoint's list can't
  be changed later: if the address changes, the clusters made before can't be reached any more.
- **Connecting yourself.** The migration's page shows it as a psql command to paste in a shell
  (**Show psql command**), and `meko db-migrate connection ID` prints the connection string. It includes the password, which the factory derives from the
  `secret` file in its folder; lose that file and the passwords are gone. No agent tool returns it.
- **Who can read it.** The factory's API has no login. It has no port of its own: it listens on a
  unix socket in its folder, and people reach it through Meko's web UI, at
  `/ext/db-migrate/`, which Meko's `[web] access` makes local (the default) or
  remote. `DB_MIGRATE_ADDR` gives it a port of its own too (the demo sets `127.0.0.1:17790`), which
  answers only requests addressed to `localhost`, `127.0.0.1` or `[::1]`. On either, a change must
  come from the factory's own pages (a request from another site's page is refused), and no other
  site may frame them.

## Where migrations come from

A database is submitted in one of three ways (the Submit dialog, `meko db-migrate submit`, or the
`migration_submit` MCP tool):

- **A live SQL Server.** The factory reads the schema over a read-only login, then copies and
  verifies the data. This is the only source that goes through all seven stages.
- **SQL schema files.** A folder for each database: `schema.sql` (required: the whole database,
  scripted by SSMS to one file) and `stats.json` (optional: rows and size per table, for the plan's
  estimates). A folder carries no rows, so the migration finishes once its schema is applied: the
  board shows it as "schema applied", with migrate and verify skipped. Without `stats.json` the
  plan says that size and copy time were not estimated.
- **The sample database.** `subscriptions`, a small SQL Server database that ships in the binary.
  The server writes it to `<factory home>/samples/subscriptions/` when it starts (by default
  `~/.meko/extensions/db-migrate/samples/subscriptions/`), with a README and
  `export_stats.sql`, the query that makes `stats.json` from your own database. Submit it with
  nothing to type: it is the dialog's first choice while a project has no databases, or
  `meko db-migrate submit --fleet sample --sample subscriptions`. It is schema files, so it finishes at apply.

Submit checks every item before it queues any: a fleet name that isn't valid, that another
project has, or that is too long for its project (a project's and a fleet's names together get 40
characters, so each fleet datapack's name fits Meko's 60), a missing saved connection, a folder with no `schema.sql`, a `schema.sql` with no
CREATE statements, or a `stats.json` that isn't valid JSON refuses the whole batch with a message
that names the problem. `schema.sql` and `stats.json` may be UTF-8, ANSI or UTF-16 with a
byte-order mark (SSMS's default "Unicode text"); the copy the factory keeps is UTF-8. A leading `~` is the factory server's home. The files are copied
into `<factory home>/sources/<fleet>/<name>/`, so the folder can be moved or edited afterwards.

Paths are the factory server's own: "folders on this computer" holds for Meko Local. A type
mapping the factory hasn't seen is tested on made-up values when there is no live source, so it
always comes to a person for review.

## Build and test

Needs Go (the version in `go.mod`) and Node 22 or newer.

```sh
make          # the UI, then bin/me_db_migrate with the UI embedded
make test     # go vet and go test
```

`go build ./cmd/db-migrate` alone works too: without the built UI the binary serves a placeholder
page.

## Install it

```sh
meko extension install db-migrate
```

Or pick `db-migrate` in "Choose your agentic experience", the last question of a first `meko install`.
Meko downloads the newest release for this computer (Linux x64 and arm64, macOS on Apple
silicon), checks it against its release key, puts it in
`<Meko's data folder>/extensions/db-migrate/app/`, and runs its `install`. Meko then
starts and stops it with `meko start` and `meko stop`, updates it (a version that fails to serve
three times is rolled back), and serves its UI at `/ext/db-migrate/`. People run it as `meko db-migrate <command>`: `meko db-migrate help`
lists the commands, and `meko db-migrate ui` prints where to open it. Its install checks for the
Claude Code CLI, offering Anthropic's installer when it's missing, starts it and prints that link.

It also needs a SQL Server to read from, the `claude` CLI if agent tasks are to be answered
headless, and, from the test stage on, Meko linked to Meko Cloud.

### From source

Meko uses a `me_db_migrate` it finds on `PATH` instead of a release: a build from this folder (`make`
writes `bin/me_db_migrate`). `demo/setup/up.sh` builds Meko from this checkout and the extension, and
starts both; with that Meko and this `bin/` on `PATH` (`source demo/env.sh`),
`meko extension install db-migrate` installs the build. A build from source isn't updated.

### Releases

`.github/workflows/db-migrate-release.yml` releases it on its own train, tagged
`db-migrate-v0.<date>.<n>`, when a push to main brings `db-migrate` feat, fix, perf or deps commits. `scripts/package-release.sh` cross-compiles one tarball per platform (the binary,
with the UI embedded) and `scripts/smoke-release.sh` checks one: it unpacks, says its version,
and serves the UI on its socket.

### Without Meko or Meko Cloud

`DB_MIGRATE_FAKE_MEKO=<file>` runs the server on an offline double of Meko, for working on the UI and
trying the whole flow on one computer:

- `DB_MIGRATE_FAKE_PG=host:port` stands one real Postgres behind every cluster the double "makes", so a
  database goes through all seven stages. It must take TLS connections and any password for the
  role `admin`.
- `<file>.link` holding `on` or `off` links and unlinks the double while the server runs, as a
  person links Meko.


## How it works

[docs/overview.md](docs/overview.md) is the short version, one picture and how each part works;
[docs/architecture.md](docs/architecture.md) shows the pieces and how they talk in more detail.
[KNOWN_ISSUES.md](KNOWN_ISSUES.md) lists the problems we know of in this preview, with the fix
planned for each.

| Folder | What's there |
|---|---|
| `cmd/db-migrate/` | The one binary: the daemon (`serve`), the person's CLI and the stdio MCP server (`mcp`). |
| `internal/` | The factory: the HTTP API, the orchestrator and stage workers, agent tasks and the headless answerer, the rule index, the SQLite store, the target provider (`target`, with its one implementation `amp`: Meko Cloud's Postgres through Meko's `amp_*` tools), and the clients for Meko and SQL Server. The T-SQL lexer, signatures, rules and prompts began in an earlier prototype. |
| `web/` | The UI (Vite and React), built into `cmd/db-migrate/web/dist`. |
| `testdata/` | One more SQL Server schema the tests read (the tests also read `demo/fleet`). |
| `demo/` | The demo: setup scripts, the sample SQL Server databases and the walkthrough (`demo/RUN.md`). |
