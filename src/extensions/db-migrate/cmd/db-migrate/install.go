package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
)

// extPath is where Meko's web UI serves the factory.
const extPath = "/ext/db-migrate/"

// claudeInstaller is Anthropic's installer for Claude Code, which puts claude in ~/.local/bin.
const claudeInstaller = "curl -fsSL https://claude.ai/install.sh | bash"

// install is what `meko extension install db-migrate` runs once the program is in
// place. It accepts --meko-url and --meko-key but keeps neither: the server reads the live port
// and token from MEKO_HOME each time, so a port change or a new token doesn't strand it. It checks the Claude Code CLI that answers agent tasks
// (offering Anthropic's installer when it's missing), starts the server and says where to open it.
// Nothing it checks fails the install: without Claude, databases are still assessed and planned,
// and agent tasks wait.
func install(cfg config.Config, args []string) error {
	_, err := os.Stat(cfg.DBPath())
	fresh := os.IsNotExist(err)
	interactive := true
	for _, a := range args {
		if a == "--non-interactive" {
			interactive = false
		}
	}
	interactive = interactive && isTerminal(os.Stdin)
	if err := os.MkdirAll(cfg.Home, 0o700); err != nil {
		return err
	}
	forgetOldKey(cfg)

	fmt.Printf("\n  %s setup\n", title)
	checkClaude(interactive)
	row("✓", "Config", tilde(cfg.Home))
	mk := localMeko()
	switch {
	case mk == nil:
		row("!", "Meko", "not found: the factory starts with it (meko start)")
	case !mk.Cloud.Linked:
		row("!", "Meko Cloud", "not linked: databases wait at test until you run meko cloud-link")
	default:
		row("✓", "Meko Cloud", "linked")
	}

	running := false
	if err := startQuiet(cfg, true); err != nil {
		row("!", "Server", "not started: "+err.Error())
	} else {
		running = true
	}
	fmt.Println()
	url := ""
	if mk != nil && mk.WebURL != "" {
		url = strings.TrimRight(mk.WebURL, "/") + extPath
	}
	switch {
	case url != "" && running:
		fmt.Printf("  Done. %s is running:\n\n      %s\n\n", title, url)
		if fresh && interactive && openBrowser(url) {
			fmt.Println("  Opened it in your browser.")
		}
	case running:
		fmt.Printf("  Done. %s is running. Meko's web UI is off or not running: open the factory with meko db-migrate ui once it is.\n\n", title)
	default:
		fmt.Printf("  Done. Start it with meko db-migrate start.\n\n")
	}
	row(" ", "Open", "meko db-migrate ui")
	row(" ", "Try", "meko db-migrate project create demo && meko db-migrate submit --fleet sample --sample subscriptions")
	row(" ", "Agents", "claude mcp add db-migrate -- meko db-migrate mcp")
	row(" ", "Status", "meko db-migrate status")
	fmt.Println()
	return nil
}

// forgetOldKey removes the Meko URL and key an older DB Migrate kept in config.json, rather than
// leave a key behind that nothing reads.
func forgetOldKey(cfg config.Config) {
	p := cfg.Path("config.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return
	}
	delete(m, "meko_url")
	delete(m, "meko_key")
	if len(m) == 0 {
		_ = os.Remove(p)
		return
	}
	b, _ = json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(p, append(b, '\n'), 0o600)
}

func row(mark, name, detail string) {
	fmt.Printf("  %s %-12s %s\n", mark, name, detail)
}

func tilde(p string) string {
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, h+"/") {
		return "~" + p[len(h):]
	}
	return p
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// checkClaude shows the Claude Code CLI's row: its version and whether it's signed in, or, when
// it's missing, offers Anthropic's installer on a terminal.
func checkClaude(interactive bool) {
	claude := llm.FindClaude()
	if _, err := exec.LookPath(claude); err != nil {
		if os.Getenv("ANTHROPIC_API_KEY") != "" {
			row("✓", "Claude", "an Anthropic API key (ANTHROPIC_API_KEY) answers agent tasks; no Claude Code CLI")
			return
		}
		if !interactive {
			row("!", "Claude Code", "not installed: agent tasks wait until it is ("+claudeInstaller+")")
			return
		}
		fmt.Printf("\n  The factory answers its agent tasks with Claude Code, which isn't installed.\n")
		fmt.Printf("  Install it now with Anthropic's installer (%s)? [Y/n] ", claudeInstaller)
		a, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" && a != "y" && a != "yes" {
			row("!", "Claude Code", "not installed: agent tasks wait until it is ("+claudeInstaller+")")
			return
		}
		c := exec.Command("bash", "-c", claudeInstaller)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			row("!", "Claude Code", "the installer failed ("+err.Error()+"): install it yourself, https://claude.com/claude-code")
			return
		}
		claude = llm.FindClaude()
		if _, err := exec.LookPath(claude); err != nil {
			row("!", "Claude Code", "installed, but not found on PATH or in ~/.local/bin")
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	v, _ := exec.CommandContext(ctx, claude, "--version").Output()
	version := strings.Fields(string(v) + " ?")[0]
	out, err := exec.CommandContext(ctx, claude, "auth", "status").Output()
	var st struct {
		LoggedIn bool `json:"loggedIn"`
	}
	if err == nil && json.Unmarshal(out, &st) == nil && !st.LoggedIn {
		row("!", "Claude Code", version+", not signed in: run claude once to sign in")
		return
	}
	if err == nil {
		version += ", signed in"
	}
	row("✓", "Claude Code", version)
}

// mekoInfo is what `meko token --json` says about the Meko the factory belongs to.
type mekoInfo struct {
	Running bool   `json:"running"`
	URL     string `json:"url"`
	WebURL  string `json:"web_url"`
	Cloud   struct {
		Linked bool `json:"linked"`
	} `json:"cloud"`
}

// findMeko is Meko's command (meko.Find).
func findMeko() string { return meko.Find() }

// localMeko asks the Meko in MEKO_HOME about itself, or nil when there's no meko to ask.
func localMeko() *mekoInfo {
	m := findMeko()
	if m == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, m, "token", "--json").Output()
	if err != nil {
		return nil
	}
	var info mekoInfo
	if json.Unmarshal(out, &info) != nil {
		return nil
	}
	return &info
}

// openBrowser opens url where there's a display to open it on.
func openBrowser(url string) bool {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return false
		}
		c = exec.Command("xdg-open", url)
	default:
		return false
	}
	return c.Run() == nil
}

// uiURLs are where a person opens the factory: Meko's web UI, and the factory's own port when
// DB_MIGRATE_ADDR turned it on.
func uiURLs(cfg config.Config) []string {
	var urls []string
	if mk := localMeko(); mk != nil && mk.WebURL != "" {
		urls = append(urls, strings.TrimRight(mk.WebURL, "/")+extPath)
	}
	if cfg.Addr != "" {
		urls = append(urls, "http://"+cfg.Addr+"/")
	}
	return urls
}
