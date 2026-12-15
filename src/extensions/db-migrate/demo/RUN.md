# Running the demo

What a user would do: a terminal for Meko and the factory's CLI, and three UIs. First the sample
database that ships with the factory, alone in a fleet. Then three databases from a live SQL Server,
one easy, one medium and one hard, join the same fleet and start from what the first one taught. Nobody configures a target: every
fleet gets one Postgres cluster in Meko Cloud, with a database for each of its databases. The demo starts with this Meko **not linked** to Meko Cloud:
the first database is assessed, planned and translated, you read its translation, and only then,
when it waits to be tested on Postgres, do you link Meko Cloud (step 11). No recorded
answers: the factory answers its own agent tasks with your Claude Code CLI (headless `claude -p`),
and you make every decision.

Type the commands in a terminal that sourced `demo/env.sh`. In each UI step, **Where** is the exact
place to go and **Show** is what to point at.

| UI | Address | Layout |
|---|---|---|
| Factory | `http://127.0.0.1:17790/` | left rail: your projects and **New project**. A project's page has tabs: Overview · Fleet board · Review inbox · Rules · Context gaps · Agent tasks · Settings. Click a database on the fleet board for the **database page**: its seven stages in a row, each one a button that shows what that stage did |
| Meko | `http://127.0.0.1:17777/` (`meko ui` prints it) | left rail: Status · Extensions · Projects · **Datapacks** (click one for its tabs: Overview, Metrics, Conversations, Memories, Knowledge, Artifacts, Search, Gaps) |
| Meko Cloud | `https://cloud.mekodata.ai/` (your account) | **Datapacks** → a fleet's targets datapack (`db-migrate/<project>/targets/<fleet>`) → **Clusters**: the migration targets, their branches and endpoints |

With remote access (`DB_MIGRATE_ADDR`, `MEKO_ACCESS=remote` in `demo/README.md`) the first two are on this
machine's address instead, and Meko's is HTTPS with a self-signed certificate.

## The demo at a glance

One fleet learns as it grows. The sample teaches two rules; three databases from a live SQL Server
join the fleet, one easy, one medium and one hard; what the medium one teaches, with the sample's
rules, turns the hard one easy.

1. **Set up** (*Before you start*, steps 1–2). `demo/setup/up.sh` starts SQL Server, Meko (not
   linked to Meko Cloud) and the extension. `meko db-migrate reset` and `meko db-migrate project create acme`
   give a clean project whose policy lets headless `claude -p` answer agent tasks.
2. **Look around** (steps 3–5). The three UIs (nothing in Meko Cloud yet), the 57 built-in global
   rules, and the two sources: the sample database in the factory and a live SQL Server. Nobody
   configures a target.
3. **Submit the sample** (step 6). In the factory UI, submit the sample `subscriptions` as the
   first database of fleet sample. Nothing to provide.
4. **Assess, plan and translate, with no Meko Cloud** (steps 7–10). subscriptions is **medium**: 9
   of its 11 constructs have a built-in rule. The two misses, `EOMONTH` and a multi-statement
   table-valued function, become agent tasks that `claude -p` answers. Test waits for Meko Cloud.
5. **Link Meko Cloud** (step 11). `meko cloud-link`. Within seconds, with no restart, the factory
   makes the fleet's cluster and starts testing.
6. **Test and decide** (steps 12–14). `EOMONTH`'s translation passes its tests and becomes a
   private rule by itself. The function is new code, so it waits for you: you accept it, and it
   becomes a private rule too. The schema is applied.
7. **Promote what it taught** (step 15). Promote the 2 private rules to fleet sample.
8. **Three databases join the fleet** (step 16). From the live SQL Server: HRLite is **easy**,
   OrdersCore **medium** (its `EOMONTH` is already covered by the fleet rule), Fulfillment **hard**,
   so the factory holds it after plan.
9. **The medium one teaches** (steps 17–18). HRLite goes through every stage with nobody asked.
   OrdersCore's misses are learned by tests on its live values, but for its MERGE upsert procedure
   and its INSTEAD OF trigger, which you review. Promote its 6 rules to the fleet.
