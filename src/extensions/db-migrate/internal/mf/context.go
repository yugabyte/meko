package mf

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
)

// Resolved is the effective policy for one fleet plus where it came from.
type Resolved struct {
	RC             runctx.RunContext
	Est            runctx.Estimators
	OrgVersion     int
	FleetVersion   int // 0 when the fleet has no override
	EstVersion     int
	Sources        []string // pointer markers used (for the trace)
	LastKnownGood  bool
	OverrideFields json.RawMessage
}

// latest picks the highest-version exact hit.
func latest(hits []Hit) (Hit, int, bool) {
	var best Hit
	bestV := -1
	for _, h := range hits {
		v, _ := strconv.Atoi(h.Marker.Attrs["v"])
		if v > bestV {
			best, bestV = h, v
		}
	}
	return best, bestV, bestV >= 0
}

func (e *Env) loadPointer(ctx context.Context, p Pack, h Hit, v any) error {
	b, err := e.Artifact(ctx, p, h.Marker.Attrs["art"])
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// ResolveContext reads the org run context, estimators and the fleet override
// through context_search, falling back to the last known good copy.
func (e *Env) ResolveContext(ctx context.Context, fleet, migrationID, stage string) (res Resolved, err error) {
	project, err := e.ProjectFor(ctx, fleet)
	if err != nil {
		return res, err
	}
	// A stage reads its policy from Meko every time, so its trace cites what it used. The pages,
	// the status line and the orchestrator's passes ask far more often than policy changes: they
	// share one answer for a few seconds (SetContext drops it).
	if migrationID == "" {
		if c, ok := e.cachedContext(project, fleet); ok {
			return c, nil
		}
		defer func() {
			if err == nil {
				e.cacheContext(project, fleet, res)
			}
		}()
	}
	org, err := e.Pack(ctx, e.PolicyPack(project))
	if err != nil {
		return res, err
	}
	lkg := e.Cfg.Path("context", project, "org.json")

	out, err := e.Monitor.Search(ctx, SearchReq{Pack: org, Purpose: "run_context", Key: project,
		Query: "[mf:run_context scope=org] DB Migrate run context policy", Kind: "run_context",
		Match:    func(m meko.Marker) bool { return m.Attrs["scope"] == "org" },
		RaiseGap: true, SuggestedPack: org.Name, MigrationID: migrationID, Fleet: fleet, Stage: stage})
	if err != nil {
		return res, err
	}
	if h, v, ok := latest(out.Exact); ok {
		var rc runctx.RunContext
		if err := e.loadPointer(ctx, org, h, &rc); err != nil {
			return res, err
		}
		res.RC, res.OrgVersion = rc, v
		res.Sources = append(res.Sources, h.Marker.String())
		e.Monitor.Outcome(ctx, out, "used org run context", nil)
		_ = os.MkdirAll(filepath.Dir(lkg), 0o700)
		b, _ := json.Marshal(rc)
		_ = os.WriteFile(lkg, b, 0o600)
	} else {
		b, err := os.ReadFile(lkg)
		if err != nil {
			return res, fmt.Errorf("no run context found in %s and no last-known-good copy", org.Name)
		}
		if err := json.Unmarshal(b, &res.RC); err != nil {
			return res, err
		}
		res.LastKnownGood = true
		e.Monitor.Outcome(ctx, out, "fell back to last-known-good run context", map[string]float64{"fallbacks": 1})
	}

	estOut, err := e.Monitor.Search(ctx, SearchReq{Pack: org, Purpose: "estimators", Key: project,
		Query: "[mf:estimators scope=org] plan estimators throughput size factor", Kind: "estimators",
		Match:    func(m meko.Marker) bool { return m.Attrs["scope"] == "org" },
		RaiseGap: true, SuggestedPack: org.Name, MigrationID: migrationID, Fleet: fleet, Stage: stage})
	if err != nil {
		return res, err
	}
	res.Est = runctx.DefaultEstimators()
	if h, v, ok := latest(estOut.Exact); ok {
		if err := e.loadPointer(ctx, org, h, &res.Est); err != nil {
			return res, err
		}
		res.EstVersion = v
		res.Sources = append(res.Sources, h.Marker.String())
		e.Monitor.Outcome(ctx, estOut, "used org estimators", nil)
	} else {
		e.Monitor.Outcome(ctx, estOut, "used built-in default estimators", map[string]float64{"fallbacks": 1})
	}

	if fleet != "" {
		fp, err := e.Pack(ctx, e.FleetPack(fleet))
		if err != nil {
			return res, err
		}
		fo, err := e.Monitor.Search(ctx, SearchReq{Pack: fp, Purpose: "fleet_override", Key: fleet,
			Query: "[mf:run_context scope=fleet fleet=" + fleet + "] fleet override", Kind: "run_context",
			Match:       func(m meko.Marker) bool { return m.Attrs["scope"] == "fleet" && m.Attrs["fleet"] == fleet },
			MigrationID: migrationID, Fleet: fleet, Stage: stage})
		if err != nil {
			return res, err
		}
		if h, v, ok := latest(fo.Exact); ok {
			var override json.RawMessage
			if err := e.loadPointer(ctx, fp, h, &override); err != nil {
				return res, err
			}
			merged, err := runctx.Merge(res.RC, override)
			if err != nil {
				return res, err
			}
			res.RC, res.FleetVersion, res.OverrideFields = merged, v, override
			res.Sources = append(res.Sources, h.Marker.String())
			e.Monitor.Outcome(ctx, fo, "applied fleet override", nil)
		}
	}
	e.Monitor.SetQuality(res.RC.ContextQuality)
	return res, nil
}

// SetContext changes one setting and writes a new version of the project's run context (scope
// "project", or "org" as it was called before projects) or of a fleet's override (scope "fleet").
// The project is the fleet's, else the one the request is about.
func (e *Env) SetContext(ctx context.Context, scope, fleet string, path []string, value string) (int, error) {
	res, err := e.ResolveContext(ctx, fleet, "", "context")
	if err != nil {
		return 0, err
	}
	var doc map[string]any
	var p Pack
	var v int
	mk := meko.Marker{Kind: "run_context", Attrs: map[string]string{}}
	if scope == "project" {
		scope = "org"
	}
	project, err := e.ProjectFor(ctx, fleet)
	if err != nil {
		return 0, err
	}
	switch scope {
	case "org":
		p, err = e.Pack(ctx, e.PolicyPack(project))
		if err != nil {
			return 0, err
		}
		b, _ := json.Marshal(res.RC)
		if res.FleetVersion > 0 { // res.RC includes the fleet override; reload org alone
			res2, err := e.ResolveContext(WithProject(ctx, project), "", "", "context")
			if err != nil {
				return 0, err
			}
			b, _ = json.Marshal(res2.RC)
		}
		_ = json.Unmarshal(b, &doc)
		v = res.OrgVersion + 1
		mk.Attrs["scope"] = "org"
	case "fleet":
		if fleet == "" {
			return 0, fmt.Errorf("--fleet is required for a fleet override")
		}
		p, err = e.Pack(ctx, e.FleetPack(fleet))
		if err != nil {
			return 0, err
		}
		doc = map[string]any{}
		if len(res.OverrideFields) > 0 {
			_ = json.Unmarshal(res.OverrideFields, &doc)
		}
		v = res.FleetVersion + 1
		mk.Attrs["scope"], mk.Attrs["fleet"] = "fleet", fleet
	default:
		return 0, fmt.Errorf("scope must be project or fleet")
	}
	runctx.SetPath(doc, path, value)
	if scope == "org" {
		doc["version"] = v
		var check runctx.RunContext
		b, _ := json.Marshal(doc)
		if err := json.Unmarshal(b, &check); err != nil {
			return 0, fmt.Errorf("invalid value for %v: %w", path, err)
		}
	} else {
		// A fleet override that doesn't merge with the project's run context would stop every read
		// of the fleet's policy, this one's included: it is refused, not written.
		base := res.RC
		if res.FleetVersion > 0 {
			res2, err := e.ResolveContext(WithProject(ctx, project), "", "", "context")
			if err != nil {
				return 0, err
			}
			base = res2.RC
		}
		b, _ := json.Marshal(doc)
		if _, err := runctx.Merge(base, b); err != nil {
			return 0, fmt.Errorf("invalid value for %v: %w", path, err)
		}
	}
	mk.Attrs["v"] = strconv.Itoa(v)
	mk.Summary = fmt.Sprintf("DB Migrate run context %s v%d (set %s)", scope, v, joinPath(path))
	if _, _, err := e.WritePointer(ctx, p, "", mk, "run_context.json", doc); err != nil {
		return 0, err
	}
	e.dropContext(project)
	return v, nil
}

func joinPath(p []string) string {
	s := ""
	for i, x := range p {
		if i > 0 {
			s += "."
		}
		s += x
	}
	return s
}

// contextTTL is how long a resolved policy is shared by the callers that are not stages.
const contextTTL = 10 * time.Second

type cachedCtx struct {
	res Resolved
	at  time.Time
}

func (e *Env) cachedContext(project, fleet string) (Resolved, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.ctxCache[project+"\x00"+fleet]
	if !ok || time.Since(c.at) > contextTTL {
		return Resolved{}, false
	}
	return c.res, true
}

func (e *Env) cacheContext(project, fleet string, res Resolved) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctxCache == nil {
		e.ctxCache = map[string]cachedCtx{}
	}
	e.ctxCache[project+"\x00"+fleet] = cachedCtx{res, time.Now()}
}

// dropContext forgets a project's shared policy answers (its own and its fleets').
func (e *Env) dropContext(project string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for k := range e.ctxCache {
		if strings.HasPrefix(k, project+"\x00") {
			delete(e.ctxCache, k)
		}
	}
}
