# Meko backend: install and release

People install Meko with one command on macOS 14+ (Apple Silicon) and Linux (x64, arm64). It runs
as a login service, restarts on failure, updates itself and rolls back an update that keeps failing.
`meko extension install kode` then installs Kode pointed at this Meko, so a fresh machine
gets a working datapack with no account. `meko stop` stops Kode too. If Meko fails, Kode keeps
working, its Meko features skipping or retrying.

## Install

```sh
curl -fsSL https://mekodata.ai/install.sh | sh
```

A first install at a terminal ends by asking whether to add Kode or DB Migrate (or none), and runs
`meko extension install` with the one picked; `meko extension install kode`, `present` or
`db-migrate` adds one at any time.

`mekodata.ai/install.sh` is a 302 redirect, set on the website, to
`https://github.com/yugabyte/meko/releases/latest/download/install.sh`. Meko's releases are the
repo's "latest" (Kode's, Present's and DB Migrate's are published `--latest=false`), so that is the newest
Meko release's `install.sh` (`src/meko/scripts/install.sh`), and a release needs no change on the
website. It's a 302, not a 301, so no cache keeps it for good. The link is `mekodata.ai`:
`www.mekodata.ai` redirects elsewhere.

The installer downloads with curl alone, with no sign-in: the repo is public. It reads the newest
version from where `github.com/yugabyte/meko/releases/latest` redirects rather than from GitHub's
API, which allows 60 calls an hour per address, and the assets from `releases/download`. It never
runs `gh` (whose "new release" notice would open the run) and never sends a token. Everything runs
from a `main` function called on the script's last line, so a download cut short runs nothing and
`meko install` doesn't read the rest of the script as its input. It:

1. Checks the platform: Linux x64 or arm64, or an Apple Silicon Mac on macOS 14 or newer.
2. Finds the newest `meko-v*` release (or `--version`). If that version is the one installed
   (`app/current`), it prints `✓ Meko <version> is up to date` and exits 0, unless `--reinstall`,
   or unless `app/setup-pending` names that version: `meko install`'s setup of it didn't finish
   (below), so the installer runs it again, as a first install if the file's second line says
   `first`.
3. Prints its header, `◆ meko  <version> · macOS · Apple Silicon` (on an upgrade, `<installed> →
   <version>`; on a first install, a second line: "Installs into your home folder, no sudo"; when
   it finishes a setup, "Finishing the setup of meko <version>").
4. Checks the disk space (`df -Pk`), unless the version is already unpacked: 600 MB free where the
   releases go and 200 MB in `$TMPDIR`, or 800 MB when they're on one file system (a release is
   about 150 MB downloaded and 400 MB unpacked). Short of it, a `✗ Disk` row says how much it needs
   and has, before anything is downloaded.
5. Downloads `meko-<version>-<linux|darwin>-<x64|arm64>.tar.gz` and `SHA256SUMS`, and checks the
   checksum: one `Download` row, with the size and the time it took. On a terminal the row shows the
   dots and the megabytes so far while curl runs in the background.
   A version already unpacked at `app/<version>` (by a run whose `meko install` then stopped) isn't
   downloaded again unless `--reinstall`: its row says `already downloaded`. It's moved into place
   whole, so a folder that's there is complete.
6. Unpacks it to `~/.local/share/meko/app/<version>` (`$XDG_DATA_HOME/meko/app`), outside the data
   folder. curl adds no macOS quarantine flag, so nothing needs clearing. That takes seconds (some
   400 MB unpacked), so on a terminal an `Install` row shows the dots meanwhile (`unpacking meko
   <version>`), which `meko install`'s own `Install` row then replaces.
7. Runs that version's `meko install`, which prints the rest of the run on the same grid, with
   `MEKO_INSTALL_STARTED` (when the run began, for "installed in 14s"), `MEKO_INSTALL_FROM` (the
   version it replaces, on an upgrade), `MEKO_INSTALL_FIRST=1` (nothing was installed before, so the
   run ends with the extension picker) and `MEKO_INSTALL_ASK=0` with `--non-interactive` (no PATH
   question, no picker).

It takes only its own flags (`--version`, `--reinstall`, `--no-service`, `--non-interactive`) and
refuses any other, naming `meko extension install kode`. Run again where Meko is installed, it
upgrades it to the newest release, keeping the data, or says it's up to date. A failure is a `✗`
line saying what failed; once the download began, it adds that running the installer again is
safe.

`meko install` (`internal/cli/install.go`):

