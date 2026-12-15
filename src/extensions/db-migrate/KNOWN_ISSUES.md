# Known issues

DB Migrate is a preview. These are the problems we know of and plan to fix. Each one says where it
is, what goes wrong, and the fix we plan. Remove an entry in the change that fixes it.

## Security

### MCP `migration_retry` doesn't escape the migration id

`migration_retry` (`cmd/db-migrate/mcp.go`) puts the raw migration id in
`/api/migrations/<id>/retry`, and the API client follows redirects. An id such as
`fleet/db/cancel#` reaches the cancel endpoint, and one with `..` can reach other endpoints through
a redirect. A migration name may hold `#`, `?` and spaces.

Fix: split the id into fleet and name, refuse an empty part or a second `/`, and escape each half
(as `migPath` does in `web/src/api.ts`); make the API client refuse redirects; make
`Factory.Cancel` a person's action only. Done when `migration_retry` with `fleet/db/cancel#` is
refused without a request, with a test.

## Reliability

### A fleet's cores can be counted twice

`AdmitCluster` (`internal/mf/cores.go`) keeps a fleet's reservation in `e.pending` until each of
its migrations has run test, so a fleet whose cluster exists is counted twice for a while. This
only admits fewer migrations than it could. It also reserves only the incoming fleet's branch
size, so with a per-fleet `sandbox.branch_cores` a fleet with larger branches can wait behind
smaller ones.

Fix: clear `e.pending[fleet]` once the fleet's cluster exists, and reserve the largest branch of
every pending or clustered fleet.

### The AMP client's retry loops can delete or duplicate work

In `internal/amp/amp.go`, `CreateBranch` looks for an endpoint made despite a timeout only when
there was no error, so a real timeout deletes the branch. `CreateCluster` stops polling right
after a successful create (a slow list then fails the stage, or sends a second
`amp_compute_create`) and keeps polling after a failed one.

Fix: `CreateCluster` polls until the cluster has an address, or 36 tries, whatever the create
returned; `CreateBranch` looks up the writer before it deletes. Test both with the fake AMP.

### Apply fails when it runs again

`applyScript` (`internal/stages/target.go`) commits the schema before DB Migrate saves the applied
file and the status. If something fails after the commit (a Meko upload error, a crash), the retry
runs `CREATE TABLE` again, gets "already exists", and opens a review that blames an accepted rule.

Fix: write a marker (such as `db_migrate_applied(sha)`) in the same transaction, and skip the script
when the marker matches.

### The orchestrator holds its lock during network calls, and two fields race

`cycleProject` (`internal/orchestrator/run.go`) holds `o.mu` while it calls Meko (`admitCluster`,
`LinkWait`), so `GET /api/status` and finishing stages wait while Meko is slow. `Env.RunLabel` and
`Tasks.Lease` are written and read from more than one goroutine without a lock.

Fix: admit and call `LinkWait` before taking `o.mu`, and check the block marks again under the
lock; make `RunLabel` atomic; pass the lease to `NextIn` instead of a shared field. Done when
`go test -race ./...` passes with a test that runs a cycle while Meko answers slowly.

### Shutdown closes the store before background work stops

`serve` closes the SQLite store while the orchestrator, the answer runner and stage workers can
still write. The next start recovers, but shutdown logs errors.

Fix: track them in a WaitGroup and wait, with a deadline, before `st.Close`.

## Rules

### Promote drops an edited rule

`Promote` (`internal/factory/factory.go`) keeps a rule that already exists at the target scope and
drops the promoted one, even when the promoted rule was edited and differs.

Fix: compare the rule bodies; when they differ, promote and supersede the older rule (or ask).

## Web UI

### No lint or tests

The web UI runs only a typecheck in CI. Present and Kode run `eslint` with
`eslint-plugin-react-hooks`, and `vitest`.

Fix: add `lint` and `test` scripts as Present has, and run both in the `db-migrate` CI job.

## In Meko

### Meko's call log keeps secret tool arguments

With "Keep call contents" on, Meko stores each MCP tool call's arguments as sent. `callContents`
(`src/meko/internal/memory/calls.go`) hides only keys that end in `_base64`, so a password that
DB Migrate passes to `amp_cluster_create` or `amp_compute_create` is kept and shown on the Calls page.

Fix (in Meko): store keys such as `password`, `secret`, `token`, `api_key`, and ones ending in
`_password` or `_token`, as `<redacted>`, with a test and a line in `src/meko/docs/api.md`.
