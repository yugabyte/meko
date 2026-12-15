// Package server is the factory's API and UI: JSON over HTTP on a unix socket (Meko's web listener
// serves it at /ext/db-migrate/) and on 127.0.0.1 (DB_MIGRATE_ADDR), plus Server-Sent Events for live updates.
// The UI, the db-migrate CLI and the factory MCP are all clients of this API. Each request names
// who acts in X-MF-Actor (person:<name> from the UI and CLI, agent:<name> from the MCP); person-only
// decisions refuse an agent actor.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/answer"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/factory"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/review"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
)

type Server struct {
	F   *factory.Factory
	Log *slog.Logger
	Web fs.FS // the built UI (index.html at its root); nil serves a placeholder
}

// ActorHeader names who is acting.
const ActorHeader = "X-MF-Actor"

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	h := func(pattern string, fn func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			actor := r.Header.Get(ActorHeader)
			if actor == "" {
				actor = "person:" + mf.Approver() // the UI, opened by the person running the factory
			}
			ctx := mf.WithActor(r.Context(), actor)
			// A change, once asked for, runs to its end: promoting rules or deleting a project
			// takes many calls to Meko, and a closed tab must not leave it half done.
			if r.Method != http.MethodGet {
				ctx = context.WithoutCancel(ctx)
			}
			out, err := fn(w, r.WithContext(ctx))
			if err != nil {
				code := http.StatusBadRequest
				var po factory.ErrPersonOnly
				if errors.As(err, &po) || strings.Contains(err.Error(), "is a person's") || strings.Contains(err.Error(), "decisions are a person's") {
					code = http.StatusForbidden
				}
				writeJSON(w, code, map[string]string{"error": err.Error()})
				return
			}
			if out != nil {
				writeJSON(w, http.StatusOK, out)
			}
		})
	}
	f := s.F
	q := func(r *http.Request, k string) string { return r.URL.Query().Get(k) }
	migID := func(r *http.Request) string { return r.PathValue("fleet") + "/" + r.PathValue("name") }

	// Every call that is about one project names it in ?project= (or in its body); the handler puts
	// it in the context, where the factory's policy and operations log find it.
	inProject := func(r *http.Request, project string) *http.Request {
		return r.WithContext(mf.WithProject(r.Context(), project))
	}

	h("GET /api/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		project := q(r, "project")
		ps, err := f.Env.ListProjects(r.Context())
		if err != nil {
			return nil, err
		}
		out := map[string]any{"projects": len(ps), "target": f.TargetStatus(r.Context(), project), "run_label": f.Env.RunLabel, "actor": mf.Actor(r.Context())}
		// What is queued, running and waiting: a project's, or with no project every project's.
		db := f.Env.Store.DB
		counts := map[string]int{}
		rows, err := db.Query(r.Context(), "select status, count(*) from migrations where "+mf.InProject("id", "$1")+" group by status", project)
		if err == nil {
			for rows.Next() {
				var st string
				var n int
				_ = rows.Scan(&st, &n)
				counts[st] = n
			}
			rows.Close()
		}
		var openTasks, openReviews int
		in := mf.InProject("migration_id", "$1")
		_ = db.QueryRow(r.Context(), "select count(*) from agent_tasks where status in ('open','claimed') and "+in, project).Scan(&openTasks)
		_ = db.QueryRow(r.Context(), "select count(*) from reviews where status='open' and "+in, project).Scan(&openReviews)
		gaps, _ := f.Gaps(r.Context(), "open", project, "")
		out["orchestrator"], out["statuses"] = f.Orch.Snapshot(r.Context(), project), counts
		out["open_tasks"], out["open_reviews"], out["open_gaps"] = openTasks, openReviews, len(gaps)
		if project == "" {
			return out, nil
		}
		// The budgets and answerers are a project's policy.
		pol, perr := f.Policy(r.Context(), project, q(r, "fleet"))
		if perr != nil {
			out["error"] = perr.Error()
			return out, nil
		}
		out["answerers"], out["policy_version"], out["fleet_version"] = answer.Enabled(pol.RC), pol.OrgVersion, pol.FleetVersion
		return out, nil
	})

	h("GET /api/projects", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Projects(r.Context())
	})
	h("POST /api/projects", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			Name     string `json:"name"`
			Dialect  string `json:"dialect"`
			CopyFrom string `json:"copy_from"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		p, err := f.CreateProject(r.Context(), strings.TrimSpace(body.Name), body.Dialect, body.CopyFrom)
		if err != nil {
			return nil, err
		}
		return map[string]any{"result": "Created project " + p.Name, "project": p}, nil
	})
	h("GET /api/projects/{project}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Project(r.Context(), r.PathValue("project"))
	})
	h("DELETE /api/projects/{project}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		msg, err := f.DeleteProject(r.Context(), r.PathValue("project"))
		return map[string]string{"result": msg}, err
	})
	h("DELETE /api/projects/{project}/connections/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if !mf.IsPerson(mf.Actor(r.Context())) {
			return nil, factory.ErrPersonOnly{Action: "removing a saved connection", Actor: mf.Actor(r.Context())}
		}
		return map[string]string{"result": "Removed connection " + r.PathValue("name")},
			f.Env.DeleteConnection(r.Context(), r.PathValue("project"), r.PathValue("name"))
	})
	// Logs in to a source server and lists its databases. The body may carry a password: a person's
	// request only.
	h("POST /api/connections/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if !mf.IsPerson(mf.Actor(r.Context())) {
			return nil, factory.ErrPersonOnly{Action: "testing a source connection", Actor: mf.Actor(r.Context())}
		}
		var body struct{ Project, Kind, Connection string }
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		dbs, err := f.Env.TestConnection(r.Context(), body.Project, body.Kind, body.Connection)
		return map[string]any{"databases": dbs}, err
	})
	h("GET /api/fleets", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Fleets(r.Context(), q(r, "project"))
	})
	h("GET /api/migrations", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Migrations(r.Context(), q(r, "project"), q(r, "fleet"))
	})
	// The sample databases that ship with the factory, for the Submit dialog: name, folder, objects.
	h("GET /api/samples", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Samples()
	})
	h("POST /api/migrations", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			Project string             `json:"project"` // for the items that name none
			Items   []stages.SubmitReq `json:"items"`
			// A target isn't the caller's to give any more. One sent by an older client is refused
			// rather than ignored, so nobody believes their migration went where they said.
			Target json.RawMessage `json:"target"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		if len(body.Target) > 0 && string(body.Target) != "null" {
			return nil, fmt.Errorf("submit takes no target: every migration goes to Meko Cloud's Postgres, in a cluster the factory makes")
		}
		for i := range body.Items {
			if body.Items[i].Project == "" {
				body.Items[i].Project = body.Project
			}
		}
		ids, err := f.Submit(r.Context(), body.Items)
		out := map[string]any{"submitted": ids}
		// Unlinked, the databases still go as far as translate. Whoever submitted is told now what
		// they will wait for, so an agent can pass it on.
		if why := f.Env.LinkWait(r.Context()); why != "" && len(ids) > 0 {
			out["note"] = "Meko isn't linked to Meko Cloud yet. These databases are assessed, planned and translated now, then wait at test until a person links it (Meko's Settings › Meko Cloud, or `meko cloud-link`): testing runs on Postgres in Meko Cloud."
		}
		return out, err
	})
	h("GET /api/migrations/{fleet}/{name}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Migration(r.Context(), migID(r))
	})
	h("GET /api/migrations/{fleet}/{name}/trace", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Trace(r.Context(), migID(r))
	})
	h("POST /api/migrations/{fleet}/{name}/retry", func(w http.ResponseWriter, r *http.Request) (any, error) {
		msg, err := f.Retry(r.Context(), migID(r))
		return map[string]string{"result": msg}, err
	})
	// The connection carries the cluster's password: a person's request only, answered to them alone.
	h("GET /api/migrations/{fleet}/{name}/connection", func(w http.ResponseWriter, r *http.Request) (any, error) {
		w.Header().Set("Cache-Control", "no-store")
		return f.Connection(r.Context(), migID(r))
	})
	// A fleet's migrations share one target cluster: deleting it is the fleet's action.
	h("POST /api/fleets/{fleet}/cluster/delete", func(w http.ResponseWriter, r *http.Request) (any, error) {
		msg, err := f.DeleteCluster(r.Context(), r.PathValue("fleet"))
		return map[string]string{"result": msg}, err
	})
	h("POST /api/migrations/{fleet}/{name}/cancel", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]string{"result": "cancelled"}, f.Cancel(r.Context(), migID(r))
	})
	h("POST /api/release", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			Project string   `json:"project"`
			Fleet   string   `json:"fleet"`
			IDs     []string `json:"ids"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		if body.Project == "" && body.Fleet == "" && len(body.IDs) == 0 {
			return nil, fmt.Errorf("release needs a project, a fleet or migration ids")
		}
		msg, err := f.Release(mf.WithProject(r.Context(), body.Project), body.Fleet, body.IDs)
		return map[string]string{"result": msg}, err
	})

	h("GET /api/reviews", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Reviews(r.Context(), q(r, "status"), q(r, "project"), q(r, "fleet"), q(r, "migration"))
	})
	h("GET /api/reviews/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, err
		}
		return f.Review(r.Context(), id)
	})
	h("POST /api/reviews/{id}/decide", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, err
		}
		var body struct {
			Action   string `json:"action"`
			SQL      string `json:"sql"`
			Note     string `json:"note"`
			SaveRule bool   `json:"save_rule"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		msg, err := f.Decide(r.Context(), review.Decision{ID: id, Action: body.Action, SQL: body.SQL, Note: body.Note, SaveRule: body.SaveRule})
		return map[string]string{"result": msg}, err
	})

	h("GET /api/tasks", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Tasks.ListIn(r.Context(), q(r, "project"), q(r, "status"), q(r, "migration"), 200)
	})
	h("GET /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, err
		}
		return f.Tasks.Get(r.Context(), id)
	})
	h("POST /api/tasks/next", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			Project string   `json:"project"`
			Kinds   []string `json:"kinds"`
			Owner   string   `json:"owner"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		owner := body.Owner
		if owner == "" {
			owner = mf.Actor(r.Context())
		}
		// A session takes tasks only of projects whose policy lets sessions answer.
		ps, err := f.Env.ListProjects(r.Context())
		if err != nil {
			return nil, err
		}
		off := 0
		for _, p := range ps {
			if body.Project != "" && p.Name != body.Project {
				continue
			}
			pol, err := f.Policy(r.Context(), p.Name, "")
			if err != nil || !pol.RC.AgentTasks.Session.Enabled {
				off++
				continue
			}
			t, err := f.Tasks.NextIn(r.Context(), p.Name, owner, body.Kinds, 0)
			if err != nil {
				return nil, err
			}
			if t != nil {
				return map[string]any{"task": t}, nil
			}
		}
		if off > 0 && off == len(ps) {
			return nil, fmt.Errorf("session answerers are off in the run context (agent_tasks.session.enabled)")
		}
		return map[string]any{"task": nil, "message": "no open agent tasks"}, nil
	})
	h("POST /api/tasks/{id}/answer", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, err
		}
		var body struct {
			Answer       json.RawMessage `json:"answer"`
			Owner        string          `json:"owner"`
			InputTokens  int             `json:"input_tokens"`
			OutputTokens int             `json:"output_tokens"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		text := string(body.Answer)
		var s string
		if json.Unmarshal(body.Answer, &s) == nil {
			text = s // the answer as a JSON string holding the reply
		}
		actor := mf.Actor(r.Context())
		owner := body.Owner
		if owner == "" {
			owner = actor
		}
		err = f.Tasks.Answer(r.Context(), id, tasks.Answer{Text: text, By: "session", Identity: actor, Owner: owner,
			InputTokens: body.InputTokens, OutputTokens: body.OutputTokens})
		return map[string]any{"result": fmt.Sprintf("task #%d answered; the worker tests it next", id)}, err
	})
	h("POST /api/tasks/{id}/release", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, err
		}
		var body struct {
			Owner  string `json:"owner"`
			Reason string `json:"reason"`
		}
		_ = decode(r, &body)
		owner := body.Owner
		if owner == "" {
			owner = mf.Actor(r.Context())
		}
		return map[string]string{"result": "released"}, f.Tasks.Release(r.Context(), id, owner, body.Reason)
	})

	h("GET /api/rules", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Rules(r.Context(), q(r, "project"), q(r, "fleet"), q(r, "seeds") == "1")
	})
	h("GET /api/rules/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Rule(r.Context(), r.PathValue("id"))
	})
	h("POST /api/rules/promote", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			To    string   `json:"to"`
			Fleet string   `json:"fleet"`
			IDs   []string `json:"ids"`
			All   bool     `json:"all"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		msg, err := f.Promote(r.Context(), body.To, body.Fleet, body.IDs, body.All)
		return map[string]string{"result": msg}, err
	})

	h("GET /api/policy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Policy(r.Context(), q(r, "project"), q(r, "fleet"))
	})
	h("POST /api/policy", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct {
			Scope   string `json:"scope"`
			Project string `json:"project"`
			Fleet   string `json:"fleet"`
			Path    string `json:"path"`
			Value   string `json:"value"`
		}
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		msg, err := f.SetPolicy(r.Context(), body.Scope, body.Project, body.Fleet, body.Path, body.Value)
		return map[string]string{"result": msg}, err
	})

	h("GET /api/gaps", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Gaps(r.Context(), q(r, "status"), q(r, "project"), q(r, "fleet"))
	})
	h("GET /api/gaps/report", func(w http.ResponseWriter, r *http.Request) (any, error) {
		md, err := f.GapReport(inProject(r, q(r, "project")).Context(), q(r, "fleet"))
		return map[string]string{"markdown": md}, err
	})
	h("POST /api/gaps/resolve", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct{ Key, Action, Memory, Reason string }
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		return map[string]string{"result": body.Action + "d"}, f.ResolveGap(r.Context(), body.Key, body.Action, body.Memory, body.Reason)
	})
	h("GET /api/kpis", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.KPIs(r.Context(), q(r, "fleet"))
	})
	h("POST /api/label", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var body struct{ Label string }
		if err := decode(r, &body); err != nil {
			return nil, err
		}
		return map[string]string{"result": "run label " + body.Label}, f.SetLabel(r.Context(), body.Label)
	})
	h("POST /api/init", func(w http.ResponseWriter, r *http.Request) (any, error) {
		msg, err := f.Init(r.Context())
		return map[string]string{"result": msg}, err
	})
	h("POST /api/reset", func(w http.ResponseWriter, r *http.Request) (any, error) {
		msg, err := f.Reset(r.Context())
		return map[string]string{"result": msg}, err
	})

	h("GET /api/object", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.ObjectGet(r.Context(), q(r, "migration"), q(r, "object"))
	})
	h("GET /api/events/recent", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return f.Env.Store.RecentEvents(r.Context(), 100, q(r, "migration"), q(r, "project"))
	})
	mux.HandleFunc("GET /api/events", s.sse)
	// An API path no route takes is an error, not the UI's page.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such API route"})
	})
	mux.Handle("/", s.static())
	return guard(mux)
}

// sse streams events as they happen.
func (s *Server) sse(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	evs, stop := s.F.Env.Store.Subscribe()
	defer stop()
	fmt.Fprint(w, ": connected\n\n")
	fl.Flush()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-evs:
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

// static serves the built UI with index.html for every client-side route.
func (s *Server) static() http.Handler {
	if s.Web == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<!doctype html><title>DB Migrate</title><p>The UI isn't built: run make web in src/extensions/db-migrate.</p>")
		})
	}
	files := http.FileServer(http.FS(s.Web))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(s.Web, p); err == nil {
				files.ServeHTTP(w, r)
				return
			}
		}
		b, err := fs.ReadFile(s.Web, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
}

func decode(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil && err.Error() != "EOF" {
		return fmt.Errorf("bad request body: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// Listen serves h on the unix socket and on addr until ctx ends.
func Listen(ctx context.Context, h http.Handler, socket, addr string, log *slog.Logger) error {
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return err
	}
	_ = os.Remove(socket)
	ul, err := net.Listen("unix", socket)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", socket, err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		ul.Close()
		return fmt.Errorf("make %s owner-only: %w", socket, err)
	}
	// Requests live in ctx, so open event streams end when it does instead of holding up Shutdown.
	base := func(net.Listener) context.Context { return ctx }
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, BaseContext: base}
	errs := make(chan error, 2)
	go func() { errs <- srv.Serve(ul) }()
	var tsrv *http.Server
	if addr != "" && addr != "off" {
		tl, err := net.Listen("tcp", addr)
		if err != nil {
			log.Warn("factory UI not on TCP", "addr", addr, "error", err)
		} else {
			tsrv = &http.Server{Handler: loopbackOnly(h), ReadHeaderTimeout: 10 * time.Second, BaseContext: base}
			go func() { errs <- tsrv.Serve(tl) }()
		}
	}
	select {
	case <-ctx.Done():
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	if tsrv != nil {
		_ = tsrv.Shutdown(sctx)
	}
	_ = os.Remove(socket)
	return nil
}
