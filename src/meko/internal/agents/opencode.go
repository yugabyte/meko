package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
)

// openCodeFiles are OpenCode's global config files, in the order it reads them (a later one's keys
// win), in $XDG_CONFIG_HOME/opencode or ~/.config/opencode. They may be JSONC.
var openCodeFiles = []string{"config.json", "opencode.json", "opencode.jsonc"}

// openCodePaths are where a config's meko server is: mcp.servers.meko (OpenCode 2), or mcp.meko
// (earlier versions).
var openCodePaths = [][]string{{"mcp", "servers"}, {"mcp"}}

func openCodeDir() (string, error) {
	dir, err := homeDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "opencode"), nil
}

// openCodeMeko is a config file's meko server at one of openCodePaths, by its index; nil with none.
// rawURLs has the same index's url whether that entry is turned off or not, "" with none at all.
func openCodeMeko(b []byte) (servers map[int]*server, rawURLs map[int]string, err error) {
	var doc struct {
		MCP map[string]json.RawMessage `json:"mcp"`
	}
	if err := json.Unmarshal(blankJSONC(b), &doc); err != nil {
		return nil, nil, err
	}
	out := map[int]*server{}
	raw := map[int]string{}
	if r, ok := doc.MCP["servers"]; ok {
		var ss map[string]json.RawMessage
		if json.Unmarshal(r, &ss) == nil && ss[ServerName] != nil {
			out[0] = entryOf(ss[ServerName])
			raw[0] = urlOf(ss[ServerName])
		}
	}
	if r, ok := doc.MCP[ServerName]; ok {
		out[1] = entryOf(r)
		raw[1] = urlOf(r)
	}
	return out, raw, nil
}

// readOpenCode reads the meko server OpenCode uses: the last file's that has one, mcp.servers.meko
// over mcp.meko. rawURL is an entry's url worth telling Disconnect about, across every file and
// path, not only the one OpenCode would itself use: one of Meko's own if any file has one, turned
// off or not, since disconnectOpenCode takes out every entry that's ours on its own, wherever it
// is; else one elsewhere, to say so; else "" with none at all. An own entry always wins over an
// elsewhere one here, whichever file it's in, so a turned-off or elsewhere entry in a later file
// can't make Disconnect think there's nothing of Meko's own to remove when an earlier file has one.
func readOpenCode(t Target) (*server, string, []string, error) {
	dir, err := openCodeDir()
	if err != nil {
		return nil, "", nil, err
	}
	var s *server
	var rawURL string
	for _, name := range openCodeFiles {
		path := filepath.Join(dir, name)
		b, err := readConfigFile(path)
		if err != nil {
			return nil, "", nil, err
		}
		if len(b) == 0 {
			continue
		}
		found, raw, err := openCodeMeko(b)
		if err != nil {
			return nil, "", nil, fmt.Errorf("can't read %s: %w", path, err)
		}
		for i := range openCodePaths {
			if found[i] != nil {
				s = found[i]
				break
			}
		}
		for i := range openCodePaths {
			if raw[i] != "" && (rawURL == "" || t.ours(raw[i])) {
				rawURL = raw[i]
			}
		}
	}
	return s, rawURL, nil, nil
}

// connectOpenCode adds Meko to OpenCode's global config. opencode mcp add replaces a server of the
// same name, and writes the config in the shape its own version reads.
func connectOpenCode(ctx context.Context, cmd string, t Target) ([]string, error) {
	return nil, runCLI(ctx, "", cmd, "mcp", "add", ServerName, "--url", t.URL,
		"--header", "Authorization=Bearer "+t.Token, "--global")
}

// disconnectOpenCode takes every meko server that's one of Meko's own out of OpenCode's global
// config files, as text, so the rest of each file (its comments too) stays: opencode mcp has no
// remove. A turned-off entry is still Meko's own to take out: this checks each path's raw url, not
// whether entryOf found it active, so disconnect doesn't leave a turned-off entry behind the way a
// plain entryOf-based check would.
func disconnectOpenCode(_ context.Context, _ string, t Target) ([]string, error) {
	dir, err := openCodeDir()
	if err != nil {
		return nil, err
	}
	for _, name := range openCodeFiles {
		path := filepath.Join(dir, name)
		b, err := readConfigFile(path)
		if err != nil {
			return nil, err
		}
		if len(b) == 0 {
			continue
		}
		_, raw, err := openCodeMeko(b)
		if err != nil {
			return nil, fmt.Errorf("can't read %s: %w", path, err)
		}
		changed := false
		for i, at := range openCodePaths {
			if raw[i] == "" || !t.ours(raw[i]) {
				continue
			}
			out, ok, err := removeMember(b, at)
			if err != nil {
				return nil, fmt.Errorf("can't read %s: %w", path, err)
			}
			b, changed = out, changed || ok
		}
		if changed {
			if err := writeConfigFile(path, b); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}
