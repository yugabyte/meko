package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
)

// A pid file can name a process that isn't a DB Migrate server (the server crashed and the pid was
// reused): stop must not kill it, and start must not take it for a running server.
func TestPidIsADBMigrateServer(t *testing.T) {
	cfg := config.Config{Home: t.TempDir()}
	_ = os.MkdirAll(cfg.Path("run"), 0o700)
	other := exec.Command("sleep", "30")
	server := exec.Command("sh", "-c", "sleep 30; :", "me_db_migrate", "serve")
	for _, c := range []*exec.Cmd{other, server} {
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		defer func(c *exec.Cmd) { _ = c.Process.Kill(); _ = c.Wait() }(c)
	}
	for _, tc := range []struct {
		p    int
		want bool
	}{{other.Process.Pid, false}, {server.Process.Pid, true}} {
		_ = os.WriteFile(cfg.Path("run", "server.pid"), []byte(strconv.Itoa(tc.p)), 0o600)
		if got := pid(cfg) != 0; got != tc.want {
			t.Errorf("pid %d: running = %v, want %v", tc.p, got, tc.want)
		}
	}
}

// On probation stop signals meko _launch, which passes the signal on and holds the release's
// in-use lock until it exits itself: stop returns only once both are gone.
func TestStopWaitsForMekoLaunch(t *testing.T) {
	cfg := config.Config{Home: t.TempDir()}
	_ = os.MkdirAll(cfg.Path("run"), 0o700)
	server := exec.Command("sh", "-c", "trap 'exit 0' TERM; while :; do sleep 0.05; done", "me_db_migrate", "serve")
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	// Like meko _launch: on SIGTERM it signals its child, then takes a while to exit.
	launcher := exec.Command("sh", "-c", "trap 'kill $SRV; sleep 0.5; exit 0' TERM; while :; do sleep 0.05; done",
		"meko", "_launch", "db-migrate", "me_db_migrate", "serve")
	launcher.Env = append(os.Environ(), "SRV="+strconv.Itoa(server.Process.Pid))
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	done := map[string]chan struct{}{}
	for name, c := range map[string]*exec.Cmd{"server": server, "launcher": launcher} {
		ch := make(chan struct{})
		done[name] = ch
		go func(c *exec.Cmd) { _ = c.Wait(); close(ch) }(c) // reaped, so a pid that exited is gone
		defer func(c *exec.Cmd) { _ = c.Process.Kill() }(c)
	}
	_ = os.WriteFile(cfg.Path("run", "server.pid"), []byte(strconv.Itoa(server.Process.Pid)), 0o600)
	_ = os.WriteFile(cfg.Path("run", "launcher.pid"), []byte(strconv.Itoa(launcher.Process.Pid)), 0o600)
	if launcherPid(cfg) != launcher.Process.Pid {
		t.Fatal("the launcher isn't taken for meko _launch")
	}
	if err := stop(cfg); err != nil {
		t.Fatal(err)
	}
	for name, ch := range done {
		select {
		case <-ch:
		default:
			t.Errorf("stop returned while the %s still ran", name)
		}
	}
}

// A second serve stops before it opens the database or starts an orchestrator when another
// server answers on the socket.
func TestServeRefusesWhileAnotherServes(t *testing.T) {
	dir, err := os.MkdirTemp("", "vy") // short: a unix socket's path is limited to about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	cfg := config.Config{Home: dir}
	_ = os.MkdirAll(filepath.Dir(cfg.Socket()), 0o700)
	l, err := net.Listen("unix", cfg.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.(*net.UnixListener).SetUnlinkOnClose(false) // a killed server leaves its socket file
	if err := serve(cfg); err == nil || !strings.Contains(err.Error(), "another DB Migrate is serving") {
		t.Fatalf("serve: %v", err)
	}
	if _, err := os.Stat(cfg.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("serve opened the database: %v", err)
	}
	l.Close()
	if socketAnswers(cfg) {
		t.Fatal("a socket file nothing listens on answers")
	}
}

// install keeps no Meko URL or key (the server reads the live ones), and removes those an older
// install kept.
func TestForgetOldKey(t *testing.T) {
	cfg := config.Config{Home: t.TempDir()}
	p := cfg.Path("config.json")
	_ = os.WriteFile(p, []byte(`{"meko_url": "http://127.0.0.1:7778/mcp", "meko_key": "test-token"}`), 0o600)
	forgetOldKey(cfg)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("config.json with only the old key is left: %v", err)
	}
	_ = os.WriteFile(p, []byte(`{"meko_key": "test-token", "other": 1}`), 0o600)
	forgetOldKey(cfg)
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "test-token") || !strings.Contains(string(b), "other") {
		t.Fatalf("config.json: %s", b)
	}
}
