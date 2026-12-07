package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/config"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/llm"
)

// extPath is where Meko's web UI serves the factory.
const extPath = "/ext/voyager-migration-factory/"

// claudeInstaller is Anthropic's installer for Claude Code, which puts claude in ~/.local/bin.
const claudeInstaller = "curl -fsSL https://claude.ai/install.sh | bash"

// install is what `meko extension install voyager-migration-factory` runs once the program is in
// place: it records the Meko to talk to, checks the Claude Code CLI that answers agent tasks
// (offering Anthropic's installer when it's missing), starts the server and says where to open it.
// Nothing it checks fails the install: without Claude, databases are still assessed and planned,
// and agent tasks wait.
func install(cfg config.Config, args []string) error {
	in := readInstalled(cfg)
	_, err := os.Stat(cfg.Path("config.json"))
	fresh := os.IsNotExist(err)
	interactive := true
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--meko-url":
			if i+1 < len(args) {
				i++
				in.MekoURL = args[i]
			}
		case "--meko-key":
			if i+1 < len(args) {
				i++
				in.MekoKey = args[i]
			}
		case "--non-interactive":
			interactive = false
		}
	}
	interactive = interactive && isTerminal(os.Stdin)
	if err := os.MkdirAll(cfg.Home, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(in, "", "  ")
	if err := os.WriteFile(cfg.Path("config.json"), b, 0o600); err != nil {
		return err
	}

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
		fmt.Printf("  Done. %s is running. Meko's web UI is off or not running: open the factory with meko voyager ui once it is.\n\n", title)
	default:
		fmt.Printf("  Done. Start it with meko voyager start.\n\n")
	}
	row(" ", "Open", "meko voyager ui")
	row(" ", "Try", "meko voyager project create demo && meko voyager submit --fleet sample --sample subscriptions")
	row(" ", "Agents", "claude mcp add voyager-migration-factory -- meko voyager mcp")
	row(" ", "Status", "meko voyager status")
	fmt.Println()
	return nil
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

// findMeko is Meko's command: on PATH, else where Meko's installer links it, else in its app folder.
func findMeko() string {
	if p, err := exec.LookPath("meko"); err == nil {
		return p
	}
	h, _ := os.UserHomeDir()
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(h, ".local", "share")
	}
	for _, p := range []string{filepath.Join(h, ".local", "bin", "meko"), filepath.Join(data, "meko", "app", "current", "bin", "meko")} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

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
// MF_ADDR turned it on.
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