- In a release install it points `app/current` at its own version and links `~/.local/bin/meko` and
  `~/.local/bin/meko-cli` to `app/current/bin/meko` (the binary runs `meko-cli`'s commands when run by
  that name). A build from source is set up as it is and doesn't update itself. Since updates
  don't run `meko install`, a release's `serve` also makes `~/.local/bin/meko-cli` (`linkMekoCLI`)
  when this install's `~/.local/bin/meko` is there and nothing is at `~/.local/bin/meko-cli`, but
  only once the release is past probation: at a start with no update pending, or when the update
  is done ([below](#updates-and-rollback)). A release rolled back after making it would leave
  `meko-cli` pointing at an older `meko` that doesn't know the name. Run as `mekosh`, the binary runs nothing
  and names the `meko-cli` command instead (exit 2), so a `~/.local/bin/mekosh` link stays.
- When `~/.local/bin` isn't on the PATH, its `Install` row is a `!`. On a terminal (read through
  `/dev/tty`, since the installer is piped to sh), for zsh or bash, it asks `Add ~/.local/bin to
  your PATH in ~/.bashrc? [Y/n]` and appends a commented `export PATH="$HOME/.local/bin:$PATH"` to
  `~/.zshrc`, or `~/.bashrc` (`~/.bash_profile` on macOS, whose Terminal opens login shells). For
  other shells, with no terminal, with `--non-interactive` or on "n", it names the line to add.
  `meko uninstall` removes the line. The terminal the installer runs in keeps its PATH (a program
  can't change its shell's), so once it adds the line, the summary's list of what to run next is
  titled `Next, in a new terminal:`.
- It makes the client token (in the secret store) and sets up the login service (below), stopping
  a server started by hand on the same data folder first. `--no-service` skips the service. Before
  it writes anything (`app/current`, the commands, the data folder, the service), it runs the
  service manager's checks (a `✗ Service` row when there's no systemd user manager, or no login
  session for launchd) and makes sure Meko's port (`[server] port`, 7777 by default) is free
  (`pickPort`). A Meko server on that port doesn't count: this data folder's, or the one the
  installed service runs, which installing the service moves to this folder, by its port file or by
  its status's web UI port (a Meko from before one port held 7777 for its web UI, beside 7778 in
  its port file). When another program holds it (a Kode from before Meko served it is one):
  - If nobody chose the port, install takes the first free one of the 20 after it and writes it to
    `config.toml`'s `[server]` under the comment `# Picked by meko install: …`
    (`config.SetPickedPort`, which keeps the rest of the file): a `! Port  7777 is in use by another
    program · Meko uses 7778, set in ~/.meko/config.toml` row. `[server] port` is a setting every
    release reads, so a rollback keeps it. A port install picked is nobody's choice either, so it
    moves again if it's taken later, and goes back out of `config.toml` (`config.ClearPickedPort`,
    a `✓ Port  back on 7777` row) at an install that finds the default port free again. The agents
    Meko connected follow at the server's start (`followPort`,
    [below](#the-port-the-agents-use)).
  - If someone chose it (`MEKO_PORT`, or a `[server] port` in `config.toml` without install's
    comment above it), if a Kode is on this computer (one from before Meko served it holds 7777
    until it's updated, and Meko should then take 7777 over rather than move off it), or if the 20
    after it are taken too, the `Server` row is `✗` with how to find the program and how to move
    Meko (`change or unset MEKO_PORT` when that chose it, since it overrides `config.toml`; else
    `set [server] port in ~/.meko/config.toml`), and nothing is written.
- It writes `app/setup-pending` (the version, and `first` on a first install) once its checks
  pass, and removes it once the server answers (with `--no-service`, at the end). Until then,
  running the installer again finishes the setup instead of stopping as up to date.
- On an upgrade with a service (`app/current` is another version that's still there), it puts the
  new version on probation as an automatic update does (`update.App.Switch`, with the database's
  schema read without writing to it, `store.Peek`), in place of pointing `app/current` at it. A new
  version that fails to start three times is rolled back by `serve`, its database with it
  ([below](#updates-and-rollback)). Run again to finish such an upgrade's setup (its server didn't
  answer in time, so `setup-pending` and the update on probation both name the version), it keeps
  the probation and waits as on it. Otherwise (a first install, or the same version again) it
  points `app/current` at its version and clears an update on probation.
- The `Server` row shows the dots until the service's server answers (`started in 0.9s`, or
  `restarted` over a running one or an upgrade). It stops waiting when the server can't start
  (`waitStarted`): once `logs/service.log`, the service's stderr, has two of `serve`'s `meko: …`
  error lines from after the service was written (two failed starts; the service restarts it
  every 2 s, launchd every 5 s), or after a minute. Its `✗` row gives that error, then the log's
  last lines, `meko logs --service` and the service manager's own status command. A first install
  stops the service, so it doesn't restart every few seconds forever, and keeps it installed:
  `meko start` runs it once the cause is fixed. An upgrade on probation waits the full minute,
  since `serve` rolls it back at its fourth start: when the old version answers, the rows are
  `✗ Server  meko <new> didn't start: …` and `! Rolled back  meko <old> is running again · with its
  data as it was`.
- Every failure past its arguments' check ends the same way (`installing.fail`), stopping a server
  started by hand that won't stop included: a `✗` row for the step, then "Nothing was
  left half-done: running the installer again is safe" when nothing was written yet, or "Fix it,
  then run the installer again to finish the setup" (`meko install`, run by hand), and a link to
  the bug form unless it's a cause install explains (a taken port, the service manager). The error
  is on the row, not again on stderr; the exit code is 1.
- A failure is reported to call home, where the usage stats would go
  ([below](#install-failures-to-call-home)).
- It writes how browsers reach Meko (its access) to `web.toml` when neither it nor `config.toml` sets one:
  `--access local|remote`, or by Kode's old rule (remote over SSH or on Linux with no display,
  else local), unless Kode is on this computer, whose access the handoff takes over instead
  ([web.md](web.md#settings)). Local access has no login; remote access has one only with
  `[web] signin = "cloud"` in `config.toml` ([web.md](web.md#signing-in-to-remote-access)). `--no-ui` turns the web UI off there
  too (`[web] enabled = false`; `meko ui start` turns it on). The summary's `Web UI` link row
  gives the URL and the access.
- On macOS, with the service, once the server is up, it starts the menu bar app at each login
  (`meko menubar start`'s job, [menubar.md](menubar.md)), with a `Menu bar` row, unless the user
  turned it off: `--no-menubar`, or an earlier `meko menubar stop`, each of which writes
  `menubar-off` in the data folder (`meko menubar start` removes it). A failure there is a `!`
  row, not a failed install; a Meko with no `Meko.app` (a build from source without
  `make menubar`) skips it.
- It installs Meko alone. On a first install from the installer (`MEKO_INSTALL_FIRST=1`) at a
  terminal, it ends, after the links, with "Choose your agentic experience": a picker of the
  known extensions not installed yet that have a `Summary` (`extensions.Known`, Kode first), each
  by the `meko` command that runs it (`kode`, `db-migrate`) with its `Summary`; Present has none, so
  it isn't offered there (`meko extension install present` adds it). After them, the experience
  still to come (`scribe`), dim and ending " · coming soon"; then "skip for now". With none to
  offer (Kode and DB Migrate already added), there's no picker. ↑ and ↓ (or k and
  j) move the mark, skipping the ones to come, and Enter picks; the rows have no numbers
  (`pickRows`, on `/dev/tty`). A row wider than the terminal is cut with "…" to fit (its
  description first, then " · coming soon" with it, and last its label, at the width read for each
  drawing), since the redraw moves up one line a row. Picking one prints `→ meko extension install
  <name>` and runs that install on the terminal, where it asks its own questions; one that fails is
  a `✗` row, and Meko stays installed (exit 0). With no terminal it prints `Add an extension at any
  time: meko extension install kode` instead. The commands to run next start with opening the
  extension just added, or the web UI.

`meko uninstall` first removes every installed extension, asking nothing, since with Meko gone
nothing would run them: each one as `meko extension delete <name>` does (its own uninstall, which
stops it and removes its services, then the releases Meko installed and its command), keeping its
data with Meko's. If one fails, nothing of Meko's is removed. Then it removes the service, the menu
bar app's LaunchAgent and its launcher (macOS, when `meko menubar start` made them),
`~/.local/bin/meko`, `~/.local/bin/meko-cli`, `~/.local/bin/mekosh` (when they're links into the
app folder), the app folder and the PATH line `meko install` added to a shell's profile
(`~/.zshrc`, `~/.bashrc`, `~/.bash_profile`), and keeps the data;
`--purge` instead first destroys the data folder as `meko destroy` does, asking once unless
`--force`, with one difference: the extensions and their data always go with Meko's, with no
question of their own. A purge then disconnects the agents that were connected to this Meko
(their `meko` MCP server sent its token, which the purge deleted), found before the destroy and
removed after it, and says which. Its last line, after (without `--purge`) where the data stays,
says how to install Meko again (`curl -fsSL
https://mekodata.ai/install.sh | sh`). `meko destroy` stops the service before the server, so its
manager doesn't start the server again mid-removal; removes the data folder and the client token
(also when it's in the Keychain, outside the folder); and says the service is still installed,
which `uninstall --purge`, removing it next, doesn't. The releases are outside the data folder, so
the service can still start Meko on a fresh one.

### The port the agents use

`serve` records the port its agents were connected to (the setting `agents_port`). At a start on
another port, because install picked a free one or someone changed `[server] port`, it moves the
agents whose `meko` server is at exactly `http://127.0.0.1:<old port>/mcp` to this one
(`followPort`, an exact `agents.Manager.Move`, as the move to one port does), so one pointed by hand
at another Meko on this computer stays. It records the new port once no agent failed, so a failed
one is tried again at the next start. With no port recorded yet (the first start of a release with
`followPort`), the agents' port is taken to be the default, 7777: install may have moved Meko off it
in the run that brought this release, and the move is exact, so only agents at exactly
`http://127.0.0.1:7777/mcp` follow.
Kode and Present read Meko's URL again when it starts. An agent session that was running keeps
the old URL until it's restarted, and so does an MCP setup Meko didn't write.

### Install failures to call home

A failed `meko install` sends one report, `install_failure`, in the heartbeat's envelope
(`internal/callhome/failure.go`): the step (`checks`, `install`, `data`, `service`, `server`), an
error class (`service_manager`, `port_in_use`, `no_free_port`, `start_failed`, `start_timeout`,
`rolled_back`, `error`), the version, the one an upgrade replaced, whether it's a first install,
the platform, architecture and service manager. Never an error's text, a path or a host name. The
install id is the database's, read without writing to it, or a random one for this report when
there's no database yet. It goes where the usage stats go: from a release install, or to `[call_home]
url` (`MEKO_CALL_HOME_URL`), unless `config.toml`, `MEKO_CALL_HOME`, `YB_DISABLE_CALLHOME` or the web
UI's setting (read from the database) turned them off. It waits at most 3 s and prints nothing.
`install.sh`'s own failures (the platform, the download, the disk) aren't sent.

### First commands and uninstalls to call home

A first install (`MEKO_INSTALL_FIRST=1` from `install.sh`) starts a list of the first 15 commands
run after it, once it's done (after the extension picker, so what the picked extension's install
runs isn't on it), in `first-commands.jsonl` in the data folder (`internal/callhome/firstcommands.go`),
so the usage stats can say how people get going and where they stop. Each `meko` and `meko-cli`
run appends one line as it ends, while the list has room: the command's name in the help
(`extension install`, `search`; `help`; `unknown` for a name Meko doesn't know, since what was
typed could be anything), the names of the flags it was given, whether its output went to a
terminal (`tty`: a person's command, or a program's such as an extension's `meko token --json` or
an agent's `meko-cli search`), its exit code, how long it ran, the whole minutes since the install
(`mins_since_install`) and the version. Never an argument or a flag's value; `meko kode …` and
`meko present …` are `kode` and `present`, without what follows. The install itself isn't on the
list, and neither are `serve`, `_launch` or a meko that meko runs with `MEKO_PARENT=1` (`meko
update`'s `extension update --all`, and a staged release's `version --json` before an update
switches to it). An install that didn't start a list (one made by an older Meko,
or an upgrade) has no `first-commands.jsonl` and records nothing; a list kept with the data folder
is kept by a new install too. Recording is local
and ignores the usage stats' switches; writing it never changes a command's output or exit code.

The heartbeat carries the list as `firstCommands` (report schema 5) until a report with all 15 is
taken. Since the heartbeat goes only while a server runs, `meko uninstall` and `meko destroy` also
send an event of their own once they've worked (`internal/callhome/uninstall.go`): `uninstall` or
`destroy` in the heartbeat's envelope, with `--purge` or `--with-extensions`, the version, platform,
architecture, service manager, the day of the first heartbeat and the first commands so far,
themselves last while there's room. They read what they send before removing anything and go
where a failed install's report goes, under the same switches; a declined one, or `destroy` with no
data of Meko's, sends nothing. Each waits at most 3 s and prints nothing.

## Release builds

`src/meko/scripts/package-release.sh <version> <arch> <node-dir> <out-dir>`, run on the platform
the tarball is for after `make build VERSION=<version>`, on macOS `make menubar VERSION=<version>`,
`make context_engine`, `make web_ui` and `(cd context_engine && npm prune --omit=dev)`:

```
meko-<version>/
  bin/meko                     the CLI and server (cgo: SQLite and sqlite-vec compiled in)
  bin/Meko.app                 macOS only: the menu bar app meko menubar start runs (menubar.md)
  node/bin/node, node/LICENSE  Meko's own Node (22.18.0, checked against nodejs.org's SHASUMS256)
  context_engine/package.json, dist/, node_modules/, stubs/
  web_ui/dist/                 the built web UI, served at / (web-ui.md)
  models/                      the pinned models: the embedder and the reranker
  VERSION, LICENSE
```

- `context_engine/node_modules` is trimmed to the platform: onnxruntime-node keeps only its own
  `bin/napi-v*/<os>/<arch>` and no CUDA or TensorRT providers, `onnxruntime-web` goes (the Node
  build of transformers.js bundles what it needs of it), and so do sharp's WebAssembly and musl
  builds. `stubs/` is there because npm links `file:` dependencies into `node_modules`.
- `make context_engine` installs with `ONNXRUNTIME_NODE_INSTALL=skip`: onnxruntime-node's install script
  would otherwise download a 270 MB CUDA provider on linux-x64, which also timed out on CI runners.
- `models/` is fetched by the tarball's own Node through the trimmed context engine
  (`context_engine/scripts/fetch-model.mjs`): the embedder (all-MiniLM-L6-v2) and the knowledge
  base's reranker (ms-marco-MiniLM-L-6-v2), 47 MB together. The script runs each one, then loads
  it again with remote models off, so a folder that wouldn't work offline fails the build. It's
  transformers.js's cache layout for the pinned revisions, plus copies of each model's JSON files at
  the unrevisioned path: transformers.js 4.3 looks for a model's tokenizer files at the `main`
  revision whatever revision it loads (`pipeline()` for the embedder, `AutoTokenizer` for the
  reranker), so offline it would find none.
- `serve` finds `<bin>/../models` (`contextengine.FindModels`) and passes it to the context engine with
  `MEKO_MODELS_OFFLINE=1`, which sets transformers.js's `allowRemoteModels = false` in both
  workers: a release never downloads a model, and the first start works offline. A build from source still downloads into
  the data folder's `models/`.
- Measured on linux-x64 without the reranker: the tarball was 118 MB;
  unpacked, Node 117 MB, the context engine 194 MB (onnxruntime-node 45 MB), the embedder 24 MB and
  `meko` 24 MB. The reranker adds about 23 MB.
- `scripts/smoke-release.sh <tarball> <version>` unpacks a tarball, checks `meko version --json`,
  starts it on a fresh data folder, waits for the context engine, saves a memory, finds it, checks that
  nothing was downloaded into `models/`, checks that Meko (on a port of its own, never 7777)
  serves the web UI at the address `meko ui` prints (with `SSH_CONNECTION` set, so it opens no
  browser), and stops.

Linux tarballs are built in `almalinux:8` (glibc 2.28, so they run on RHEL 8 and newer) with
gcc-toolset-13; the Mac one on `macos-15` with `MACOSX_DEPLOYMENT_TARGET=14.0`. Their downloads
retry (dnf's toolchain, and Node through the repo's `scripts/release/fetch-node.sh`), and each
step that downloads has a timeout of its own. Nothing is signed or notarized, as with yugabyted's macOS tarball: files that `gh` or `curl`
download carry no quarantine flag, and Go signs darwin/arm64 binaries ad hoc.

## Releases

`.github/workflows/meko-release.yml` runs on pushes to `main` that change `src/meko/**`,
`scripts/release/**` or itself, and by hand (force, or rebuild a `meko-v` tag whose tree has
`src/meko`). It uses the repo's
release scripts with `--product meko`:

| | Kode (`agentk-release.yml`) | Meko (`meko-release.yml`) | Present (`present-release.yml`) |
|---|---|---|---|
| Tag | `kode-v1.YYYYMMDD.N` (`kode-v0.…` before 1.x, `agentk-v0.…` before Meko called it Kode, `v0.…` before that) | `meko-v1.YYYYMMDD.N` (`meko-v0.…` before 1.x) | `present-v0.YYYYMMDD.N` |
| Title | its tag | its tag | its tag |
| Releases on | feat/fix/perf/deps subjects other than those naming only `meko` or `present` | feat/fix/perf/deps subjects naming `meko`, alone or in a list (`feat(agentk,meko): …`) | feat/fix/perf/deps subjects naming `present`, alone or in a list |
| Assets | Kode tarballs, `SHA256SUMS`, `SHA256SUMS.sig`, and a stub `install.sh` that tells an older Meko, which looks for it, to update first | Meko tarballs, `SHA256SUMS`, `SHA256SUMS.sig`, Meko's `install.sh` | `present-<version>-<os>-<arch>.tar.gz` (holding `bin/me_present`), `SHA256SUMS`, `SHA256SUMS.sig`; no installer: Meko installs them |
| Latest | `--latest=false` | `--latest` | `--latest=false` |
| Pruning | newest 5 per lane of its own tags | newest 5 `meko-v` releases | newest 5 `present-v` releases |

Plan, then `make test`, then the three builds (each packaged and smoke-tested), then publish:
`SHA256SUMS` and its signature ([below](#signed-releases)), the release with notes from
`release-notes.sh --product meko`, provenance attestation, and pruning. Meko picks each product's
releases by its own tag prefixes and tarball names, so a Kode or Present release is never taken
for Meko's, nor the other way round.

DB Migrate's train (`db-migrate-release.yml`) is Present's, with tags `db-migrate-v0.YYYYMMDD.N`, releasing
on subjects naming `db-migrate`, and `db-migrate-<version>-<os>-<arch>.tar.gz` (holding
`bin/me_db_migrate`, one Go binary with its UI) built once per platform from one Linux job.

### Signed releases

Each release workflow signs its `SHA256SUMS` with an Ed25519 key that only a run from `main` can
use, and Meko checks that signature before it trusts the checksums. A release built from another
branch, or published by hand, can't carry a signature that verifies.

- **The key** is the secret `RELEASE_SIGNING_KEY` of the repo's GitHub Environment `release`,
  whose deployment-branch rule allows only `main`. Each publish job says `environment: release`.
  A run dispatched from another branch can edit its workflow, but not the environment's rule, so
  GitHub never hands it the key, and the release fails at the publish job. Changing the rule takes
  a repo admin. The environment must exist before a workflow names it: GitHub makes one that
  doesn't exist on the spot, with no branch rule. A maintainer made the key on their own machine
  and keeps its backup in the team's password manager; only the public key is in the repo.
- **Signing** ("Sign SHA256SUMS", after "Write SHA256SUMS") writes `SHA256SUMS.sig`, one line for
  each key the environment holds: `<key id> <base64 signature>`. The key id is the first 8 bytes,
  in hex, of the sha256 of the raw 32-byte public key, and the signature is the 64-byte Ed25519
  signature of `SHA256SUMS`'s bytes, made with `openssl pkeyutl -sign -rawin`. The step is inline
  in each workflow, not a script in `scripts/release/`, because a rebuild checks out an older tag.
- **The check before publishing** ("Check the signature against Meko's keys") verifies the first
  line, which is always `RELEASE_SIGNING_KEY`'s, with the `.pub` of the same key id, and fails the
  release when none matches: a secret that isn't the key Meko has would otherwise publish releases
  every Meko refuses. It reads the keys from the workflow's own commit (`$GITHUB_SHA`, with
  `git show`), not from the checkout, since a rebuild's older tag may lack a newer key.
- **Meko's keys** are `src/meko/internal/update/keys/*.pub` (PEM), built into it with `go:embed`.
  Staging (`update.App.Stage`, for Meko and its extensions alike) downloads `SHA256SUMS.sig` when
  the release has one, checks it (`VerifySumsSignature`), then the checksum:

  | `SHA256SUMS.sig` | Meko |
  |---|---|
  | A line by one of its keys verifies, and none fails | installs it |
  | A line by one of its keys doesn't verify, or the file is malformed | refuses it, whatever the setting |
  | Missing, or every line is by a key it doesn't know | refuses it with `[update] require_signature` (the default); with `require_signature = false`, installs it with a warning |

  A key it doesn't know counts as no signature: someone forging a release could leave the file out
  anyway, and it keeps a Meko too old for a newer key able to update with the setting off.
  `require_signature = false` (or `MEKO_UPDATE_REQUIRE_SIGNATURE=false`) is for releases made
  before signing, with `meko extension install --version`, and for a fork in `[update] repo`. The
  one-line install (`install.sh`) checks only the checksum.
- **Checking a release by hand**, with OpenSSL 3 (1.1.1 and macOS's LibreSSL have no `-rawin`):

  ```sh
  cut -d ' ' -f 2 SHA256SUMS.sig | head -n 1 | openssl base64 -d -A -out sig.bin
  openssl pkeyutl -verify -pubin -inkey src/meko/internal/update/keys/release-2026.pub -rawin \
    -in SHA256SUMS -sigfile sig.bin
  sha256sum -c --ignore-missing SHA256SUMS   # shasum -a 256 -c on macOS
  ```

  The first line's key id names the key: `openssl pkey -pubin -in <key>.pub -outform DER | tail -c 32
  | openssl dgst -sha256 -r | cut -c1-16` prints a `.pub`'s.
- The provenance attestation stays as it was, for `gh attestation verify`; Meko doesn't read it.

#### Changing the key

Releases are signed with both keys while installed Mekos learn the new one. Each step's order
matters: a Meko that knows neither key on a release can't update without the setting off.

1. A maintainer makes a new pair on their own machine (`openssl genpkey -algorithm ed25519 -out
   release-signing.pem`, then `openssl pkey -in release-signing.pem -pubout -out
   release-<year>.pub`) and backs the private key up. A PR adds `keys/release-<year>.pub`, so its
   Meko release trusts both keys.
2. In the `release` environment, `RELEASE_SIGNING_KEY_OLD` gets the old private key and
   `RELEASE_SIGNING_KEY` the new one. Every release now has two lines, the new key's first, and
   every Meko, old or new, accepts it.
3. After 90 days (installs with automatic updates off can lag), delete `RELEASE_SIGNING_KEY_OLD`,
   and a PR drops the old `.pub`. A Meko older than step 1's release then says the release is
   signed with a key it doesn't know: the one-line install, or
   `MEKO_UPDATE_REQUIRE_SIGNATURE=false meko update` once, brings it up to date.

For a **leaked key**, step 1's PR also drops the leaked `.pub`, its release is still signed with
both keys (installed Mekos know only the leaked one), and `RELEASE_SIGNING_KEY_OLD` is deleted
right after it. An install trusts the leaked key until it updates: within hours with automatic
updates. A **lost key** with no backup allows no overlap, so installed Mekos recover as in step 3.

## The service

`internal/service` writes the service file from an embedded template, and runs it with launchctl
(`bootstrap`, `bootout`, `kickstart`) or `systemctl --user`:

| | launchd (`~/Library/LaunchAgents/com.yugabyte.meko.plist`) | systemd (`~/.config/systemd/user/meko.service`) |
|---|---|---|
| Runs | `<app>/service/meko serve --detached --data-dir <data>`, a script that execs `<app>/current/bin/meko` (a build from source: the binary), with `MEKO_SERVICE` set | `<app>/current/bin/meko serve --detached --data-dir <data>`, with `MEKO_SERVICE` set |
| At login | `RunAtLoad` | `WantedBy=default.target`, and lingering turned on where it can be |
| Restart | `KeepAlive`, `ThrottleInterval 5` | `Restart=always`, `RestartSec=2`, `RestartPreventExitStatus=75` |
| Stop | `ExitTimeOut 35` | `TimeoutStopSec=35`, `KillMode=mixed` |
| stderr | `<data>/logs/service.log` | the same (`StandardError=append:`) |
| Shared home | | `ConditionHost=<host>` |

- When another server holds the data folder, `serve` exits 75, and the systemd unit doesn't restart
  on it. launchd can't skip one exit code (`KeepAlive` has to restart on 0, which is how an update
  restarts), so a `serve` launchd runs waits for the folder instead, saying so once in
  `service.log`.
- `meko start --port` and `meko restart --log-level` are refused while a service runs the data
  folder: the service passes only `--data-dir`, so set them in `config.toml`.
- The stop timeouts are 35 s because `serve` drains requests for up to 10 s, then stops its
  children for up to 15 s more; launchd's default of 20 s would kill it partway.
- A release's LaunchAgent runs `<app>/service/meko`, never `app/current/bin/meko` itself. macOS's
  Background Task Management shows "Background Items Added" again whenever the program a
  LaunchAgent names turns out to be another file, which `app/current/bin/meko` is after every
  update. An update never replaces the launcher, and `meko install` and `serve` rewrite it, or the
  plist, only when their content changes, since a rewritten file is announced too. `serve` under
  launchd brings the plist up to date at every start (`refreshLaunchAgent`) without reloading the
  job, which runs from the new plist from the next login: that moves an install from before the
  launcher onto it, with one last alert. The launcher (0700, in a 0700 folder) is in the app
  folder, not the data folder, so the service `meko destroy` keeps still starts; `meko uninstall`
  removes it with the plist. A build from source doesn't update itself, so its plist runs the
  binary.
- The data folder is written into the service file, so the CLI uses a service only when the
  service's `--data-dir` is the folder it's working on (`serviceOf`). A meko on another data folder
  (a test's, say) never touches it.

With the service installed, `meko start` starts it, `meko stop` stops it (a SIGTERM alone would
only see it started again), and `meko restart` restarts it. Without it, they start a detached
`serve` and signal it.

`meko logs [-f] [-n 50] [--server|--context-engine|--service] [--json]` shows the last lines of
`meko.log` and `context-engine.log` merged by time, each prefixed with its source, rendering JSON lines as
`time LEVEL msg key=value`. `-f` follows them and reopens a file that shrinks or is replaced
(rotated).

## Extensions

`<data>/extensions.json` (0600) lists the extensions this Meko runs, with the command that controls
each one. The contract is the extension's own CLI: `<command> start`, `stop` and `status`, and
its uninstall (`Catalog.UninstallArgs`; Kode's is `uninstall --purge --delete-worktrees
--non-interactive`) for `meko destroy --with-extensions`. `status` exits 0 only while the
extension runs (Kode and Present exit 3 when stopped), and its first line is shown in `meko
status`'s row. Meko runs it with `MEKO_SUMMARY=1`, which asks for that line alone. Without it, on
a terminal, the extension prints its rows first and its headline below them, as `meko status`
does; off a terminal (piped, or captured by a Meko from before `MEKO_SUMMARY` on status) it prints
the headline line first, then the same, so a row's mark is never read as the extension's. A first
line that starts with a mark (`✓`, `!` or `✗`), the extensions' own headline
(`✓ Kode 0.20261103.13 is running (pid 39527, up 2h4m0s)`), is shown without the mark and the
extension's title (`✓ Kode   0.20261103.13 is running (pid 39527, up 2h4m0s)`), or one of its old
titles (`Catalog.OldTitles`, Present's `Presenter`) that an older release still prints, and its mark is the
row's: a server that runs but doesn't answer exits 0 and is a `!`. Any other line is shown after
`running` or `not running`, with the exit code's mark. Meko runs every extension's `status` at once and gives each 3 s
(`extensions.StatusTimeout`); an update's check of whether the extension runs (`Entry.Status`)
waits up to 15 s. Every command Meko runs of an extension
(those, its installer and `me_kode install`, and what people run through `meko kode` and `meko
present`) gets `MEKO_HOME` naming Meko's data folder, so the
extension knows where its own folder is: `<data>/extensions/<name>` (`extensions.Dir`). Kode's
home is `<data>/extensions/kode`, wherever Meko's rule puts the data folder (`MEKO_HOME`,
`~/.meko`, or the network-home fallback; Kode runs the same rule when Meko didn't tell it, and
Kode's and Present's tests read `internal/paths/testdata/resolve-cases.json` as Meko's do). A Kode whose home is in
another data folder refuses `start`, `stop`, `status`, `uninstall` and `_handoff` run with this one's
`MEKO_HOME`, and does nothing.

### The summary rows

`meko start` and `meko stop` run each extension's `start` and `stop` with `MEKO_SUMMARY=1` too
(`Entry.RunSummary`), and pass its output through. With it set, `start` and `stop` print exactly one
line, a row of Meko's summary (`internal/cli/report.go`): two spaces, a mark (`✓` done, `!` a
warning, `✗` failed), its title padded to 15 characters, a space, then what happened, such as
`  ✓ Kode            started; sessions resume in a few seconds`. The mark is colored (green,
bold yellow, red) only when stdout is a terminal, `NO_COLOR` is unset and `TERM` isn't `dumb`. It leaves out hints Meko's own
rows cover, such as `meko kode status` after a start (`meko start` ends with what to run next), but
keeps what only it knows: Kode's stop row says where its sessions resume, `meko start`, or
`meko kode serve` when it runs without services. On a failure it prints its error
to stderr as usual and exits non-zero, and Meko adds its own `✗` row after it. Run without
`MEKO_SUMMARY` (by hand, by an older Meko, or by `meko extension update` and the Extensions page,
which keep its output for their logs) they print what they always have. Kode and Present format the
row in `src/server/summary.ts`. (`status` with `MEKO_SUMMARY=1` prints its headline instead, not a
row: above.)

`meko update`, `meko extension update` and `meko extension install` print the rows of the steps that
otherwise print nothing (`internal/spin`): `Release`, for the release they download, check and unpack
(`  ✓ Release         Kode 0.20261030.0, downloaded and checked`, or `meko
<version> installed`), and for `meko update` under the service, `Server`, for the restart. While such a
step runs on a terminal, its row shows rotating blue dots (gh's spinner, which `install.sh`'s
download shows; Kode's `install` steps show the same), and so does the listing of the releases, which leaves no row. Off a terminal, as in the
Extensions page's jobs, a step prints what it's doing as a plain line when it starts (`Installing
Kode <version>`, `Restarting into meko <version>`), so the output isn't empty while it
downloads, then its finished row. On a failure the row is `✗` with what it was doing, and the error
follows on stderr.

`meko install`, `meko start` and `meko status` end alike: the context engine's row (start and install
show the dots while it loads, for at most a minute, then `ready in 2.4s`, or `! still loading ·
meko status says when it's ready`), a `● Meko <version> is running` headline (with `· installed in
14s` or `· upgraded in 11s` after the installer, and the pid and uptime in status), then the links
as plain aligned rows, each URL followed only by a dim note after ` · `, so it copies cleanly
(`Web UI`, with its access; `Agents`, the MCP URL, `· MCP`, with the REST API's under it, unlabeled,
`· REST API`; `Cloud`, the linked
Meko Cloud or `not linked`), then the
commands to run next. A `Web UI` row shows only when the web UI is off or not listening.

### Colors

Meko's rows and `install.sh` share one palette (`internal/spin`, repeated in the script), by role,
so the output reads on a white terminal as on a black one. Blue is picked for the terminal's
background; the rest are base ANSI colors, which every terminal theme tunes for its own background:

| Role | Code | Used for |
|---|---|---|
| Mark, command, link | On a dark background `#79aeff` (256 colors: `111`; 16: `94`), on a light one `#1f5fd1` (`26`; `34`); links also `4` underlined and an OSC 8 link | `◆` `?` `❯` `→`, the dots, commands in hints and in Next, URLs |
| Done | `32` green | `✓`, and the headline's `●` |
| Warning | `1;33` bold yellow (bold, since some themes draw yellow pale on white) | `!` |
| Failed | `31` red | `✗` |
| Secondary | `2` faint | notes after a ` · `, link labels, the picker's descriptions, key hint and coming-soon rows |
| Emphasis | `1` bold, in the terminal's own text color | `meko` in the header, the headline, a question, the picked choice |
| Call to action | `1;97;44` white on blue | the first command under Next |

White (`37`, `97`) and the bright colors (`90`–`97`) are never text on the terminal's own
background, since a light theme draws them pale or not at all; only the call to action, which sets
its own background, is white (`spin`'s `TestPaletteReadsOnWhiteTerminals` checks both files), and
bright blue (`94`) is used only on a dark background with 16 colors.

The background is `MEKO_TERM_BG` (`dark` or `light`) when it's set, else the last field of
`COLORFGBG` (which some terminals set), else what the terminal answers when asked for its
background color (OSC 11, sent with a DA1 query every terminal answers, so the read ends at once,
within a quarter of a second), else dark (`spin.Background`). The query turns echo off and, when
it puts it back, discards what the terminal sent and wasn't read; a reply later than that (over a
slow SSH link) can still show up as typing, so `meko install` discards unread input before each
question (`askTTY`), and Enter at the PATH question still means yes. The 24-bit blues are used when
`COLORTERM` is `truecolor` or `24bit`; otherwise the 256-color ones, which nearly every terminal
has whatever its `TERM` says (SSH usually drops `COLORTERM`); only the consoles and old terminals
(`TERM` `linux`, `vt…`, `ansi`, `cons25`, `sun`) get the theme's own `94` or `34`, which some
themes draw purple. `install.sh` finds the background once and exports `MEKO_TERM_BG`, so `meko
install` doesn't ask again, and `meko` sets it for the commands it runs, so an extension's install
(Kode's `blueCode`, which reads only the variables) draws the same blue.
Colors, links and dots are written only when the output is a terminal, `NO_COLOR` is unset and
`TERM` isn't `dumb`; otherwise the same rows are plain.

- An extension's program is a build from source on PATH or in `~/.local/bin` (`npm link`), else its
  release install's `app/current/bin/<program>`: in its folder in the data folder, then in its home
  from before it moved there (`Catalog.OldHomes`, `~/.agent-k-local`) (`Catalog.Find`). A command on
  PATH or in `~/.local/bin` that runs a release install (a link an older Meko made, which may be
  another data folder's) is passed over for the release's own path. When a registered program is
  gone, `meko start`, `stop`, `meko kode` and `meko present` look for it again this way and save
  what they find in the registry.
- `meko destroy` keeps the extensions' data unless told otherwise (`meko uninstall` removes the
  extensions, and with `--purge` their data, with Meko's, above). With some there (a registered
  extension, or a known one's folder), it lists each one's folder and size (Meko's own size leaves
  out `extensions/`) and asks a second question, whether to uninstall the extensions and delete
  their data too (Kode's sessions and worktrees, with any uncommitted work). `--force` asks
  nothing and keeps them; `--with-extensions` removes them without the second question (with
  `--force`, asking nothing). Removing runs each extension's uninstall first; if one fails,
  nothing of Meko's is removed. Keeping stops Meko only, never the extensions, and moves
  every entry but `extensions/` and `extensions.json` aside while holding the lock (below), so
  the next `meko start` still starts them; their Meko key (the old client token) stops working, so
  it says to run `meko extension install kode` after `meko start`. A data folder with extension
  data and no `meko.db` (Kode installed without Meko) has nothing of Meko's to remove; with
  `--with-extensions` the extensions are uninstalled, their data removed, and the folder too if
  that empties it.

- The catalog (`extensions.Known`) has Kode, Present and DB Migrate, all `Managed`: Meko installs and
  updates them from their own releases, and none ships an installer. Their programs are
  `me_kode`, `me_present` and `me_db_migrate`, so a process list and the services say they're Meko's
  extensions (a release's Node is `node/bin/me_kode` or `node/bin/me_present` too; DB Migrate is one
  Go binary); the extensions, their folders and tarballs are `kode`, `present` and `db-migrate` (tags
  `kode-v*`, `agentk-v*` and `v*`; `present-v*`; `db-migrate-v*`).
- Kode was `agentk` in Meko before (`Catalog.OldNames`). Loading `extensions.json` moves an
  `agentk` entry to `kode`, with its command and Update automatically, but only `Registry.Rename`,
  which serve runs once its release is past probation, writes it back under the new name: a Meko
  rolled back to one that knows only `agentk` still finds it. `Dir` is `extensions/agentk` while
  `extensions/kode` isn't there (Kode moves its own folder once Meko knows the new name, leaving the
  old one as a link, which `extension delete --purge` removes too: `OldDirs`). Older releases are
  found by their `agentk-v` tags and `agentk-<version>-…` tarballs (`App.OldPackages`). `meko
  extension install|update|delete agentk` is refused, saying to run it with `kode`
  (`RenamedError`): no command takes the old name, but `meko _launch` (an older release's launcher
  names it) and the routes an older release's page calls (`/api/v1/extensions/agentk/…`, and a row
  under `agentk` with `renamed_to` in the list, which Meko's own web UI leaves out).
- No program is a command on PATH: people run them through Meko, `meko kode <command>`,
  `meko present <command>` and `meko db-migrate <command>` (`Catalog.Verb`,
  `internal/cli/extcmd.go`), which runs the registered program with what follows, `MEKO_HOME`
  set, on the terminal, and exits as it does. One command works for every extension and data folder (a leading `--data-dir` picks another), and nothing in
  `~/.local/bin` can run another data folder's release by mistake.
- An older Present release still prints "Presenter" in its own output, and an older Kode release
  "AgentK": Meko's status row drops that old title from its headline as it does the new one
  (`Catalog.OldTitles`), and the `meko start` and `meko stop` rows such a release prints keep its
  old title until it updates.
- Present was the extension `presenter` (program `me_presenter`), and nothing moves an install
  from then: its `extensions.json` entry stays, a name Meko no longer knows, which `meko start`
  still starts (and fails to) and `meko extension delete presenter` only forgets. Present's
  `docs/design.md` says how to clear it.
- Kode's program's old names (`Catalog.OldCommands`: `me_koder`, `agentk`, `agent-k-local`).
  Its releases' `bin/` has the first two as links, for the services and older Mekos that run them;
  the last stays in `OldCommands` only so registry entries and `~/.local/bin` links by that name
  are still found and moved. A version
  unpacked before a rename has only its old name: before Meko stages a version or points
  `app/current` at one (an install, an update, a rollback), and at its start for every installed
  one, it adds `bin/<program>` as a link to the old name (`update.App.Adopt`). At its start, once
  its release is past probation, Meko also moves each release install onto `app/current`'s program
  (`Registry.Rename`): an entry that ran a `~/.local/bin` link into this data folder's release (by
  any of its names) or a missing old name runs `app/current/bin/<program>`, and those links go
  (`Catalog.UnlinkCommands`); another data folder's links stay. `meko extension install`,
  `meko extension delete` and `meko destroy --with-extensions` remove such links too.
- `meko extension install <name>` needs a running Meko. When the extension's program is a build
  from source on PATH or in `~/.local/bin`, or already installed (`Catalog.Find`, which also looks
  in Kode's old home `~/.agent-k-local`: `OldHomes`), it's used
  as it is, unless `--version` names a release, which is installed over it. Otherwise, or then,
  Meko picks the newest release with this platform's `<name>-<version>-<os>-<arch>.tar.gz` and
  `SHA256SUMS` (skipping its `bad-versions`), or the one `--version` names (even one rolled back),
  and installs it as Meko installs itself (`update.App`): `SHA256SUMS`'s signature checked
  ([Signed releases](#signed-releases)), the tarball checked against `SHA256SUMS`, unpacked, `bin/<command> version --json` checked to name the version (a Kode
  release from before `--json` prints the bare version, which counts) and the catalog's `CheckArgs`
  run (Kode's `selftest`), into `<data>/extensions/<name>/app/<version>` (owner-only,
  `App.Private`: folders and programs 0700, files 0600, as everything in the data folder), with
  `app/current` pointing at it. Without `GITHUB_TOKEN` or a signed-in
  `gh`, a refusal from GitHub says why: GitHub's 60 API calls an hour for a caller with no token are
  spent (it names when they come back), or, for a 401, 403 or 404, the repo may be private;
  either way it offers signing in (`update.tokenlessHint`). Then it runs
  `<program> install --meko-url <url> --meko-key <client token>` on the terminal, with
  `--non-interactive` without one, and whatever followed `--` on the command line (Kode's
  `--agent claude|opencode|kiro`, `--install-deps`, `--no-install-deps`). Kode's install checks
  its prerequisites (git, curl, a coding agent, Meko's setup for the agents; gh is optional and
  not offered) with the `deps.sh` its release carries, asking before it installs any, and sets up
  its services. A Kode
  from before `--meko-url` is refused with a message, rather than failing on the flag. Then it
  registers the extension's `app/current/bin/<program>`. Uninstalls are
  `me_kode uninstall --purge --delete-worktrees --non-interactive` and
  `me_present uninstall --purge --non-interactive` and `me_db_migrate uninstall --purge
  --non-interactive`, which remove the extension's folder,
  releases and all (`meko destroy --with-extensions` then removes any `~/.local/bin` link an older
  Meko made):
  Present's decks stay in their Meko datapacks.
- `meko extension update <name>` (and the Extensions page's **Update**) moves a release install Meko
  made to the newest release, and `--all` does so for every installed extension, going on past one
  that fails (the exit code says whether any did). `--check` only looks, and with no release for
  this platform (or only rolled-back ones) it says so. `--auto=on|off` sets the extension's
  **Update automatically** and updates nothing. A command that isn't Meko's release install (a build
  from source) is refused, and so is a Kode still in its old home, which Meko updates once it has
  moved into the data folder (it moves itself at its next start). The update is
  `extensions.Update`, the one place every update of an extension goes through:
  - The version to roll back to is the current one, unless that's still on probation (its own
    update's record names it): then it's the one that update replaced, the last known to work.
  - It deletes the other versions, except any in use (below), and stages the new one beside them.
  - With the catalog's `RestartArgs` (Kode's `me_kode restart`, which restarts only its server, so
    its session host and every session in it keep running), it switches `app/current` while the
    extension runs, with `update-pending.json` written (`App.Switch`), then runs them; they return
    once the extension answers. Without (Present), it stops the extension, switches, and starts
    it again, up to four times; a switch that fails starts the old version again.
  - If `app/current` then names the old version, `meko _launch` rolled the new one back, and the
    update fails saying so, and whether the old version started.
  - It needs no running Meko, and holds the update lock (below).
- **Probation for extensions** is Meko's, through `meko _launch <name> <launcher> <args>`. An
  extension's launcher (its release's `bin/<command>`) hands its long-running commands to it when
  `meko _launch --supported` succeeds (it finds `meko` on PATH, in `~/.local/bin` or in Meko's
  `app/current/bin`), and runs them itself otherwise, saying a failed update won't roll back.
  `meko _launch --supported <name>` also says whether this Meko knows the extension by that name
  (Kode's launcher passes `kode`, else `agentk`, its name in a Meko from before). Meko
  sets `MEKO_LAUNCHED=1`, so the launcher it runs doesn't hand over again. For a command in the
  catalog's `Probation` (`serve`) it applies Meko's own rules (`App.Started`, `RollBack`, `Uncount`,
  `Healthy`): it counts each start of the version on probation, rolls back on the start after three
  failed ones (`app/current` back, the version into `bad-versions`, the old version run instead),
  runs the launcher as its child with signals passed on and `MEKO_UPDATED_FROM` set while on
  probation, takes a clean end off the count (exit 0, a `CleanExits` code such as Kode's 75,
  or a stop it passed on), and after 5 minutes clears the record and prunes. Other commands
  (Kode's `host`) it execs in its own place. Either way it holds a shared `flock` on
  `<app>/<version>/.in-use` while the process runs (`App.LockInUse`), and pruning skips a version
  whose lock is held (`App.InUse`): Kode's session host keeps running across server updates, from
  the version it started with, and node-pty needs that folder. A host started before `_launch`
  existed, or by Kode's server without services (`node cli.js host`, not through the launcher),
  holds no lock, so pruning also keeps the version a live process names in the catalog's
  `RunningRecords` (Kode's `run/host.json`: `pid` alive, `appDir` or `version`; `App.Running`). A launcher outside an app folder (a
  build from source) is just run. Kode's own updater once kept `update-pending.json` and
  `bad-versions` in its home: Meko moves such a record into `app/` and counts those bad versions too
  (`App.Legacy`), and adds rolled-back versions to both lists, which a version from before still
  reads.
- **Checks and automatic updates.** The checks that look for Meko's releases ([below](#updates-and-rollback))
  find the extensions' too, from the same list (`Updater.Extensions`, `extensions.Check`), and
  record them in `update.json` under `extensions`; a Meko built from source runs checks for the
  extensions alone (`Updater.ExtensionsOnly`). After a scheduled check that doesn't restart into a new
  Meko, each extension whose **Update automatically** is on (`auto_update` in `extensions.json`;
  missing is on, unless Kode's own `config.toml` still has its old `[update] channel = "off"`,
  which Meko then saves as off: `Catalog.LegacyUpdatesOff`) and that has a newer release is updated as its Extensions-page job, marked
  `auto`. One whose last update is still on probation waits, and so does one that says it's busy:
  the catalog's `BusyArgs` (Present's `me_present _busy`, true while a talk is live) exit 0,
  within 15 s. It's tried again at the next check. Updates someone asks for never wait. When Meko
  installs its own update, it restarts first, and the new Meko's first check, a minute later,
  updates the extensions (a Meko on probation still checks; it only installs no update of its
  own until the probation ends): the same order as `meko update`, which updates Meko, then runs the new
  `meko extension update --all`. `[update] channel = "off"` stops all of it; `[update] auto` is
  Meko's own.
- **The update lock.** Every update, Meko's and the extensions', scheduled or asked for, holds the
  data folder's update lock (`update.Lock`): a mutex in `serve` and a `flock` on `run/update.lock`,
  which `meko update`, `extension update` and `extension install` take in their own processes. A
  second update while one runs is refused (the Status page's `UPDATE_BUSY`, "another update is
  running" on the command line), and a scheduled check skips its turn.
- A command npm installed (`npm link`, `npm install -g`: Present from source) is a
  `#!/usr/bin/env node` script in the bin folder of the Node that installed it, and the login
  service's PATH has no such Node (launchd's is `/usr/bin:/bin:/usr/sbin:/sbin`), or an older one.
  So when an extension's command sits in a folder that holds a `node`, Meko runs it (`start`,
  `stop`, `status`, `_handoff`, its uninstall, and its `install` from `extension install` or the
  Extensions page) with that folder first on PATH (`extensions.CommandEnv`).
- An extension whose catalog entry has `WebUI` (Kode, Present) is served to browsers by Meko at
  `/ext/<name>/`, on the unix socket `<command> _handoff --json` names; at every start, that handoff
  also brings over the access and certificate the extension had when it served browsers
  itself (never its port; its old login is ignored) ([web.md](web.md#the-handoff-from-kode)). Kode listens only on its socket.
- `meko start` starts the extensions after Meko; `meko stop` stops them first (`me_kode stop`
  ends Kode's sessions too; they resume on start), unless given `--keep-extensions`. An
  extension that fails is reported, and the rest go on. `meko restart`, Meko's updates and crashes
  never touch them: they have their own services (Kode) or processes (Present), and an
  extension restarts only for its own update.
- `meko extension delete <name>` removes an extension (`runDeleteExtension`). After asking (unless
  `--force`), and holding the update lock (which keeps updates and release downloads out, not an
  install's own setup), it runs the catalog's `RemoveArgs` (`uninstall --non-interactive`: the
  extension stops and removes its services, and Kode's sessions end), removes
  `<data>/extensions/<name>/app` and any `~/.local/bin` link an older Meko made into it, and unregisters it. Its data
  stays. With `--purge` it runs `UninstallArgs` instead and removes `<data>/extensions/<name>`, as
  `meko destroy --with-extensions` does for every extension. If the extension's uninstall fails,
  nothing is removed. If a version still runs after it (`App.Live`: a session host whose stop
  failed), the releases and the registration stay, and it says what runs. Meko removes only the
  links into its releases, by any of the program's names (`Catalog.UnlinkCommands`), never a build
  from source, but the extension's own uninstall may remove its old links: Kode's removes
  `~/.local/bin/me_kode`, `me_koder`, `agentk` and `agent-k-local`
  whatever they point to, a link into another data folder's release too. A registered extension Meko
  doesn't know is only forgotten. A damaged extension (registered, but its command is missing and
  `Catalog.Find` doesn't find it again; `meko start`, `stop` and `update` say so, naming this
  command) has no uninstall to run, so its services, if any, stay: a plain delete removes its
  releases and forgets it, and `--purge` is refused, since such a service may still use its folder.
  The same goes for a `--purge` after a plain delete, which left no command to run: installing it
  again first lets the purge run its uninstall.
- `meko extension list` shows every known extension and its state without a running server: it
  runs each installed one's `status` at once (`StatusTimeout` each), reads the release installed and
  the last check's `update.json`, and looks for a missing command again without saving what it finds.
- The web UI's Extensions page runs the same install and update, the extensions' `start` and
  `stop`, Check now and Update automatically, from the server, without a terminal
  ([web.md](web.md)). Kode's own page shows its update and its switch through the same routes.
- Kode's key is Meko's client token, as every client's is ([api.md](api.md#auth)). The Meko Cloud
  link is Meko's too: extensions read it from `meko token --json` and hear of a change on their
  socket ([cloud.md](cloud.md)).

## Updates and rollback

A release install's app folder:

```
~/.local/share/meko/app/     ($XDG_DATA_HOME/meko/app), outside the data folder
  <version>/                 one per installed release, each with bin/meko and VERSION
  current -> <version>       what the service runs
  service/meko               what the launchd service runs: execs current/bin/meko
  update-pending.json        an update on probation
  setup-pending              meko install's setup of this version, until its server answers
  bad-versions               versions rolled back; never offered again
```

`internal/update`:

- **Checks** run inside `serve` a minute after start, then every `[update] interval_hours` (6). The
  client lists the repo's newest 100 releases through GitHub's API with `GITHUB_TOKEN` or `gh auth
  token`, or with no token on a public repo, within GitHub's 60 API calls an hour for a caller
  with none (looked for in Homebrew's folders and `~/.local/bin` too, since a service starts with a
  short PATH). It takes the token again at each check, so `gh auth login` reaches a running
  server without a restart. A token GitHub refuses (a 401: expired, or gh's keyring token after
  its sign-in lapsed) is dropped and the call made again without one, since GitHub refuses a bad
  token even on a public repo; if that fails too, the error says to sign in again. It picks the
  newest stable `meko-v*` release with this platform's tarball and
  `SHA256SUMS` that isn't in `bad-versions`. What it found goes to `<data>/update.json`, which
  `meko status` shows.
- **Applying** happens on its own only under the service (`MEKO_SERVICE`) with `[update] auto`
  (default true); a server started by hand only reports updates. `meko update` installs one now, and
  so does **Update** on the web UI's Status page, through the running server's own updater
  ([web.md](web.md)): under the service, `serve` exits 0 as for an automatic update; started by
  hand, it execs the new `app/current/bin/meko` in its own place once it has stopped.
  Staging downloads the tarball, `SHA256SUMS` and `SHA256SUMS.sig` beside the installed versions,
  checks the signature ([Signed releases](#signed-releases)), then the checksum,
  unpacks it (refusing entries or links outside its folder), and runs the new
  `bin/meko version --json`, which must name the version: a binary that can't run here never
  becomes current. Then `update-pending.json` records `{from, to, schema, attempts}`, `app/current`
  is repointed atomically, and `serve` exits 0 for the service manager to start the new version.
- **Probation**: each start of the pending version counts an attempt (a clean stop takes it back);
  5 minutes up finishes the update, prunes versions older than the one it replaced, and makes
  `~/.local/bin/meko-cli` if it isn't there ([above](#install)). Until then
  the scheduled checks still run, and install the extensions' updates, but no update of Meko's.
- **Rollback**: the 4th start of a version that failed 3 times puts back the previous one. If the
  new version migrated the database, `store.RestoreBackup` moves the upgraded file and its WAL aside
  to `meko.db.failed-<schema>` and copies back the `meko.db.bak-<schema>` the migration made; writes
  since the upgrade are only in the file moved aside. Then `app/current` goes back, the version goes
  into `bad-versions`, a WARN goes to `meko.log` and `service.log`, and the old binary is `exec`ed in
  its place.
- While an update is on probation, deleting a knowledge file leaves its bytes on disk
  (`memory.Options.KeepDeletedFiles`): a rollback restores rows from before the update, and they
  must still find their files. The sweep at a start after the update is done removes them.
- `[update] channel = "off"` stops the scheduled checks (Check now and Update on the Status page still work, as `meko update` does); `[update] repo` (or `MEKO_UPDATE_REPO`, default `yugabyte/meko`: `update.DefaultRepo`) points at a fork, whose releases Meko's keys didn't sign, so it also needs `[update] require_signature = false` (or `MEKO_UPDATE_REQUIRE_SIGNATURE=false`). With that setting off, a release with no signature, or one by a key Meko doesn't know, installs with a warning once it's staged: a `!` row in `meko update`, `meko extension install` and `meko extension update`, and in the Extensions page's job output, and a WARN in `meko.log` for every one `serve` installs (Meko's own updates, and the extensions' automatic updates and Extensions page actions). A release refused at a later check gets no warning.

## Secrets

`internal/secrets` keeps the client token and the Meko Cloud link's key (`meko_cloud_key`, [cloud.md](cloud.md)), and is where provider keys and connector tokens will go. `[secrets] store` (`MEKO_SECRETS`) picks the store:

- `keychain`, the default on macOS: generic passwords in the login Keychain, service
  `com.yugabyte.meko`, account `<data folder>/<name>`, through `/usr/bin/security`. The value is
  written through `security -i` on stdin, never as an argument, and read back to check it, since
  `security -i` doesn't report a failed command in its exit status. The item's access list names
  Apple's `security`, which never changes, so an updated, unsigned `meko` meets no Keychain prompt.
  The trade-off: any process of the user can read it through `security`, as it could a 0600 file,
  but it's encrypted at rest and locked while the user is logged out.
- `file`, the default elsewhere: `<data>/secrets/<name>`, 0600 in a 0700 folder. Secret Service is
  missing on most servers, and locked at boot when lingering starts Meko before login.

The client token stays in `client.token` with the file store. With the Keychain, an existing
`client.token` moves into it the first time it's read, and a new token is added without `-U`
(`Keychain.Add`), which refuses an item that's already there: `serve` and `meko token` making one at
once agree on the first, as the file store's hard link makes them. A Keychain that refuses (locked, as over SSH)
makes `serve` wait and retry every 10 s instead of exiting, so launchd doesn't restart it in a loop.
Changing the store doesn't move secrets: the client token is made again.

## Tests

- `internal/service`: unit and plist rendering (quoting, escaping, the data folder read back), and
  the launchctl and systemctl calls through a fake runner.
- `internal/secrets`: the file store's permissions; the Keychain store against a fake `security`
  that logs its arguments (the secret never appears), its error message, and on macOS a real
  Keychain file of the test's own.
- `internal/update`: release picking, staging against a fake GitHub API, the signature (good, bad,
  by an unknown key, missing, with `require_signature` on and off; malformed files; Meko's own keys
  parsing; a signature `openssl` made, where it has `-rawin`), checksum and binary
  checks, unsafe tarballs, switching, three failed starts then rollback, a clean stop not counting,
  probation and pruning; the web UI's install (restarting once switched, nothing newer, a failed
  one) and its lock against the scheduled checks.
- `internal/store`: `RestoreBackup` undoes a real upgrade.
- `internal/cli`: `install` with a fake service manager, start, stop and restart through it,
  extensions run on start and stop but not restart or `--keep-extensions`, `uninstall` and
  `--purge`, `extension install` with an installed `agent-k-local` (a Kode from before the rename) and from a fake release (signed with a test key, and an unsigned one refused, then installed with the setting off),
  `extension list` (states, damaged, a slow status) and `extension delete` (keeping or purging the
  data, a refused or failing one, a damaged one and its refused purge, a release still in use, an
  unknown one), `meko update` running the new meko's
  `extension update --all`,
  `logs` merging and following across rotation, `token --json`, `version --json`, and an update
  from the Status page's route ending `serve` with an exec of the new version, or under the
  service a clean exit.
- `scripts/install_test.go`: the installer with a fake curl: unpacking and running `meko install`
  with the `MEKO_INSTALL_*` variables, the header, "up to date", `--reinstall`, an upgrade, curl
  alone (a signed-in `gh` never run, `GITHUB_TOKEN` never sent), failed downloads, plain output off
  a terminal, a bad checksum, Kode's flags refused, Intel Macs and macOS 13 refused, too little
  disk space, an unpacked release reused, and a pending setup finished.
- `internal/cli/install_run_test.go` and `pick_linux_test.go`: the PATH line added once and
  removed, a port the user chose failing before the service is written, the headline's elapsed time and
  the picker's line off a terminal, an upgrade's rows, the context engine's wait and its timeout, and
  the extension picker on a pseudo-terminal (the coming-soon rows skipped, skip, Ctrl+C, a number
  ignored, a failed install, a detail cut at 80 columns, an installed Kode left out);
  `cloud_test.go`: the picker's keys and rows (`pickKeyPress`, `pickLines`).
- `internal/cli/install_fail_test.go`: a taken port moved to the next free one in `config.toml`, a
  server that can't start (its error and log, the service stopped, the setup left to finish, call
  home's report without the error's text), an upgrade on probation rolled back, a finished setup,
  and the service manager's check; `agent_test.go`: agents following a change of port.
  `config_test.go`: `SetPickedPort` on each shape of `config.toml`, and a chosen port refused.
- The context engine: offline loading never downloads, for the embedder and the reranker.
- Each release build runs `scripts/smoke-release.sh` on its own platform.

Not covered automatically: a real launchd or systemd service (`meko install` writes the user's own
service), a real update from GitHub, and the Keychain under launchd. Check them by hand
on a fresh Mac and Linux machine: a reboot, an update (from `meko update` and from the Status
page, with and without the service), a forced rollback and `meko stop` with Kode.