10. **Release the hard one** (step 19). Fulfillment is assessed again: every construct now has a
    fleet rule, so it is **easy**, and it goes through every stage with no review.

> **One gap you may see in the trace.** Meko Cloud refuses a message whose text reads like a SQL
> attack (HTTP 403), and a turn that quotes a translated procedure can read like one. The factory
> reports such a turn and carries on: the migration isn't affected, and the turn is missing from the
> Meko trace (the project's **Overview** → *Recent activity* shows *the review prompt #1 isn't in the
> Meko trace: … Forbidden*). The review itself, with its SQL, is in the factory's Review inbox as
> usual. It happens only for a datapack in Meko Cloud: a fleet submitted before the link keeps its
> datapack, and so its trace, on this computer.

## Before you start

**What the machine needs.** Linux x86-64 with Docker (for SQL Server), Go (the version in
`go.mod`), `jq`, `curl`, and a logged-in Claude Code CLI (`claude`), which answers the factory's
agent tasks. It must reach the internet: the target clusters are in Meko Cloud, and each admits
only this machine's public address (the factory finds it by asking `https://checkip.amazonaws.com`;
set `DB_MIGRATE_ALLOWED_CIDRS` on a machine behind a NAT pool or a proxy).

**What your Meko Cloud account needs.** 0.5 free Postgres cores, which is a free account's cap. A
fleet's cluster holds 0.25, and its test branch 0.25 more while its databases are tested. The demo
has one fleet, so it uses 0.5 at its peak. The core counts below are a free account's (0.5); a
bigger account shows its own cap.

**First time on a machine.** `demo/setup/up.sh` does all of it, and can be run again at any time:

1. It starts SQL Server in Docker with the sample databases.
2. It downloads Node 22 into `.tools/`, builds Meko from this checkout (`src/meko`) and starts it
   on its own port and data folder.
3. It builds the extension (`make install`), installs it into that Meko and starts it.
4. It says whether this Meko is linked to Meko Cloud. It needn't be: linking is step 11 of the demo.

**Start unlinked.** The demo shows what a new user sees: a Meko with no Meko Cloud account behind
it. `meko status` says the Cloud is not linked. To run the demo again on a Meko you linked before,
unlink it first (`meko cloud-link --off`; linking again asks you to sign in again), or run it
linked: steps 7 to 11 then show a database that never waits, and you skip step 11.

**After you change the extension.** Rebuild and restart it; nothing else needs to run again:

```bash
source demo/env.sh
make && meko db-migrate restart
```

**After you change Meko.** Rebuild in `../../meko` (`make build context_engine web_ui`) and run
`meko stop && meko start`.

This Meko is a source build, separate from an installed Meko on this host (`~/.meko`, port 7777),
which nothing here touches. `demo/env.sh` gives it its own data folder, `~/.meko-db-migrate-demo`
(`MEKO_HOME`), and its own ports: Meko 17777 (web UI, MCP and API), factory 17790. Run every
`meko`, `meko-cli` and `meko db-migrate` command from a shell that sourced `demo/env.sh`, which
sets `MEKO_HOME` to this Meko.

```bash
cd src/extensions/db-migrate   # in your meko checkout
demo/setup/up.sh               # idempotent: SQL Server, Meko and the extension
source demo/env.sh
```

Open the three UIs in three browser tabs.

---

## 1. Meko, and the extension installed

```bash
cd src/extensions/db-migrate
source demo/env.sh             # meko, meko-cli and me_db_migrate on PATH
meko status                    # Meko Local: web UI, Cloud: not linked, the context engine, its extensions
meko extension list            # DB Migrate: installed, running
meko-cli datapacks             # the factory's datapacks: db-migrate/<project>/* for each project, and db-migrate/translations/sqlserver
```

## 2. The factory's CLI: reset everything

