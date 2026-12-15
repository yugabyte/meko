// me_db_migrate is DB Migrate, a Meko extension: it migrates fleets of SQL Server databases
// to Postgres in Meko Cloud, assess → plan → translate → test → apply → migrate → verify, within a slot budget and
// simplest first, and learns through Meko datapacks so each migration makes the next cheaper.
//
// Meko runs it through its extension contract (start, stop, status, install, uninstall,
// version --json, _handoff --json) and serves its UI at /ext/db-migrate/. People run it
// as `meko db-migrate <command>`. `meko db-migrate mcp` is the factory MCP for agents; the other commands
// are a person's (the CLI is a client of the server).
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/answer"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/factory"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/orchestrator"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/samples"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/server"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/store"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
)

// Version is stamped at build time.
var Version = "0.1.0-dev"

//go:embed all:web
var webFS embed.FS

const title = "DB Migrate"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	// A host can run more than one Meko (a release in ~/.meko and a dev build elsewhere). Meko sets
	// MEKO_HOME on every extension command it runs; a person's shell must say which Meko it means
	// too, instead of landing in ~/.meko by default.
	switch cmd {
	case "version", "selftest", "help", "-h", "--help":
	default:
		if os.Getenv("MEKO_HOME") == "" && os.Getenv("DB_MIGRATE_HOME") == "" {
			fmt.Fprintln(os.Stderr, "db-migrate: MEKO_HOME isn't set, so it's unclear which Meko this factory belongs to.\n"+
				"  Run it as meko db-migrate <command>, which sets it, or set MEKO_HOME to that Meko's data folder.")
			os.Exit(2)
		}
	}
	cfg := config.Load()
	var err error
	switch cmd {
	case "serve":
		handToMeko(args)
		err = serve(cfg)
	case "start":
		err = start(cfg)
	case "stop":
		err = stop(cfg)
	case "restart":
		if err = stop(cfg); err == nil {
			err = start(cfg)
		}
	case "status":
		err = status(cfg, args)
	case "install":
		err = install(cfg, args)
	case "uninstall":
		err = uninstall(cfg, args)
	case "version":
		if len(args) > 0 && args[0] == "--json" {
			err = json.NewEncoder(os.Stdout).Encode(map[string]string{"version": Version, "name": "db-migrate", "command": "db-migrate"})
		} else {
			fmt.Println("db-migrate", Version)
		}
	case "_handoff":
		err = json.NewEncoder(os.Stdout).Encode(map[string]any{"socket": cfg.Socket(), "legacy": nil})
	case "selftest":
		err = selftest()
	case "ui":
		urls := uiURLs(cfg)
		if len(urls) == 0 {
			err = errors.New("Meko's web UI isn't running, and the factory has no port of its own (DB_MIGRATE_ADDR): start Meko (meko start)")
			break
		}
		fmt.Printf("%s: %s\n", title, strings.Join(urls, "  ·  "))
	case "mcp":
		err = runMCP(cfg)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = runClient(cfg, cmd, args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "db-migrate:", err)
		os.Exit(1)
	}
}

const usage = `meko db-migrate: DB Migrate (a Meko extension)

Run every command as meko db-migrate <command>.

Extension contract (Meko runs these):
  start | stop | restart | status [--json] | serve
  install --meko-url URL --meko-key KEY [--non-interactive] | uninstall [--purge]
  version [--json] | _handoff --json | selftest | ui

Agents:
  mcp                                   the factory MCP over stdio (claude mcp add db-migrate -- meko db-migrate mcp)

A person's commands (clients of the running server). --project names the project a command is
about; with one project it can be left out:
  project create NAME [--copy-policy-from PROJECT]
                                        a project: one migration effort, with its own policy, fleets and datapacks
  project list | project delete --yes NAME
  board [--project P] [--fleet F]       the fleet board
  wait [--project P] [--timeout SECONDS]  until nothing runs and statuses stop changing
  submit [--project P] --fleet F [--connection CONN --db DB[:name][,…]] [--sample NAME] [SCHEMA_DIR…]
                                        source databases, one or many, into a fleet (made on first use):
                                        from folders of SQL schema files (schema.sql, with stats.json if you have it),
                                        from a sample that ships with the factory (--sample subscriptions),
                                        or from a live server. CONN: sqlserver://user:pass@host:port, saved:NAME
                                        (a connection the project has used), or env:NAME (set on the server).
                                        Each goes to its own target database: Postgres in Meko Cloud.
                                        Schema files and samples are schema only: they finish at apply
  show ID | log ID                      one migration (ID is FLEET/NAME); its Meko trace
  tasks [list|show N|answer N FILE]     agent tasks
  review [list|show N|accept N|edit N --sql S|--file F|reject N] [--note TEXT]
  rules [--project P] [--fleet F] [--seed] | rule SIG
  promote --to fleet|global --fleet F (--all | ID…)
  release [--project P] [--fleet F] [ID…] | retry ID | cancel ID
  connection ID                         the connection string of a migration's target database (with its password)
  delete-cluster --yes FLEET…           delete a fleet's target cluster and every database in it, freeing its cores
  policy [show] [--project P] [--fleet F] | policy set [--scope project|fleet] [--project P] [--fleet F] PATH VALUE
  gaps [list|report] [--project P] [--fleet F] [--status S]
  kpis [--fleet F] | label NAME         KPIs by run; name the run what follows belongs to
  init                                  make the shared translation rules (the server does this when it starts)
  reset --yes                           delete every project and everything the factory wrote
`

