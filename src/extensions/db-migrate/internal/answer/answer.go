// Package answer runs the answerers that live in the server: headless (the user's own `claude -p`,
// no tools, no MCP) and provider (an API key the user supplies). Sessions answer through the
// factory MCP instead. Every answerer may take every task kind; the run context only enables them,
// bounds them (concurrency, a daily cap) and can delay headless claims (claim_after_seconds) to
// give an attentive session the first chance.
package answer

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/llm"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
)

type Runner struct {
	Env   *mf.Env
	Tasks *tasks.Store
	Log   *slog.Logger

	mu       sync.Mutex
	inflight map[string]int // answerer kind → running
}

func (r *Runner) logf(msg string, a ...any) {
	if r.Log != nil {
		r.Log.Info(fmt.Sprintf(msg, a...))
	}
}

// Run polls for open tasks until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	r.inflight = map[string]int{}
	host, _ := os.Hostname()
	// This server's answerers are the only ones by these names: what they had claimed before it
	// started died with the server before it, and is answered again now, not after the lease.
	if err := r.Tasks.ReleaseOwned(ctx, "headless@"+host, "provider@"+host); err != nil && r.Log != nil {
		r.Log.Warn("claims of the last run not released", "error", err)
	}
	evs, stop := r.Env.Store.Subscribe()
	defer stop()
	for {
		r.tick(ctx, host)
		select {
		case <-ctx.Done():
			return
		case <-evs:
		case <-time.After(3 * time.Second):
		}
	}
}

// tick lets each project's answerers take its open tasks: who answers, and how many at once, is
// that project's policy. The headless and provider limits count across projects.
func (r *Runner) tick(ctx context.Context, host string) {
	ps, err := r.Env.ListProjects(ctx)
	if err != nil {
		return
	}
	for _, p := range ps {
		r.tickProject(mf.WithProject(ctx, p.Name), p.Name, host)
	}
}

func (r *Runner) tickProject(ctx context.Context, project, host string) {
	res, err := r.Env.ResolveContext(ctx, "", "", "answerers")
	if err != nil {
		return
	}
	at := res.RC.AgentTasks
	if at.LeaseSeconds > 0 {
		r.Tasks.Lease = time.Duration(at.LeaseSeconds) * time.Second
	}
	if at.Headless.Enabled {
		limit := max(at.Headless.MaxConcurrent, 1)
		capOK := at.Headless.DailyCap <= 0 || r.Tasks.AnsweredToday(ctx, "headless") < at.Headless.DailyCap
		for capOK && r.slot("headless", limit) {
			t, err := r.Tasks.NextIn(ctx, project, "headless@"+host, at.Headless.Kinds, time.Duration(at.Headless.ClaimAfterSeconds)*time.Second)
			if err != nil || t == nil {
				r.free("headless")
				break
			}
			go r.answer(ctx, t, "headless", func(ctx context.Context, req llm.Request) (llm.Response, error) {
				return llm.RunCLI(ctx, req)
			})
		}
	}
	if key := ProviderKey(at.Provider.Key); key != "" && at.Provider.Kind == "anthropic" {
		for r.slot("provider", max(at.Provider.MaxConcurrent, 1)) {
			t, err := r.Tasks.NextIn(ctx, project, "provider@"+host, nil, 0)
			if err != nil || t == nil {
				r.free("provider")
				break
			}
			go r.answer(ctx, t, "provider", func(ctx context.Context, req llm.Request) (llm.Response, error) {
				return llm.RunAPI(ctx, req, key)
			})
		}
	}
}

func (r *Runner) slot(kind string, limit int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inflight[kind] >= limit {
		return false
	}
	r.inflight[kind]++
	return true
}

func (r *Runner) free(kind string) {
	r.mu.Lock()
	r.inflight[kind]--
	r.mu.Unlock()
}

func (r *Runner) answer(ctx context.Context, t *tasks.Task, kind string, call func(context.Context, llm.Request) (llm.Response, error)) {
	defer r.free(kind)
	owner := t.LeaseOwner
	req := llm.Request{Kind: t.Kind, Model: t.Model, System: t.System, Prompt: t.Prompt, Schema: t.ResponseSchema}
	resp, err := call(ctx, req)
	if err == nil {
		err = r.Tasks.Answer(ctx, t.ID, tasks.Answer{Text: resp.Text, By: kind, Identity: kind + ":" + t.Model, Owner: owner,
			InputTokens: resp.InputTokens, OutputTokens: resp.OutputTokens, CostUSD: resp.CostUSD})
	}
	if err != nil {
		r.logf("%s answerer: task #%d: %v", kind, t.ID, err)
		_ = r.Tasks.Release(ctx, t.ID, owner, kind+": "+err.Error())
		return
	}
	r.logf("%s answered task #%d (%s)", kind, t.ID, t.Purpose)
}

// ProviderKey is the provider answerer's API key: the policy names an environment variable
// (env:NAME), and only an ANTHROPIC_* one, since the policy is shared and must not choose which of
// this computer's variables the factory reads. Anything else is no key.
func ProviderKey(ref string) string {
	name, ok := strings.CutPrefix(ref, "env:")
	if !ok || !strings.HasPrefix(name, "ANTHROPIC_") {
		return ""
	}
	return os.Getenv(name)
}

// Enabled lists the answerers the run context enables (for the UI).
func Enabled(rc runctx.RunContext) []string {
	var out []string
	at := rc.AgentTasks
	if at.Session.Enabled {
		out = append(out, "session")
	}
	if at.Headless.Enabled {
		out = append(out, "headless")
	}
	if ProviderKey(at.Provider.Key) != "" {
		out = append(out, "provider")
	}
	return slices.Clip(out)
}