```bash
meko db-migrate status
meko db-migrate reset --yes         # deletes every project: the target clusters the factory made, its datapacks in
                               # Meko (memories, conversations, artifacts, knowledge) and its queue. The
                               # built-in SQL Server translation rules, which projects share, are made again
meko db-migrate project create acme # the demo's project: a Meko project "acme" with its policy and context-gaps
                               # datapacks. With one project, no command below needs --project.
                               # It needs no Meko Cloud: unlinked, the project is on this computer
                               # Its policy is the default one: the factory answers agent tasks itself,
                               # up to 10 at once, with claude-opus-5-5

meko db-migrate label first-database   # KPIs are grouped by run label
meko db-migrate board; meko db-migrate rules | head
```

Headless means the factory runs your Claude Code CLI once per agent task: `claude -p` with no tools and
no MCP, in an empty folder, with your Claude Code login (no API key). The model is the task's hint:
`models.translate`, or `models.novel` for code whose pattern has no rule yet (both `claude-opus-5-5`
by default), so every task here is answered by Opus. A new project starts with this policy; change it
with `meko db-migrate policy set PATH VALUE` (each change is a new version of the project's run context in
Meko and applies within seconds), e.g. `agent_tasks.headless.enabled false` to answer every task from
your own agent sessions, or `agent_tasks.headless.max_concurrent` (default 10 `claude -p` at once).
Related: `agent_tasks.headless.daily_cap`
(default 200 answers a day; several full runs in a day can reach it, and tasks then stay open: raise it
with `meko db-migrate policy set agent_tasks.headless.daily_cap 1000`), `agent_tasks.headless.claim_after_seconds`
(default 0: claim at once).

## 3. The three UIs

- **Meko**. *Where:* left rail → **Extensions**. *Show:* DB Migrate, running → **Open**: the
  factory's own UI, served by Meko (`/ext/db-migrate/`). Then left rail → **Projects** → `acme`.
  *Show:* its folders `policy`, `fleets` and `context-gaps`, with `db-migrate/acme/policy` and
  `db-migrate/acme/context-gaps` filed in them and no fleet datapack yet. (`db-migrate/translations/sqlserver`, the
  rules every project shares, is in a project of its own.) They are on this computer: this Meko
  isn't linked.
- **Factory**. *Where:* the rail → **acme** → tab **Fleet board**. *Show:* empty, and the line at the
  top: *Meko isn't linked to Meko Cloud yet. You can submit databases now: they are assessed,
  planned and translated here. Testing a translation, and migrating the data, runs on Postgres in
  Meko Cloud and waits for the link.* That line is the whole target setup. Then tab
  **Settings** → *Policy*. *Show:* the `v1` chip (the default policy; each change you make is a new
  version in Meko); *Let a background agent answer agent tasks* is `true`; and under *The whole policy in
  effect*, `agent_tasks.headless.max_concurrent: 10` and `models.translate: claude-opus-5-5`.
- **Meko Cloud**. Nothing to show yet: nothing of this demo is there. (You don't need an account
  until step 11.)

## 4. The built-in rules

*Where:* Factory → acme → tab **Rules** → **All global rules**.
*Show:* 57 rules, scope **global**, written by **built in**: SQL Server types, functions and common patterns,
what every migration starts from. Click a signature (e.g. `type:money`) to open the rule itself. Back
on **This project**: *No learned rules yet* (no private or fleet rules).


## 5. The two sources

- **The sample database.** It ships with the factory: `subscriptions`, a small SQL Server database
  as schema files (`schema.sql`, `stats.json`). There is nothing to give the factory. It is schema
  only: its schema is migrated, and no rows are copied.
- **A live SQL Server.** Setup started it with the sample databases and made a read-only login:

```bash
echo "$DB_MIGRATE_MSSQL_DSN"           # sqlserver://db_migrate_reader:…@127.0.0.1:14333: you paste it in step 16
```

The factory keeps the connection in its local database and shows only the host anywhere else (UI,
trace, Meko). There is no second setting: nothing says where to migrate to. A fleet is a group of
databases that share what they learn.