// ---- serve: the server, its orchestrator and answerers ----

func newLogger(cfg config.Config) (*slog.Logger, *os.File, error) {
	if err := os.MkdirAll(cfg.Path("logs"), 0o700); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(cfg.Path("logs", "server.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return slog.New(slog.NewTextHandler(f, nil)), f, nil
}

func serve(cfg config.Config) error {
	// A second server would run a second orchestrator on the same database.
	if socketAnswers(cfg) {
		return fmt.Errorf("another DB Migrate is serving %s", cfg.Socket())
	}
	// The pid file goes last, once everything else is closed: stop waits for this process to exit,
	// and a pid file that outlives the store says it's still shutting down.
	pidFile := cfg.Path("run", "server.pid")
	defer removeIfNames(pidFile, os.Getpid())
	launcherFile := cfg.Path("run", "launcher.pid")
	defer removeIfNames(launcherFile, os.Getppid())
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	log, lf, err := newLogger(cfg)
	if err != nil {
		return err
	}
	defer lf.Close()
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return err
	}
	defer st.Close()
	mc, err := meko.Open()
	if err != nil {
		return err
	}
	ts := &tasks.Store{St: st}
	lc := &llm.Client{Backend: ts}
	env := mf.NewEnv(cfg, st, mc, lc)
	env.Rules = st.Rules()
	env.Tasks = ts
	env.Command = "meko db-migrate"
	env.Warn = func(format string, a ...any) { log.Warn(fmt.Sprintf(format, a...)) }
	lc.OnUsage = stages.RecordUsage(env)
	env.Monitor.Suggest = stages.Suggest(env)
	orch := &orchestrator.Orchestrator{Env: env, Tasks: ts, Log: log}
	f := &factory.Factory{Env: env, Tasks: ts, Orch: orch}
	f.LoadLabel(ctx)
	// The projects' datapacks, and what they share (the global rules). Meko may not be up yet: a
	// project's creation tries again.
	go func() {
		if _, err := f.Init(ctx); err != nil {
			log.Warn("datapacks not ready yet", "error", err)
		}
	}()
	web, err := fs.Sub(webFS, "web/dist")
	if err != nil {
		return err
	}
	if _, err := fs.Stat(web, "index.html"); err != nil {
		web = nil
	}
	// The sample databases, as folders a person can open and copy. Rewritten when they differ from
	// this binary's, so they always match the installed version.
	if err := samples.Install(cfg.Path("samples")); err != nil {
		log.Warn("sample databases not written", "error", err)
	}
	srv := &server.Server{F: f, Log: log, Web: web}
	_ = os.MkdirAll(cfg.Path("run"), 0o700)
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
	// On probation meko _launch runs this server as its child, and holds the release's in-use lock
	// until it exits itself: stop signals it, so it counts the stop as one, and waits for it too.
	if os.Getenv("MEKO_LAUNCHED") != "" && isLauncher(os.Getppid()) {
		_ = os.WriteFile(launcherFile, []byte(strconv.Itoa(os.Getppid())), 0o600)
	} else {
		_ = os.Remove(launcherFile)
	}
	go func() {
		if err := orch.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("orchestrator stopped", "error", err)
		}
	}()
	go (&answer.Runner{Env: env, Tasks: ts, Log: log}).Run(ctx)
	log.Info("serving", "socket", cfg.Socket(), "addr", cfg.Addr, "version", Version)
	return server.Listen(ctx, srv.Handler(), cfg.Socket(), cfg.Addr, log)
}

