// Package meko is a minimal client for the Meko MCP server. Meko speaks
// stateless MCP over HTTP and answers tools/call with an SSE stream, so this
// client posts JSON-RPC and reads the first data event.
package meko

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
)

// DefaultURL is Meko Local's MCP endpoint on its default port, used only when neither MEKO_URL
// nor the data folder's port file says where this Meko listens.
const DefaultURL = "http://127.0.0.1:7777/mcp"

// urlFromHome is the MCP endpoint of the Meko whose data folder is MEKO_HOME: serve writes its
// API port to run/meko.port. "" if that Meko isn't running.
func urlFromHome() string {
	b, err := os.ReadFile(filepath.Join(config.MekoHome(), "run", "meko.port"))
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || port <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
}

// tokenFromHome is that Meko's client token, from its data folder (what `meko token` prints).
func tokenFromHome() string {
	b, err := os.ReadFile(filepath.Join(config.MekoHome(), "client.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// AgentID is the agent identity the factory writes under.
const AgentID = "db-migrate"

type Client struct {
	URL     string
	Token   string
	AgentID string
	HTTP    *http.Client
	seq     atomic.Int64
}

// New builds a client for the Meko this extension runs beside, the one whose data folder is
// MEKO_HOME: MEKO_URL, else the port in that folder's run/meko.port, else Meko Local's default; and
// MEKO_TOKEN, else that folder's client.token, else what `meko token` prints. It never falls back
// to another Meko's token (such as Claude Code's "meko" MCP server in ~/.claude.json): with two
// Mekos on a host that would write this factory's data into the wrong one.
func New() (*Client, error) {
	url := os.Getenv("MEKO_URL")
	if url == "" {
		url = urlFromHome()
	}
	if url == "" {
		url = DefaultURL
	}
	tok := os.Getenv("MEKO_TOKEN")
	if tok == "" {
		tok = tokenFromHome()
	}
	if tok == "" {
		tok = tokenFromMeko()
	}
	if tok == "" {
		return nil, errors.New("no Meko token: is Meko running (meko start)? or set MEKO_TOKEN")
	}
	return &Client{URL: url, Token: strings.TrimPrefix(tok, "Bearer "), AgentID: AgentID,
		HTTP: &http.Client{Timeout: 120 * time.Second}}, nil
}

// Find is Meko's command: on PATH, else where Meko's installer links it, else in its app folder.
// A service's PATH (launchd, systemd) often has none of Meko's, so PATH alone isn't enough.
func Find() string {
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

// tokenFromMeko asks the meko command for this Meko's token (MEKO_HOME selects the data folder).
func tokenFromMeko() string {
	m := Find()
	if m == "" {
		return ""
	}
	out, err := exec.Command(m, "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CloudLinked asks the meko command whether this Meko is linked to Meko Cloud (`meko token --json`
// says so, never the key). MEKO_HOME selects the Meko.
func (c *Client) CloudLinked(ctx context.Context) (bool, error) {
	m := Find()
	if m == "" {
		return false, errors.New("meko isn't installed: it's not on PATH or where Meko's installer puts it")
	}
	out, err := exec.CommandContext(ctx, m, "token", "--json").Output()
	if err != nil {
		return false, fmt.Errorf("meko token --json: %w", err)
	}
	var t struct {
		Cloud struct {
			Linked bool `json:"linked"`
		} `json:"cloud"`
	}
	if err := json.Unmarshal(out, &t); err != nil {
		return false, fmt.Errorf("meko token --json: %w", err)
	}
	return t.Cloud.Linked, nil
}

// rest GETs path on this Meko's REST API (beside /mcp, with the same token) and decodes the
// reply's data into out. It returns the HTTP status.
func (c *Client) rest(ctx context.Context, path string, out any) (int, error) {
	base := strings.TrimSuffix(strings.TrimSuffix(c.URL, "/"), "/mcp") + "/api/v1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&env); err != nil {
		return resp.StatusCode, err
	}
	return resp.StatusCode, json.Unmarshal(env.Data, out)
}

// LocalDatapacks asks this Meko which datapacks it keeps on this computer: its datapack list says
// where each one opens, this Meko's own page (/datapacks/<id>) or Meko Cloud's web app. It asks
// only a Meko that has Cloud Sync (GET /settings/cloud-sync answers): an older Meko can't move a
// datapack, so there is nothing to tell the user about.
func (c *Client) LocalDatapacks(ctx context.Context) ([]string, bool, error) {
	var setting struct {
		Enabled bool `json:"enabled"`
	}
	if code, err := c.rest(ctx, "/settings/cloud-sync", &setting); err != nil || code != http.StatusOK {
		return nil, false, err
	}
	var rows []struct {
		ID     string `json:"datapack_id"`
		WebURL string `json:"web_url"`
	}
	if code, err := c.rest(ctx, "/datapacks", &rows); err != nil || code != http.StatusOK {
		return nil, true, err
	}
	var ids []string
	for _, r := range rows {
		if strings.HasPrefix(r.WebURL, "/datapacks/") {
			ids = append(ids, r.ID)
		}
	}
	return ids, true, nil
}

// ToolError is an error reported by a Meko tool (as opposed to transport).
type ToolError struct {
	Tool string
	Msg  string
}

func (e *ToolError) Error() string { return fmt.Sprintf("meko %s: %s", e.Tool, e.Msg) }

// What a failed call allows: no retry, a retry of a read tool only (the request went out and may
// have been done), or a retry of any tool (the server didn't do it).
const (
	final = iota
	maybeDone
	notDone
)

// retryDelay is the wait before the first retry; the second waits four times as long.
var retryDelay = time.Second

// readOnly is whether tool only reads, so running it twice is harmless.
func readOnly(tool string) bool {
	for _, s := range []string{"_list", "_get", "_search", "_describe", "_status"} {
		if strings.HasSuffix(tool, s) {
			return true
		}
	}
	return strings.Contains(tool, "_get_")
}

// Call invokes a tool and returns its JSON result payload. A failed read is tried up to 3 times;
// a tool that changes something (amp_cluster_create, datapack_create, memory_add) only when the
// server didn't do it (it couldn't be reached, or answered 429 or 503), so it never runs twice.
func (c *Client) Call(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * retryDelay):
			}
		}
		out, kind, err := c.call(ctx, tool, args)
		if err == nil {
			return out, nil
		}
		lastErr = err
		if kind == final || kind == maybeDone && !readOnly(tool) {
			break
		}
	}
	return nil, lastErr
}

func (c *Client) call(ctx context.Context, tool string, args map[string]any) (json.RawMessage, int, error) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": c.seq.Add(1), "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, final, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		kind := maybeDone
		if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
			kind = notDone
		}
		return nil, kind, fmt.Errorf("meko %s: %w", tool, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, final, fmt.Errorf("meko %s: 401 unauthorized (token expired or invalid)", tool)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		return nil, notDone, fmt.Errorf("meko %s: HTTP %d", tool, resp.StatusCode)
	}
	if resp.StatusCode >= 500 {
		return nil, maybeDone, fmt.Errorf("meko %s: HTTP %d", tool, resp.StatusCode)
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, final, fmt.Errorf("meko %s: HTTP %d: %s", tool, resp.StatusCode, b)
	}
	payload, err := readRPC(resp)
	if err != nil {
		return nil, maybeDone, fmt.Errorf("meko %s: %w", tool, err)
	}
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &rpc); err != nil {
		return nil, final, fmt.Errorf("meko %s: bad response: %w", tool, err)
	}
	if rpc.Error != nil {
		return nil, final, &ToolError{tool, rpc.Error.Message}
	}
	if len(rpc.Result.Content) == 0 {
		return json.RawMessage("null"), final, nil
	}
	text := rpc.Result.Content[0].Text
	if rpc.Result.IsError {
		return nil, final, &ToolError{tool, text}
	}
	return unwrap(tool, text)
}

// unwrap handles both raw JSON results and {"result": "<json string>"}.
func unwrap(tool, text string) (json.RawMessage, int, error) {
	raw := json.RawMessage(text)
	if !json.Valid(raw) {
		return json.RawMessage(mustJSON(text)), final, nil
	}
	var wrapped struct {
		Result *string `json:"result"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Result != nil {
		inner := *wrapped.Result
		if json.Valid([]byte(inner)) {
			raw = json.RawMessage(inner)
		} else {
			raw = json.RawMessage(mustJSON(inner))
		}
	}
	var e struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		msg := e.Error
		if e.Detail != "" {
			msg += ": " + e.Detail
		}
		return nil, final, &ToolError{tool, msg}
	}
	return raw, final, nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func readRPC(resp *http.Response) ([]byte, error) {
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return io.ReadAll(resp.Body)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	var data strings.Builder
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case line == "" && data.Len() > 0:
			return []byte(data.String()), nil
		}
	}
	if data.Len() > 0 {
		return []byte(data.String()), nil
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("empty event stream")
}
