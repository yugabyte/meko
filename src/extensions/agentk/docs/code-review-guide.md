# Code review with Meko and Kode

Set up AI code review on your own machine, run it on your branches and other people's pull
requests, and teach it what your codebase needs. This guide is for people and for the coding agents
that work for them: every step is a command you can run, with a check that tells you it worked.

> **Names.** Kode is the app that runs the reviews. Earlier posts and builds call it **AgentK**
> (`agentk`, `agent-k-local`, `me_koder`). It is the same product. Use the current names in this
> guide: `meko extension install kode`, `meko kode …` and `meko cloud-link`.

## Contents

1. [What you get](#1-what-you-get)
2. [Before you start](#2-before-you-start)
3. [Install](#3-install)
4. [Run your first review from the terminal](#4-run-your-first-review-from-the-terminal)
5. [Run reviews in the Kode app](#5-run-reviews-in-the-kode-app)
6. [Review someone else's pull request](#6-review-someone-elses-pull-request)
7. [Choose and tune the review agents](#7-choose-and-tune-the-review-agents)
8. [Teach the review your codebase](#8-teach-the-review-your-codebase)
9. [Share with your team](#9-share-with-your-team)
10. [Runbook for coding agents](#10-runbook-for-coding-agents)
11. [What stays on your machine, and what setup changes](#11-what-stays-on-your-machine-and-what-setup-changes)
12. [Troubleshooting](#12-troubleshooting)
13. [Command reference](#13-command-reference)

---

## 1. What you get

[Meko](https://github.com/yugabyte/meko) is an open-source (Apache-2.0) context engine. It keeps
memories, knowledge files and past conversations in **datapacks** that agents can search. Kode is a
Meko extension that runs coding agents (Claude Code, OpenCode or Kiro CLI) in parallel sessions, and
includes a code review. Everything runs on your machine.

There are three ways to use the review, from simplest to fullest:

| Way | What it is | Needs |
|---|---|---|
| **Terminal review** | `meko kode review` reviews the change in the folder you run it in and prints the findings. No session, no server. It only reports; you or your agent fix what it finds. | Meko, Kode, Claude Code |
| **Kode app review** | Kode reviews a task's change before its PR opens, or on demand. You triage the findings in the browser, then Kode fixes the ones you keep. | Meko, Kode, a coding agent, `gh` |
| **Review a PR** | Kode checks out someone else's PR, summarises it, shows the author's design from Meko, and answers your questions. It posts to GitHub only when you tell it to. | The same, plus read access to the repo |

How the review works:

- **Several specialist passes** each read the change from a different angle. The default strategy,
  Sagittarius 3.0, runs five: a guide pass, a diff pass, a dependents pass, a history pass and a
  claims pass.
- **A scorer** rates each candidate finding, and weak ones are dropped.
- **Meko context.** If your repo lists Meko datapacks, the passes search them. A finding that a
  stored team "gotcha" caught is marked **Caught with Meko**.
- **A summary line** such as `me_kode_review:2 blockers,1 major addressed;Sagittarius3.0` goes in the
  PR description, so reviewers can see how the review went. The line lists only what was kept: findings
  you dismissed are not counted.

## 2. Before you start

| Need | Details | Check |
|---|---|---|
| Operating system | Linux (x64 or arm64), or macOS 14 or newer on Apple Silicon. Windows and Intel Macs are not supported. | `uname -sm` |
| A coding agent | **Claude Code** is required for the terminal review. The Kode app also supports OpenCode 2.0.0+ and Kiro CLI 2.32+. | `claude --version` |
| Claude Code signed in | The review runs your own Claude Code, so it uses your plan or API key. | Run `claude` once and confirm it does not ask you to sign in. |
| `git` and `curl` | Setup offers to install them if they are missing. | `git --version` |
| GitHub CLI (`gh`) | Optional for the terminal review, except with `--pr` or `--issue`. The Kode app needs it for PRs. | `gh auth status` |
| A repo to review | A git checkout with a branch that differs from its base branch. | `git status` |

You do **not** need a Meko Cloud account to run reviews. Meko Cloud is for sharing datapacks with
your team (see [section 9](#9-share-with-your-team)).

## 3. Install

### 3.1 Install Meko

```sh
curl -fsSL https://mekodata.ai/install.sh | sh
```

If the installer adds `~/.local/bin` to your `PATH`, open a new terminal before the next step. The
terminal the installer ran in keeps its old `PATH`.

Check:

```sh
meko status          # the server is running, and prints its links
meko-cli --help      # lists Meko's context commands
```

### 3.2 Connect your coding agent to Meko

This adds Meko's MCP server (named `meko`) to your agent for all projects, so the agent can search
and save context.

```sh
meko agent list              # the agents on this computer, and whether each reaches Meko
meko agent connect claude    # or: codex, kiro, opencode, cursor
```

Check: `meko agent list` shows your agent as connected. For any other MCP client, `meko agent connect`
with no argument prints the MCP URL and the token to use (Streamable HTTP, header
`Authorization: Bearer <token>`).

### 3.3 Install Kode

```sh
meko extension install kode
```

Setup downloads Kode's newest release, checks it, and unpacks it into Meko's data folder
(`~/.meko/extensions/kode`). Then it:

- offers to install anything missing (git, curl, and a coding agent if none is present, asking
  which). To pick the agent yourself: `meko extension install kode -- --agent claude` (or `opencode`
  or `kiro`);
- offers to set up Meko for each agent, **asking first**;
- prints the address to open, for example `https://<host>:7777/ext/kode/`.

`gh` is not installed by default. The first time something needs it (Open PR, Review a PR), Kode shows
a dialog that installs it without root and signs it in. To install it with everything else, add
`-- --install-deps`.

Check:

```sh
meko kode status     # "Kode <version> is running", plus the web UI's address
meko kode ui         # opens Kode in your browser (prints the URL over SSH)
```

Notes:

- **Over SSH on a devserver**, Meko serves HTTPS with a self-signed certificate. Click through the
  browser's warning once.
- **On a Mac**, install while logged in to the desktop. Claude Code keeps its login in the Keychain.
- **Updates** install on their own. `meko update` installs them now.
- **Access.** Kode has no login of its own. With Meko's remote access (the default over SSH), anyone
  who can reach port 7777 can open Kode and its terminals. Choose local-only access, or restrict the
  port, anywhere that is not acceptable (`meko ui stop` turns the web UI off).

## 4. Run your first review from the terminal

Go to a checkout with a change on a branch, and run:

```sh
cd path/to/your/repo
git switch my-feature-branch
meko kode review
```

What it does:

- Finds the base branch automatically (`--base`, else the PR's base, else the branch's recorded merge
  base, else `upstream/HEAD`, `origin/HEAD`, `main` or `master`).
- Reviews everything from where your branch left the base to your working tree, **including
  uncommitted and untracked files**.
- Prints the findings, worst first, then one summary line, and exits.

A review typically runs several Claude Code calls (each step is its own `claude -p` process, with a
20-minute limit per step), so allow a few minutes and expect it to use tokens from your Claude plan.

### 4.1 Give it more context

| Flag | Use it to |
|---|---|
| `--pr <number\|owner/name#n\|url>` | Give the reviewer the PR's title and description to check the change against (read with `gh`). |
| `--description "<text>"` | The same, as text, when there is no PR yet. Use either `--pr` or `--description`, not both. |
| `--issue <n\|owner/name#n\|url>` | Link an issue the change is meant to solve. Repeat for several. |
| `--base <branch>` | Override the base branch it detects. |
| `--prior <file>` | Tell it what earlier runs found and what came of each (see [4.3](#43-the-fix-and-run-again-loop)). |

### 4.2 Choose depth, strategy and models

| Flag | Meaning |
|---|---|
| `--strategy sirius-1.0\|sagittarius-3.0\|sagittarius-3.0-xhigh` | See [section 7](#7-choose-and-tune-the-review-agents). `off` runs the default. |
| `--depth 1-5` | Sweeps per review. Each later sweep is told what the earlier ones found and looks elsewhere. Costs more. |
| `--model [<tier>=]<model>` | A model for the large tier, or `<tier>=<model>` for `large`, `mid` or `small`. Repeat once per tier. |
| `--out-dir <dir>` | Keep the whole run: every step's transcript, and what it read. The folder must be new or empty and outside the repo. |
| `--json` | Print the result as JSON for scripts and agents. |

Example, a deeper review on a stronger setting:

```sh
meko kode review --pr 482 --issue 455 --strategy sagittarius-3.0-xhigh --depth 2
```

### 4.3 The fix-and-run-again loop

The terminal review **only reports**. It makes one round, writes no fixes and posts nothing. The loop
is:

1. Run `meko kode review`.
2. Fix each finding, or decide to decline it.
3. Write what happened to a JSON file and run again with `--prior`, so the reviewer checks those
   findings instead of raising them again.
4. When the last run is clean, copy its `me_kode_review:` line into the PR description.

The `--prior` file is an array of rounds:

```json
[
  {
    "round": 1,
    "findings": [
      {
        "file": "src/payments/refund.go",
        "line": 88,
        "severity": "major",
        "comment": "Refund is issued before the ledger write commits.",
        "outcome": { "status": "fixed", "note": "Moved the refund after commit." }
      },
      {
        "file": "src/payments/refund.go",
        "line": 140,
        "severity": "minor",
        "comment": "Variable name shadows the import.",
        "outcome": { "status": "declined", "note": "Matches the package's style." }
      }
    ]
  }
]
```

`outcome.status` is `fixed` or `declined`. A finding may also carry `"dismissed": true` and a `note`.
A file that does not parse stops the review before anything is recorded, and says which round and
finding is wrong.

### 4.4 Read the result

stdout lists each kept finding with its comment (and **Caught with Meko** with the gotchas it credits),
the passes' notes, and a final line with the counts or `LGTM`, the time taken, and the cost Claude Code
reports. After a complete review it asks you to put the `me_kode_review:` line in the PR description
**exactly as written, on a line of its own**, once each finding is fixed or declined.

Exit codes (use them in scripts):

| Code | Meaning |
|---|---|
| `0` | The review finished. |
| `2` | The review finished, but a pass did not report. It went on without it, so treat it as partial. It prints no `me_kode_review:` line. |
| `1` | It could not review: bad options, not a git folder, Claude Code missing or signed out, no base, a `--pr` that `gh` cannot read, an unreadable `--prior`, or Ctrl+C. |

`--json` prints `{ repo, branch, base, head, strategy, depth, models, files, counts, findings: [{ key,
file, line, severity, comment, confidence, passes, credits }], notes, issues, passes, scoring,
seconds, costUsd, reviewLine, reviewLineAsk }`. `reviewLine` is the line for the PR description and
`reviewLineAsk` is the instruction that goes with it, so an agent that reads only the JSON is asked
too. Both are `null` when there is no line.

Severities: **blocker** (breaks an invariant, loses work, or opens a security hole), **major** (wrong
behaviour users will hit), **minor** (clarity, style, small gaps).

## 5. Run reviews in the Kode app

Open Kode (`meko kode ui`) and use the app when you want the review woven into a task: parallel
sessions, a design stage, triage of findings, and a PR at the end.

### 5.1 Open a project

1. **Open project**, then pick a repo from your repos folder (`~/code` by default; change it in Kode's
   settings or `[repos] roots` in `config.toml`). Each project gets its own Meko datapack.
2. Make sure `claude` and `gh auth status` are both signed in.

### 5.2 Review a change you already have

1. **New session**, then **Advanced**, then **Work on: Existing branch** (or **Pull request**).
2. Give it a name and a first prompt that stops it from starting work, for example:
   *"Don't change anything yet, I'm going to run code review."*
3. In the session, open **⋯ › Run code review**. (From the command palette, `⌘K`: *Run the code review
   of …*.)
4. The findings open next to the terminal. For each one, click its `file:line` to see the line in the
   Changes panel. **Add a note** or **Dismiss** the ones you disagree with.
5. Press **Send N to Kode**. The agent fixes the rest.

A review you run yourself sends its fix prompt to the task but does **not** open a PR.

### 5.3 Review as part of a new task

Start a **Design** session (the default). Kode takes the task from design to a merged PR with a gate
you approve at each step. Before the PR opens, it has the task write the PR title and description,
reviews the change, shows you the findings, fixes the ones you keep, and puts the `me_kode_review:`
line in the PR. **Run to merge** passes every gate by itself, and the review never waits on you then.

Other starting points: **Explore** (questions and experiments) and **Code** (small fixes, straight to
code).

> **Shortcut.** Open the command palette (`⌘K` on a Mac; the app shows the shortcut for your system) and
> type it in plain words, for example *"start a design task in payments to add retries to the
> uploader"*, or paste a GitHub issue link.

### 5.4 The demo

A new install opens on the **Kode tour**. Level 1 runs the review twice on a small demo repo: first
with an empty gotchas datapack, then after Kode adds the team's gotchas, when it catches a trap that
the code alone does not show. Take it to see what Meko context changes. Start it any time from
**Take the Kode tour** on the empty screen.

## 6. Review someone else's pull request

In Kode:

1. Paste the PR link into `⌘K`, or pick **Review a PR** in **New session**.
2. Kode fetches the PR's head into a review branch, summarises what it does and why, shows the
   author's design from Meko when the PR description has a `meko_design:` line, and waits.
3. Ask it questions (explain code, trace a path, check a suspicion, draft a comment in your words).

Kode **assists; you review.** It lists no problems and gives no verdict on its own, commits and pushes
nothing, and posts to GitHub only when you ask. A review you post goes out as one GitHub review with
your comments inline.

To get automated findings on someone's PR, use the terminal review on a checkout of it:

```sh
gh pr checkout 482
meko kode review --pr 482
```

**Public repositories.** Anyone can open a PR on a public repo, so a review of one runs **without the
repo's own configuration**: Claude Code loads only your user settings, not the PR's `.claude/`
settings, hooks, status line or `.mcp.json` servers, and the repo's `MEKO.md` datapacks are not used.

## 7. Choose and tune the review agents

### 7.1 Strategies

| `strategy` | What runs | Cost and fit |
|---|---|---|
| `sirius-1.0` | One large-model pass whose instructions cover all five angles. No scoring: every candidate goes to validation. | Quickest and cheapest. Good for small changes. |
| `sagittarius-3.0` (default) | Five passes (guide, diff, dependents, history, claims) plus a small-model scorer per candidate. | The balanced default. |
| `sagittarius-3.0-xhigh` | The same, with the four large passes at `xhigh` effort. | About twice the cost, and finds more, most of them minor. Claude Code only. |
| `off` | No review before a PR. | In the app, **Run code review** still runs the default. |

### 7.2 Settings

| Setting | Default | Meaning |
|---|---|---|
| `strategy` | `sagittarius-3.0` | Which of the above runs. |
| `depth` | `1` | Sweeps per round, 1 to 5. More than one makes a deep review. |
| `rounds` | `0` | Re-reviews after Kode fixes the findings, 0 to 5, before the PR opens. A review that finds nothing ends it early. App only. |
| `check` | `true` | Wait for you to add notes or dismiss findings before they go to the task. App only. Run to merge never waits. |

Set them in three places. A value left out falls through to the next level:

1. **Globally:** Kode's **Settings › Code review**, or `config.toml`.
2. **Per project:** the project's settings.
3. **Per session:** the New session dialog's **Advanced**, or the session's **⋯** menu.

```toml
# ~/.meko/extensions/kode/config.toml
[code_review]
strategy = "sagittarius-3.0"
depth = 2        # run each review up to twice
rounds = 1       # review again once after Kode fixes the findings
check = true     # you triage before findings go to the task
```

`meko kode review` reads `strategy` and `depth` from the same place. `--strategy` and `--depth`
override them. It does not use `rounds` or `check`.

### 7.3 Models

Each pass runs on a tier: `large`, `mid` or `small`. On Claude Code the tiers map to `opus`,
`sonnet` and `haiku`. On OpenCode and Kiro the tiers are empty, which runs each step on the
session's own model, because their model ids depend on your providers and plans. To pin a model:

```toml
[code_review.models.opencode]
large = "anthropic/…"
small = "anthropic/…"
```

For the terminal review, use `--model` instead: `--model opus`, or `--model small=haiku`.

## 8. Teach the review your codebase

The review reads what your repo says about itself. Two files and one datapack make it far more
useful.

### 8.1 `REVIEW.md`: what reviewers should check

Put a `REVIEW.md` at the repo root, and more in subfolders. For each changed file, the review reads
the `REVIEW.md` in the root and in every ancestor folder of that file. Write it as a checklist, and
order findings by severity:

```markdown
# REVIEW.md

Order findings by severity: **blocker** (breaks an invariant, loses work, or opens a
security hole), **major** (wrong behaviour users will hit), **minor** (clarity, style).

## Money
- [ ] Amounts are integers in minor units. Nothing uses float for money.
- [ ] A refund is issued only after its ledger write commits.

## Security
- [ ] No secret, token or customer data in code, logs, tests or the PR description.
- [ ] Request bodies are type-checked before use. A wrong type is a 4xx, never a 500.
```

Keep it specific to your repo. Rules a reviewer could not check from the diff do not help.

### 8.2 `MEKO.md`: which datapacks hold context

A `MEKO.md` lists the Meko datapacks that hold context for the folder it sits in. The review reads
the root's and each changed file's ancestors'. The table needs three columns: `Datapack`, `ID` and
`What's in it`.

```markdown
# Meko datapacks

| Datapack | ID | What's in it |
|---|---|---|
| `acme/payments/gotchas` | `11111111-2222-4333-8444-555555555555` | Traps this repo hit before. |
| `acme/payments/decisions` | `66666666-7777-4888-8999-000000000000` | Why the design is the way it is. |
```

Find a datapack's id with `meko-cli datapacks --json`. Rows whose id is not a UUID are ignored.

The datapacks are used only when Meko is running and the folder is **trusted**: your own work, or a
`--pr` on a private repo. A PR on a public repo, or on one whose visibility `gh` cannot tell, runs
without them, and says so.

### 8.3 The gotchas datapack

A **gotcha** is a fact the code alone does not show: a trap earlier work hit. The review searches the
datapack whose name **ends in `/gotchas`**, and credits a gotcha only when it quotes the sentence the
finding instantiates. Such findings show as **Caught with Meko**.

1. Write the gotchas as numbered entries. Use this shape, and keep each to what the fix does not
   already prevent. A datapack name is 3 to 60 characters, and may contain slashes:

   ```markdown
   # Gotchas: payments

   ## MG-1: The batch job replays refunds after a crash

   **Where:** `src/payments/batch.go` (`Run`)

   The nightly batch retries any refund without a ledger row. A refund issued before its
   ledger write commits is paid twice after a crash. Write the ledger row first, then refund.

   **From:** the double-refund incident, after a refactor moved the ledger write.
   ```

2. Create the datapack and upload the file. `meko-cli upload` waits until it is indexed:

   ```sh
   meko-cli create_datapack acme/payments/gotchas
   meko-cli upload gotchas.md --datapack acme/payments/gotchas
   ```

3. Add its row to `MEKO.md` and commit the file.

What to save, and what not to:

- **Save** facts the code does not hold: why a design is the way it is and what it rejected, and the
  sharp edges a future session would otherwise rediscover the hard way.
- **Do not save** secrets (passwords, tokens, keys), what is in flight this session, anything the code
  or `git log` already says, or the story of a fixed bug. Keep only a trap the fix does not prevent,
  in one sentence.

## 9. Share with your team

Local Meko keeps datapacks on your computer. To share a project with teammates, link Meko to Meko
Cloud.

1. Make an API key at <https://cloud.mekodata.ai>, or sign in with your browser.
2. Link:

   ```sh
   meko cloud-link         # sign in with your browser, or enter a key; --off unlinks
   ```

   Or use the web UI's **Settings › Meko Cloud**. On a machine with no browser, `meko cloud-link`
   prints an address, and takes the one the browser ended on, pasted back.
3. Check: the command ends with `✓ Linked to <url>`. New datapacks are then created in Meko Cloud, and
   `meko-cli` works on both.

**Share a project.** In Kode, open the project's **Share** dialog and invite people by email, or turn
on the share link. Roles are `viewer` (read only), `contributor` (the default: runs sessions and writes
their own memories) and `maintainer` (can also promote memories and invite others). Members see the
datapack's shared knowledge and their own memories, not the owner's raw memories.

**Share with reviewers.** Once a session has a PR, **⋯ › Share with reviewers** lists the people asked
to review it. Sharing gives them the PR's design and context, so each reviewer's Kode does not rebuild
it from scratch, and nobody pays the token cost of rediscovering it. A reviewer opens the invite as a
project and reviews with their own Kode ([section 6](#6-review-someone-elses-pull-request)).

An existing local datapack can be moved to Meko Cloud with `meko cloud-sync <datapack>`, once Cloud
Sync is turned on in Meko's Settings. Use `--check` first to see how it measures against your plan's
limits. It deletes the local copy once Meko Cloud has it. See
[`cloud.md`](../../../meko/docs/cloud.md).

## 10. Runbook for coding agents

Use this section when you are an agent setting up or running the review for a person. Do the steps in
order. Stop and report if a check fails.

### 10.1 Set up

1. Confirm the platform: `uname -sm` is Linux x64 or arm64, or macOS on Apple Silicon (arm64).
2. Confirm the prerequisites: `claude --version`, and `gh auth status` if you will use `--pr`. If
   Claude Code is not signed in, **ask the person to sign in**. Do not try to authenticate for them.
3. Install Meko: `curl -fsSL https://mekodata.ai/install.sh | sh`. This downloads and runs a script, so
   confirm with the person first if they have not already approved it. In a new shell, run
   `meko status`.
4. `meko agent connect claude` (or the person's agent), then `meko agent list`.
5. `meko extension install kode -- --agent claude`. Answer setup's questions with the person.
6. `meko kode status` reports that it is running.

### 10.2 Review a change

```sh
meko kode review --json --description "<what the change is for>" > review.json
echo "exit=$?"
```

Branch on the exit code (do not run `meko kode review` twice just to read both streams):

- `0`: read `review.json`. If `counts` shows findings, handle them. If it is clean, go to step 5.
- `2`: a pass did not report. Say the review was partial, and run it again.
- `1`: read stderr. It names the problem (see [troubleshooting](#12-troubleshooting)).

The loop:

1. For each entry in `findings`, open `file` at `line`, and read `comment`. Fix it, or decide to
   decline it with a reason.
2. Do not fix a finding you are unsure about. Ask the person.
3. Write the outcomes to `prior.json` in the format in [section 4.3](#43-the-fix-and-run-again-loop),
   then run: `meko kode review --json --prior prior.json > review.json`.
4. Repeat until `findings` is empty, or the person stops you. Three or more runs on the same change
   usually means the findings are not converging, so ask the person.
5. When the last run has a `reviewLine`, put it **exactly** in the PR description on a line of its
   own. Read `reviewLineAsk` for the wording.

Never post to GitHub, push, or open a PR as part of the review unless the person asked for it.

### 10.3 Paste-ready snippet for your repo's agent instructions

Add this to `AGENTS.md` or `CLAUDE.md` so every agent in the repo runs the review the same way:

```markdown
## Code review

Before opening a PR, run `meko kode review --json --description "<one line on the change>"`.
Fix or decline each finding, rerun with `--prior prior.json` until it is clean, then put the
`me_kode_review:` line (`reviewLine` in the JSON) in the PR description on a line of its own.
Datapacks that hold context for this repo are listed in `MEKO.md`. Search them before changing
code. Never save secrets in Meko.
```

## 11. What stays on your machine, and what setup changes

**What stays local.**

- Reviews run on your computer, through your own Claude Code. The review's steps can only read (Read,
  Grep and Glob), plus the two tools that report findings and Meko's `knowledgebase_search` and
  `context_search`. Anything else that asks for permission is denied, so a step never hangs on a
  prompt.
- A step reads **no** Claude Code settings file, user or repo, and has all hooks off. Nothing you
  pre-allowed runs while it reads a diff that someone else may have written. Only the sign-in part of
  your settings is used.
- Secret files, deleted files and generated files are withheld from the diff. A diff over 256 KiB is
  split into one patch per file.
- A review's working files are removed when it ends. `--out-dir` is the only way to keep them, and the
  copy leaves out the Meko token.
- Nothing captures a review step's transcript into Meko.

**What is sent out.**

- Your prompts and the diff go to your own model provider through Claude Code, as in any Claude Code
  session.
- Meko sends **anonymous usage stats** to YugabyteDB, and Kode has its own usage report. They never
  include your data: no datapack, memory, conversation or file, and no query, path or token. They
  include counts, such as the number of reviews and their tokens. To stop Kode's, set
  `[call_home] enabled = false` in `config.toml` (or **Settings › General**). See the Meko README for
  Meko's own.

**What setup changes on your machine.** Setup tells you what it will do and asks first.

- `meko agent connect <agent>` adds an MCP server named `meko` to that agent's config (for Claude Code,
  at user scope), with a token.
- Kode's setup can install missing tools (git, curl, a coding agent, optionally `gh`) and set up Meko
  for each agent, asking before each.
- Meko's MCP setup package can add a status line to Claude Code's `~/.claude/settings.json`. Per the
  maintainers, an existing status line is kept and Meko's part is appended after it. Check your own
  settings after install if you maintain a custom one.
- Kode installs services (systemd units on Linux, LaunchAgents on macOS) that start at login. Remove
  them with `meko kode uninstall`, or remove the extension with `meko extension delete kode`
  (`--purge` also deletes its data).

## 12. Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `meko: command not found` after install | `~/.local/bin` is not on this shell's `PATH`. | Open a new terminal. |
| `meko kode review` exits `1` saying Claude Code is missing or signed out | `claude` is not installed or is signed out. | Install it and sign in. Test with `claude --version`. |
| Exits `1`, "no base" | It could not find a base branch. | Pass `--base <branch>`. |
| Exits `1` with a `--pr` error | `gh` cannot read the PR (not signed in, or no access). | `gh auth status`, then `gh auth login`. |
| Exits `1` with a bad `--prior` | The file is not in the format of section 4.3. | Fix the round or finding it names. |
| Exits `2` | A pass did not report. | Run again. The result is partial, and has no `me_kode_review:` line. |
| Review says it ran without Meko datapacks | No `MEKO.md`, Meko is not running, or the repo is untrusted (a public repo's PR). | Add `MEKO.md`, run `meko start`, or ignore for public PRs. |
| Changed files missing from the review | Secret, deleted and generated files are withheld. | Expected. |
| "A change over 32 MB" error | The branch is far past its base, usually the wrong base (a fork's own base can lag upstream). | Pass `--base upstream/main`. |
| Browser warns about the certificate | Meko serves HTTPS with a self-signed certificate over SSH. | Click through once. |
| Kode page unreachable | The web UI is off, or access is local-only. | `meko ui start`, and check `meko status`. |
| The extension shows "Install failed" after a good install | An older build kept the old error. | `meko update`. |
| Review is slow or costs too much | Strategy or depth is high. | Use `--strategy sirius-1.0` and `--depth 1`. |

When asking for help, include `meko --version`, `meko kode status`, and the output of the failing
command. Do not paste tokens or API keys.

## 13. Command reference

| Command | What it does |
|---|---|
| `meko status` / `start` / `stop` | See, start or stop the Meko server. |
| `meko ui` | Open Meko's web UI (`meko ui stop` / `start` turns it off and on). |
| `meko update` | Install Meko's newest release, then every extension's. |
| `meko agent list` / `connect <agent>` | See, or add Meko to, Claude Code, Codex, Kiro, OpenCode or Cursor. |
| `meko cloud-link [--off]` | Link, or unlink, Meko Cloud. |
| `meko cloud-sync <datapack> [--check]` | Move a local datapack to the linked Meko Cloud. |
| `meko extension install kode` | Install Kode (`-- --agent claude\|opencode\|kiro`, `-- --install-deps`). |
| `meko extension delete kode [--purge]` | Remove Kode. |
| `meko kode ui` / `status` / `logs -f` | Open Kode, see whether it runs, follow its log. |
| `meko kode attach [session]` | Show a session's terminal in yours (`Ctrl+\` detaches). |
| `meko kode review [flags]` | Review the change in this folder ([section 4](#4-run-your-first-review-from-the-terminal)). |
| `meko kode install` | Change Kode's setup (repos folder, Meko) or set up its services again. |
| `meko kode uninstall [--purge]` | Remove Kode's services (and its data with `--purge`). |
| `meko-cli datapacks [--json]` | List datapacks (`--json` adds ids). |
| `meko-cli create_datapack <name>` | Create a datapack. |
| `meko-cli upload <file>... [--datapack N]` | Add files to a datapack's knowledge base (up to 50 MiB each). |
| `meko-cli search "<question>"` | Search memories, knowledge and past conversations. |

More: `meko --help`, `meko-cli --help`, the [Kode README](../README.md),
[install details](install.md) and the
[code review design](design/code-review.md).
Meko is at <https://github.com/yugabyte/meko> and its docs at <https://docs.mekodata.ai/>.