// selftest checks what a release can get wrong before Meko switches to it (the catalog's
// CheckArgs): the UI is embedded, and SQLite opens and takes the schema in a scratch folder.
func selftest() error {
	if _, err := fs.Stat(webFS, "web/dist/index.html"); err != nil {
		return errors.New("selftest: the UI isn't embedded (build it with make web)")
	}
	dir, err := os.MkdirTemp("", "db-migrate-selftest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(filepath.Join(dir, "selftest.db"))
	if err != nil {
		return fmt.Errorf("selftest: SQLite: %w", err)
	}
	defer st.Close()
	var one int
	if err := st.DB.QueryRow(context.Background(), "select count(*) + 1 from migrations").Scan(&one); err != nil || one != 1 {
		return fmt.Errorf("selftest: SQLite: %v", err)
	}
	fmt.Printf("DB Migrate %s selftest ok\n", Version)
	return nil
}

// removeIfNames removes a pid file if it still names pid (a newer server may have written its own).
func removeIfNames(path string, pid int) {
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(pid) {
		_ = os.Remove(path)
	}
}

// ---- the extension contract ----

// handToMeko hands serve to Meko (meko _launch), which runs it again as its child with
// MEKO_LAUNCHED set: after an update it counts the new version's starts, rolls back one that fails
// three times, and finishes the update once it has served 5 minutes (as Meko does for itself and
// for Kode and Present). It returns, and serve runs here, when Meko already launched it, or there's
// no meko whose _launch knows db-migrate (none, or one from before DB Migrate, whose _launch would refuse
// the name after this process is gone); Meko just runs a build from source.
func handToMeko(args []string) {
	if os.Getenv("MEKO_LAUNCHED") != "" {
		return
	}
	m := findMeko()
	exe, err := os.Executable()
	if m == "" || err != nil || exec.Command(m, "_launch", "--supported", "db-migrate").Run() != nil {
		fmt.Fprintln(os.Stderr, "db-migrate: no meko that can launch db-migrate was found, so a failed update won't roll back")
		return
	}
	argv := append([]string{m, "_launch", "db-migrate", exe, "serve"}, args...)
	err = syscall.Exec(m, argv, os.Environ())
	fmt.Fprintln(os.Stderr, "db-migrate: meko _launch:", err)
}

func pid(cfg config.Config) int {
	b, err := os.ReadFile(cfg.Path("run", "server.pid"))
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if p <= 0 || syscall.Kill(p, 0) != nil || !isServer(p) {
		return 0
	}
	return p
}

// serveArgs matches a server's command line under either of its names: me_db_migrate, the program
// a release installs, and db-migrate, the name people and Meko use. Neither name contains the other.
var serveArgs = regexp.MustCompile(`(me_db_migrate|db-migrate) serve(\s|$)`)

// isServer is whether process p is a DB Migrate server: one that crashed or was killed leaves its pid
// file, and the pid can belong to another process by now.
func isServer(p int) bool {
	out, err := exec.Command("ps", "-p", strconv.Itoa(p), "-o", "args=").Output()
	return err == nil && serveArgs.Match(out)
}

// launcherPid is the meko _launch that runs the server on probation, or 0.
func launcherPid(cfg config.Config) int {
	b, err := os.ReadFile(cfg.Path("run", "launcher.pid"))
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if p <= 0 || syscall.Kill(p, 0) != nil || !isLauncher(p) {
		return 0
	}
	return p
}

var launchArgs = regexp.MustCompile(`_launch db-migrate\s`)

// isLauncher is whether process p is meko _launch running DB Migrate.
func isLauncher(p int) bool {
	out, err := exec.Command("ps", "-p", strconv.Itoa(p), "-o", "args=").Output()
	return err == nil && launchArgs.Match(out)
}

// waitGone waits up to d for alive to turn false, and says whether it did.
func waitGone(alive func() bool, d time.Duration) bool {
	for end := time.Now().Add(d); alive(); {
		if time.Now().After(end) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// socketAnswers is whether a server answers on the socket (a file left by one that was killed doesn't).
func socketAnswers(cfg config.Config) bool {
	c, err := net.DialTimeout("unix", cfg.Socket(), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func summary(mark, msg string) {
	fmt.Printf("  %s %-15s %s\n", mark, title, msg)
}

func start(cfg config.Config) error {
	return startQuiet(cfg, false)
}

// startQuiet is start, saying nothing when quiet (install says where to open it instead).
func startQuiet(cfg config.Config, quiet bool) error {
	if p := pid(cfg); p != 0 {
		if quiet {
			return nil
		}
		if os.Getenv("MEKO_SUMMARY") == "1" {
			summary("✓", "already running")
		} else {
			fmt.Printf("%s is already running (pid %d)\n", title, p)
		}
		return nil
	}
	if err := os.MkdirAll(cfg.Path("logs"), 0o700); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(cfg.Path("logs", "serve.out"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	c := exec.Command(exe, "serve")
	c.Stdout, c.Stderr = out, out
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// The server is handed to meko _launch afresh (handToMeko): a MEKO_LAUNCHED this shell got from
	// another extension's server (a terminal in a Kode session has Kode's) would skip that.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "MEKO_LAUNCHED=") {
			c.Env = append(c.Env, kv)
		}
	}
	if err := c.Start(); err != nil {
		return err
	}
	_ = c.Process.Release()
	for i := 0; i < 100; i++ {
		if socketAnswers(cfg) && pid(cfg) != 0 {
			if quiet {
				return nil
			}
			if os.Getenv("MEKO_SUMMARY") == "1" {
				summary("✓", "started; UI at "+extPath)
			} else if cfg.Addr != "" {
				fmt.Printf("%s started: http://%s/ (and %s through Meko)\n", title, cfg.Addr, extPath)
			} else {
				fmt.Printf("%s started: %s in Meko's web UI\n", title, extPath)
			}
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("the server didn't come up; see %s", cfg.Path("logs", "serve.out"))
}

func stop(cfg config.Config) error {
	p := pid(cfg)
	if p == 0 {
		if os.Getenv("MEKO_SUMMARY") == "1" {
			summary("✓", "not running")
		} else {
			fmt.Printf("%s is not running\n", title)
		}
		return nil
	}
	// Wait for the processes themselves, not the pid file: until they exit, the server holds its
	// store, and it or the meko _launch that runs it on probation holds the release's in-use lock,
	// which meko extension delete checks right after. On probation the signal goes to meko _launch,
	// which passes it on and so doesn't count the stop as a failed start.
	l := launcherPid(cfg)
	target := p
	if l != 0 {
		target = l
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	alive := func() bool { return syscall.Kill(p, 0) == nil || (l != 0 && syscall.Kill(l, 0) == nil) }
	if !waitGone(alive, 10*time.Second) {
		_ = syscall.Kill(p, syscall.SIGKILL)
		waitGone(alive, 5*time.Second)
		// Its own cleanup never ran, so the pid files are left for this to remove.
		_ = os.Remove(cfg.Path("run", "server.pid"))
		_ = os.Remove(cfg.Path("run", "launcher.pid"))
	}
	if os.Getenv("MEKO_SUMMARY") == "1" {
		summary("✓", "stopped; migrations resume from their saved stage on the next start")
	} else {
		fmt.Printf("%s stopped\n", title)
	}
	return nil
}

func status(cfg config.Config, args []string) error {
	p := pid(cfg)
	if len(args) > 0 && args[0] == "--json" {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"running": p != 0, "pid": p, "socket": cfg.Socket(), "addr": cfg.Addr, "version": Version})
	}
	// Meko's status shows the headline in the extension's row, without its mark and title, and
	// reads running from the exit status (3 when stopped, as Kode and Present).
	if os.Getenv("MEKO_SUMMARY") == "1" {
		if p == 0 {
			fmt.Printf("✗ %s %s isn't running\n", title, Version)
			os.Exit(3)
		}
		fmt.Printf("✓ %s %s is running (pid %d)\n", title, Version, p)
		return nil
	}
	if p == 0 {
		fmt.Printf("%s is not running (home %s)\n", title, cfg.Home)
		os.Exit(3)
	}
	where := extPath + " in Meko's web UI"
	if cfg.Addr != "" {
		where = "http://" + cfg.Addr + "/ and " + where
	}
	fmt.Printf("%s is running (pid %d): %s · socket %s\n", title, p, where, cfg.Socket())
	return nil
}

func uninstall(cfg config.Config, args []string) error {
	if err := stop(cfg); err != nil {
		return err
	}
	for _, a := range args {
		if a == "--purge" {
			fmt.Println("deleting", cfg.Home)
			return os.RemoveAll(cfg.Home)
		}
	}
	return nil
}
