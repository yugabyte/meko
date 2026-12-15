# AGENTS.md: DB Migrate

Guide for coding agents working on **DB Migrate** (`me_db_migrate`, run as `meko db-migrate`), the
Meko extension that migrates SQL Server databases to Postgres in Meko Cloud. It is a preview.
The repo's own rules are in the root [AGENTS.md](../../../AGENTS.md); what it does is in
[README.md](README.md), and how it is built in [docs/overview.md](docs/overview.md) and
[docs/architecture.md](docs/architecture.md). Run the commands below from
`src/extensions/db-migrate`.

## Commands

```sh
make          # the UI (web/, Vite and React) into cmd/db-migrate/web/dist, then bin/me_db_migrate with it embedded
make test     # go vet ./... && go test ./...: run before every commit
```

Needs Go (the version in `go.mod`) and Node 22 or newer. The tests need no network, Meko, Docker
or SQL Server: they run on the offline double of Meko in `internal/meko/fake.go` and
`fake_amp.go`. A few opt-in tests use a live database and skip without one: `DB_MIGRATE_TEST_PG` (a
Postgres URL) for the scratch tests, `DB_MIGRATE_MSSQL_DSN` and `DB_MIGRATE_FLEET_DIR` for live extraction.
`go build ./cmd/db-migrate` works without the UI build (it serves a placeholder page).
The demo (`demo/README.md`) runs it end to end against a Meko built from this checkout.
`scripts/package-release.sh` and `scripts/smoke-release.sh` make and check a release tarball
(`.github/workflows/db-migrate-release.yml` runs them: `meko db-migrate` is a Managed extension, which
Meko installs and updates from those releases).

## Invariants

- **One binary, one stateful process.** `me_db_migrate serve` alone opens `factory.db` and talks to Meko,
  SQL Server and the targets. The CLI and `meko db-migrate mcp` are thin clients of its HTTP API and differ
  only in the actor they send (`person:` or `agent:`); person-only actions (review decisions,
  promote, policy, deleting a cluster) are refused to agents.
- **Meko only through MCP.** The factory calls Meko's `/mcp` with the client token, like any agent.
  The target (`internal/target`, one implementation in `internal/amp`) is reached through Meko's
  `amp_*` tools, so the factory holds no Meko Cloud credential.
- **No model call outside an agent task.** Stage workers do deterministic work; anything that needs
  a model is an agent task, answered by headless `claude -p` or an agent session over `meko db-migrate mcp`.
- **Nothing in this folder names an internal system, host or person** (the root AGENTS.md's rules
  for a public repo). User-facing text says "Postgres in Meko Cloud".

## Docs to keep current

`README.md` (what it does, sources, targets, build), `docs/overview.md` and `docs/overview.svg`
(the picture), `docs/architecture.md` (the parts in detail), and `demo/README.md` and
`demo/RUN.md` when a step of the demo changes. `KNOWN_ISSUES.md`: remove an entry in the change
that fixes it, and add one for a problem found and left for later.
