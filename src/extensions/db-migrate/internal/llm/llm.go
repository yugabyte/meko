// Package llm is how a worker asks for a model. The extension has no model of its own: Complete
// files an agent task (a self-contained request plus the JSON shape it expects back) and returns
// ErrPending until an answerer (a Claude Code session over the factory MCP, a headless `claude -p`,
// or an API key) has answered it. Identical requests share one task by cache key (sha256 of model,
// system and prompt, as the earlier prototype computed it), so a stage that re-runs after
// yielding finds its answer by key, and a chain of attempts replays deterministically.
//
// Adapted from an earlier prototype: the cache key, the claude -p and API callers
// and JSON extraction are kept; the synchronous call became a task.
package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Task kinds.
const (
	KindDraftDDL      = "draft_ddl"      // an unknown type, function or feature
	KindDraftImpl     = "draft_impl"     // a procedure, function, view or trigger
	KindNarrative     = "narrative"      // assessment or plan prose (optional)
	KindGapSuggestion = "gap_suggestion" // a suggestion for a context gap (optional)
)

type Request struct {
	Kind      string
	Model     string
	System    string
	Prompt    string
	MaxTokens int
	// Schema describes the JSON the answer must be (shown to answerers, checked on answer).
	Schema string
	// Purpose, MigrationID, Stage, Object and Signature label the task and usage records.
	Purpose     string
	MigrationID string
	Stage       string
	Object      string
	Signature   string
}

type Response struct {
	Text         string  `json:"text"`
	Model        string  `json:"model"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	AnsweredBy   string  `json:"answered_by,omitempty"` // session, headless, provider
	Cached       bool    `json:"-"`
}

// ErrPending says the request was filed (or is still open) as an agent task: the stage should
// record the object as waiting and yield its slot rather than block.
var ErrPending = errors.New("waiting for an agent task answer")

// Backend resolves a request: the answer when its task was answered, else ErrPending after
// making sure a task is filed.
type Backend interface {
	Resolve(ctx context.Context, r Request, key string) (Response, error)
}

// UsageFunc records each answered completion.
type UsageFunc func(req Request, resp Response)

type Client struct {
	Backend Backend
	OnUsage UsageFunc
}

// Key is the cache key of a request.
func Key(r Request) string {
	h := sha256.Sum256([]byte(r.Model + "\x00" + r.System + "\x00" + r.Prompt))
	return hex.EncodeToString(h[:])
}

// Complete returns the answer to a request, or ErrPending.
func (c *Client) Complete(ctx context.Context, r Request) (Response, error) {
	if r.MaxTokens == 0 {
		r.MaxTokens = 8000
	}
	resp, err := c.Backend.Resolve(ctx, r, Key(r))
	if err != nil {
		return Response{}, err
	}
	if c.OnUsage != nil {
		c.OnUsage(r, resp)
	}
	return resp, nil
}

// RunAPI answers a request with the Anthropic API (the provider answerer).
func RunAPI(ctx context.Context, r Request, apiKey string) (Response, error) {
	body, _ := json.Marshal(map[string]any{
		"model": r.Model, "max_tokens": max(r.MaxTokens, 8000), "system": r.System,
		"messages": []map[string]any{{"role": "user", "content": r.Prompt}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")
	httpResp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return Response{}, err
	}
	defer httpResp.Body.Close()
	raw, _ := io.ReadAll(httpResp.Body)
	if httpResp.StatusCode != 200 {
		return Response{}, fmt.Errorf("anthropic API %d: %s", httpResp.StatusCode, raw)
	}
	var m struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return Response{}, err
	}
	var text strings.Builder
	for _, c := range m.Content {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	return Response{Text: text.String(), Model: r.Model, InputTokens: m.Usage.InputTokens, OutputTokens: m.Usage.OutputTokens, AnsweredBy: "provider"}, nil
}

// RunCLI answers a request with the user's own `claude` CLI in headless mode: no tools, no MCP
// servers, no saved session, run from an empty folder (the headless answerer). It is always the
// local claude (FindClaude): a project's policy is shared through Meko, so nothing in it may name
// a program to run. The child doesn't get the factory's Meko credentials.
func RunCLI(ctx context.Context, r Request) (Response, error) {
	return runCLI(ctx, r, FindClaude())
}

func runCLI(ctx context.Context, r Request, command string) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "db-migrate-claude-")
	if err != nil {
		return Response{}, err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, command, "-p", "--output-format", "json", "--model", r.Model,
		"--system-prompt", r.System, "--tools", "", "--strict-mcp-config", "--no-session-persistence")
	cmd.Stdin = strings.NewReader(r.Prompt + schemaHint(r))
	cmd.Dir = dir
	cmd.Env = childEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return Response{}, fmt.Errorf("claude CLI: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var m struct {
		Result  string  `json:"result"`
		IsError bool    `json:"is_error"`
		Cost    float64 `json:"total_cost_usd"`
		Usage   struct {
			InputTokens         int `json:"input_tokens"`
			CacheCreationTokens int `json:"cache_creation_input_tokens"`
			CacheReadTokens     int `json:"cache_read_input_tokens"`
			OutputTokens        int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return Response{}, fmt.Errorf("claude CLI output: %w", err)
	}
	if m.IsError {
		return Response{}, fmt.Errorf("claude CLI error: %s", m.Result)
	}
	in := m.Usage.InputTokens + m.Usage.CacheCreationTokens + m.Usage.CacheReadTokens
	return Response{Text: m.Result, Model: r.Model, InputTokens: in, OutputTokens: m.Usage.OutputTokens, CostUSD: m.Cost, AnsweredBy: "headless"}, nil
}

// childEnv is the environment without what lets a program act as the factory in Meko.
func childEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "MEKO_TOKEN" || k == "MEKO_URL" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// FindClaude is the Claude Code CLI: `claude` on PATH, else where Anthropic's installer puts it
// (~/.local/bin, which the short PATH of a service started at login often lacks, or the older
// ~/.claude/local), else plain "claude", whose run then says it isn't found.
func FindClaude() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	if h, err := os.UserHomeDir(); err == nil {
		for _, p := range []string{filepath.Join(h, ".local", "bin", "claude"), filepath.Join(h, ".claude", "local", "claude")} {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				return p
			}
		}
	}
	return "claude"
}

// schemaHint is appended for answerers that see only the prompt; the prompts already state the
// JSON shape, so it only restates that the reply must be that JSON alone.
func schemaHint(r Request) string {
	if r.Schema == "" {
		return ""
	}
	return "\n\nReply with the JSON object only."
}

var fenceRE = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)```")

// JSON extracts and decodes the first JSON object in a model reply.
func JSON(text string, v any) error {
	candidates := []string{strings.TrimSpace(text)}
	for _, m := range fenceRE.FindAllStringSubmatch(text, -1) {
		candidates = append(candidates, strings.TrimSpace(m[1]))
	}
	if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); i >= 0 && j > i {
		candidates = append(candidates, text[i:j+1])
	}
	var lastErr error
	for _, c := range candidates {
		if lastErr = json.Unmarshal([]byte(c), v); lastErr == nil {
			return nil
		}
	}
	return fmt.Errorf("model reply is not valid JSON: %w", lastErr)
}