## 6. Submit the first database: the sample

*Where:* Factory → acme → **Submit source databases** (top right). The project has no databases
yet, so the dialog opens with **The sample database** chosen and the fleet `sample` filled in.
*Show*, before you submit:
- **Source databases** → *The sample database*: `subscriptions`, its objects (2 tables, 1 view, 1
  function) and rows (from `stats.json`), and the folder that holds its files.
- the notice **Schema only**: the factory assesses, plans, translates, tests and applies its
  schema, and finishes there.
- **Target databases**: *Postgres in Meko Cloud. The factory makes one target database for each
  source database, so there is nothing to set up or choose here.*
- **In Meko**: a new datapack, `db-migrate/acme/fleet/sample`, for the fleet's rules and each migration's
  trail.

Click **Submit the sample database**. The fleet board opens. Meko isn't linked to Meko Cloud yet,
so the database is assessed, planned and translated now and waits at test until you link it.

## 7. The first database, with no Meko Cloud

*Where:* Factory → acme → tab **Fleet board** → the table **Fleet sample**, right after you submit.
*Show:*
- One row, subscriptions, with its stage bar (assess · plan · translate · test · apply · migrate ·
  verify; blue = running). The caption under the bar (`1 of 7 · assess`, `2 of 7 · plan`,
  `3 of 7 · translate`) shows the stage. Migrate and verify are dashed: *not for this database*
  (it is read from schema files).
- Nobody started anything, and nothing here touches Meko Cloud: assess reads the sample's files,
  plan is arithmetic, and translate writes the schema with no Postgres to run it on.

## 8. The assessment

*Where:* click the row → the database page → the stage **1 · Assess**. *Show:*
- the class chip in the header: **medium**
- **Assessment**: *9 of 11 constructs have a rule*, and why it is medium (the rule hit rate is
  between the medium and easy thresholds)
- **Objects**: every table and code object, a row each, with how it will be written: the tables
  from rules, the view `subs.vRenewalsThisMonth` by an agent (its `EOMONTH` has no rule yet), and
  the function `subs.fn_RenewalsDue` *by an agent, no rule yet; you review*
- unfold **Constructs without a rule**: `fn:eomonth` (*no rule: an agent writes and tests one*)
  and `function:multi_tvf:pattern=simple` (*no rule: an agent translates and tests it, then you
  review*)
- unfold **Constructs with a rule**: the *Rule from* column (`built in`)

Click **2 · Plan**. *Show:* the sizes (from the sample's `stats.json`), the copy estimate and the
effort. Plan is numbers only.

## 9. It translates by itself: agent tasks for the rule misses

*Where:* the same page: the stage row moves on to **3 · Translate**. Then Factory → acme → tab
**Agent tasks** (**In progress**, then **Answered**).
*Show:* three tasks: `create_ddl sqlserver:fn:eomonth` (the rule for the miss), then `implement
subs.vRenewalsThisMonth` and `implement subs.fn_RenewalsDue` (the two code objects that use it),
status `answered`, then `consumed`. Click one. *Show:* **answered by `headless:claude-opus-5-5`** (the
default `models.translate`), then **System**, **Prompt** (what the factory asked), **Response
schema** and **Answer** (what `claude -p` sent).

## 10. The translation, before anything is tested

*Where:* Factory → acme → tab **Fleet board**. *Show:* the line at the top: **1 database is
translated and ready to test.** subscriptions' row is amber: **translated**, **Test: waiting for
Meko Cloud**, and *Link Meko Cloud* under *Waiting for you*.

*Where:* click the row → **3 · Translate**. *Show:* the **Objects** table (*Status* is `not
tested yet` on every row), **Constructs without a rule** (what the agent drafted for `EOMONTH`),
and **Translated schema, not tested yet**: the whole schema (`schema.draft.pg.sql`), to read.

Nothing was saved as a rule and nobody was asked to review: the factory saves a rule once its test
passes, and asks for a review only with test results.

## 11. Link Meko Cloud: the one thing only you can do

Now the factory needs a Postgres to test on. Sign up or sign in to Meko Cloud and link this Meko:

```bash
source demo/env.sh
meko cloud-link                # sign in with your browser (or: echo "$KEY" | meko cloud-link)
meko status                    # the Cloud row says Linked
```

Or in the Meko UI: **Settings › Meko Cloud** (behind Meko, the factory's message has a **Link Meko
Cloud** button that opens it in a new tab). Your Meko Cloud account needs 0.5 free Postgres cores
(see *Before you start*).

*Where:* keep Factory → acme → tab **Fleet board** on screen while you link. *Show:* within seconds,
with nobody touching the factory and no restart:
- the top line becomes **Target: Meko Cloud Postgres · 0.25 of 0.5 cores in use**, and 0.5 while
  the test branch lives
- subscriptions' row goes blue: **testing** (`4 of 7 · test`)

*Where:* the database page → **Target database**. *Show:* *Type* Postgres in Meko Cloud, *Cluster*
`db-migrate-sample` (the fleet's, which every database of the fleet shares), its *Endpoint* and *Database*
`db_migrate_sample_subscriptions`. *Where:* Meko Cloud → **Datapacks** → `db-migrate/acme/targets/sample` →
**Clusters**. *Show:* the same cluster, which nobody created by hand, and while subscriptions is
testing, a throwaway branch `db-migrate-sample-…` with its own endpoint, which appears and goes.

## 12. Test: a rule learned by its tests

*Where:* the database page → **4 · Test**. *Show:* the **Objects** table with *Test result*,
*Attempts* and *Status*. Unfold **Rules learned and constructs without a rule**: `fn:eomonth`,
*tested and saved as a private rule*, with its evidence.
*Where:* Factory → **Rules**. *Show:* one **private** rule, written by **agent, tests pass**, from
`sample/subscriptions`. Click it. *Show:* its PostgreSQL, its tests,
`approved_by: policy:auto_apply_if_tests_pass`, and the evidence.

## 13. A miss that needs a person

*Where:* Factory → acme → tab **Fleet board**. *Show:* subscriptions' row is amber, **needs
review**, with **1 review** under *Waiting for you*. `subs.fn_RenewalsDue` passed its tests, but
it is new code, and new code never applies on its own (policy).

## 14. You approve the translation

*Where:* Factory → acme → tab **Review inbox** (**Open**) → `subs.fn_RenewalsDue`. *Show:* the
**Confidence** band, the notice **Tests on a test branch of the target (`db-migrate-…`): n / n tests
passed**, **T-SQL (source)** beside **PostgreSQL — proposed**, the **Notes**, and **Tests**.
Click **Accept**.
*Where:* **Rules**. *Show:* a second **private** rule, written by **a person, in review**, from
`sample/subscriptions`. subscriptions goes on by itself: test passes the compile gate, then apply,
and the chip says **schema applied**.

## 15. Promote what it taught

What the sample learned is private: a private rule applies only to the database that learned it.
Before more databases join the fleet, decide what the fleet keeps.

```bash
meko db-migrate label fleet
```

*Where:* tab **Rules** → card **Private** → **Promote 2 to fleet sample**. *Show:* both rules
change scope **private → fleet**: one learned by tests, one you accepted. A fleet rule applies to
every database of the fleet, and it keeps where it was learned (`sample/subscriptions`) and who
approved and promoted it.

## 16. Three databases join the fleet: easy, medium, hard

*Where:* Factory → acme → tab **Fleet board** → the table **Fleet sample** → **Open fleet** →
**Add source databases**. Choose **A live SQL Server** → *Connection string*: paste
`$DB_MIGRATE_MSSQL_DSN` (step 5) → **Test and list databases** → tick `HRLite`, `OrdersCore` and
`Fulfillment` → **Submit 3 source databases**.

*Show*, on the **Fleet board** once they are assessed:
- **hrlite: easy.** Every construct has a built-in rule.
- **orderscore: medium.** *Where:* its row → **1 · Assess**. *Show:* the green banner: *1 construct
  covered by fleet rules learned in sample/subscriptions*: `EOMONTH`, with *learned in
  sample/subscriptions · approved by tests (policy) · promoted by you*. Six constructs have no rule
  yet.
- **fulfillment: hard.** Fewer than 60% of its constructs have a rule, so the factory holds it after
  plan: its row says it waits for a person's release, which the board offers once the fleet's easy
  and medium databases are tested.

## 17. Easy and medium go first

- **hrlite** goes through all seven stages by itself: no agent task, no review. **6 · Migrate
  data** has the rows and seconds per table, and **7 · Verify** *n of n tables match*.
- **orderscore** has six misses. `RAISERROR`, `@@ROWCOUNT`, `SYSDATETIMEOFFSET()` and the
  `DATETIMEOFFSET` mapping are learned by tests, the type on OrdersCore's real values this time
  (**Rules** → their evidence says *round trip of n live values*). Its MERGE upsert procedure and
  its INSTEAD OF trigger are new code: **Review inbox** → accept both. Then it is applied, its data
  copied and verified.

## 18. Promote what the medium one taught

*Where:* tab **Rules** → card **Private** → **Promote 6 to fleet sample**. Fulfillment uses every
one of these constructs; a rule that stays private to orderscore would not help it.

```bash
meko db-migrate label release
```

## 19. Release the hard one

*Where:* **Fleet board** → fulfillment's row → **Release** (or `meko db-migrate release --fleet sample`).
*Show:* it is assessed again before it goes on: **1 · Assess** now says **easy**, every construct
covered by a fleet rule, two learned in sample/subscriptions and six in sample/orderscore, and
**Previous assessments** shows the hard one. Its procedure, trigger and function are written *by
an agent, following a rule*; no reviews; its data is copied and verified.

*Where:* a terminal: `meko db-migrate kpis`. *Show:* row `release`, **Prompts 0**, against
`first-database`'s and `fleet`'s.

---

## Notes

- **Decisions are yours.** You accept reviews and promote rules in the factory UI (or with
  `meko db-migrate review …` and `meko db-migrate promote …` in a terminal). The factory refuses them from an agent.
- **If nothing happens after you link**, look at `meko status` (the Cloud row) and the fleet board's
  top line. The factory asks Meko every few seconds; a database that still says *Test: waiting for
  Meko Cloud* a minute later is in the factory's log.
- A database showing amber "n tasks" is waiting for an answer; headless claims tasks within seconds, up to 10
  at a time. If one stays open, `claude -p` failed: the task carries the error (**Agent tasks** → the
  task), and the factory's log has it (`$MEKO_HOME/extensions/db-migrate/logs/`). Check `claude -p "hi"` works
  in a shell; the task is claimed again on the next try.
- Terminal views: `meko db-migrate board`, `meko db-migrate review`, `meko db-migrate tasks`,
  `meko db-migrate log sample/fulfillment`; `meko db-migrate retry sample/<name>` re-runs a failed stage.
- A real model's answers vary from run to run; a weak answer ends in the inbox, never on a target.
- **Cores.** The account's Postgres cores are shared by everything in it. Every fleet's cluster
  holds 0.25 for as long as it exists, and its test branch 0.25 while it lives (policy:
  `target.cluster_cores`, `sandbox.branch_cores`). `reset` deletes
  the factory's clusters with its datapacks. `sandbox.core_cap` (`meko db-migrate policy set`) is a project's own
  share for test branches. To free the cores after the demo, delete the fleet's cluster with its
  databases: tab **Settings** with fleet sample chosen, or `meko db-migrate delete-cluster --yes sample`.
- **If this machine's public address changes**, the clusters made before stop answering: an
  endpoint's allow-list can't be edited. Delete the cluster and run the migration again.
- The cluster passwords are derived from `$MEKO_HOME/extensions/db-migrate/secret`.
  Meko Cloud can't show a password again, so keep that file while the clusters matter.
