package factory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/orchestrator"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
)

// CreateProject makes a project: its Meko project and datapacks, and its policy (the default run
// context, or a copy of copyFrom's as it is now) with the plan estimators. A person does this, or
// an agent the person let: it makes datapacks in the person's Meko account.
func (f *Factory) CreateProject(ctx context.Context, name, dialect, copyFrom string) (*mf.Project, error) {
	f.setup.Lock()
	defer f.setup.Unlock()
	e := f.Env
	rc := runctx.Default()
	est := runctx.DefaultEstimators()
	from := "the defaults"
	if copyFrom != "" {
		res, err := e.ResolveContext(mf.WithProject(ctx, copyFrom), "", "", "context")
		if err != nil {
			return nil, fmt.Errorf("copy the policy of %s: %w", copyFrom, err)
		}
		rc, est, from = res.RC, res.Est, fmt.Sprintf("project %s (its v%d)", copyFrom, res.OrgVersion)
	}
	// The shared rules first: a project is of no use without them, and a Meko that can't make
	// them can't make the project's datapacks either.
	if _, err := e.EnsureShared(ctx, true); err != nil {
		return nil, err
	}
	p, created, err := e.CreateProject(ctx, name, dialect)
	if err != nil {
		return nil, err
	}
	ctx = mf.WithProject(ctx, name)
	for _, c := range created {
		e.LogOp(ctx, c, "Created this datapack for project "+name+".", map[string]any{"project": name})
	}
	pol, err := e.Pack(ctx, e.PolicyPack(name))
	if err != nil {
		return nil, err
	}
	rc.Version = 1
	mk := meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "1", "scope": "org"},
		Summary: "DB Migrate run context of project " + name + " v1 (concurrency, ordering, classification, unknown-translation policy, agent tasks, target)"}
	if _, _, err := e.WritePointer(ctx, pol, "", mk, "run_context.json", rc); err != nil {
		return nil, err
	}
	mk = meko.Marker{Kind: "estimators", Attrs: map[string]string{"v": "1", "scope": "org"}, Summary: "Plan estimators v1 (size factor, throughput by class, hours per miss)"}
	if _, _, err := e.WritePointer(ctx, pol, "", mk, "estimators.json", est); err != nil {
		return nil, err
	}
	e.LogOp(ctx, pol.Name, "Wrote the project's run context v1 and plan estimators v1, from "+from+".", map[string]any{"project": name})
	if _, err := f.seedRules(ctx); err != nil {
		return nil, err
	}
	e.Store.Emit(ctx, "project", "", fmt.Sprintf("project %s created by %s", name, mf.Name(mf.Actor(ctx))))
	if f.Orch != nil {
		f.Orch.Wake()
	}
	return p, nil
}

// DeleteProject deletes a project: the target clusters its migrations hold, its datapacks with
// everything in them, its Meko project, and its queue, reviews, tasks and context requests.
// Rules it promoted to global stay. A person's act, and only while none of its stages is running.
func (f *Factory) DeleteProject(ctx context.Context, name string) (string, error) {
	if err := personOnly(ctx, "deleting a project"); err != nil {
		return "", err
	}
	f.setup.Lock()
	defer f.setup.Unlock()
	e := f.Env
	if _, err := e.GetProject(ctx, name); err != nil {
		return "", err
	}
	// From here to the end no stage of the project starts (as DeleteCluster keeps a fleet's from
	// starting).
	if f.Orch != nil {
		defer f.Orch.Block(name)()
	}
	if f.Orch != nil && len(f.Orch.Snapshot(ctx, name).Active) > 0 {
		return "", fmt.Errorf("stages of project %s are still running; wait for them, or cancel its migrations, before deleting it", name)
	}
	var out strings.Builder
	// The clusters first: they live in the fleet datapacks, and they hold the account's cores.
	if err := f.deleteTargets(ctx, name, &out); err != nil {
		return out.String(), err
	}
	in := mf.InProject("migration_id", "$1")
	for _, q := range []string{
		"delete from stage_runs where " + in, "delete from objects where " + in, "delete from reviews where " + in,
		"delete from agent_tasks where migration_id <> '' and " + in, "delete from search_log where migration_id <> '' and " + in,
		"delete from events where coalesce(migration_id,'') <> '' and " + in, "delete from llm_usage where coalesce(migration_id,'') <> '' and " + in,
		"delete from rules where scope <> 'global' and fleet in (select name from fleets where project=$1)",
		"delete from gaps where project=$1",
		"delete from migrations where " + mf.InProject("id", "$1"),
	} {
		if _, err := e.Store.DB.Exec(ctx, q, name); err != nil {
			return out.String(), err
		}
	}
	fleets, _ := e.FleetsOf(ctx, name)
	deleted, err := e.DeleteProjectPacks(ctx, name)
	for _, d := range deleted {
		fmt.Fprintln(&out, "deleted datapack", d)
	}
	if err != nil {
		return out.String(), err
	}
	for _, fl := range fleets {
		_ = os.RemoveAll(e.Cfg.Path("out", fl))
		_ = os.RemoveAll(e.Cfg.Path("sources", fl))
	}
	e.Store.Emit(ctx, "project", "", fmt.Sprintf("project %s deleted by %s", name, mf.Name(mf.Actor(ctx))))
	return "Deleted project " + name, nil
}

// ProjectSummary is a project as the projects list shows it.
type ProjectSummary struct {
	mf.Project
	Fleets    int            `json:"fleets"`
	Databases int            `json:"databases"`
	Statuses  map[string]int `json:"statuses"`
	// Finished counts the databases with nothing left to do (Finished): verified, or read from
	// schema files and applied.
	Finished    int        `json:"finished"`
	OpenReviews int        `json:"open_reviews"`
	OpenGaps    int        `json:"open_gaps"`
	OpenTasks   int        `json:"open_tasks"`
	Held        int        `json:"held"`
	LastActive  *time.Time `json:"last_active,omitempty"`
}

func (f *Factory) summarize(ctx context.Context, p mf.Project) ProjectSummary {
	db := f.Env.Store.DB
	s := ProjectSummary{Project: p, Statuses: map[string]int{}}
	_ = db.QueryRow(ctx, "select count(*) from fleets where project=$1", p.Name).Scan(&s.Fleets)
	in := mf.InProject("id", "$1")
	rows, err := db.Query(ctx, "select status, count(*), max(updated_at) from migrations where "+in+" group by status", p.Name)
	if err == nil {
		for rows.Next() {
			var st, at string
			var n int
			if rows.Scan(&st, &n, &at) == nil {
				s.Statuses[st] = n
				s.Databases += n
				// An aggregate comes back as the stored text, not a time.
				if t, err := time.Parse("2006-01-02 15:04:05.000", at); err == nil && (s.LastActive == nil || t.After(*s.LastActive)) {
					s.LastActive = &t
				}
			}
		}
		rows.Close()
	}
	s.Held = s.Statuses["HELD"]
	_ = db.QueryRow(ctx, "select count(*) from migrations where (status='VERIFIED' or status='APPLIED' and coalesce(source_dsn,'')='') and "+in, p.Name).Scan(&s.Finished)
	min := mf.InProject("migration_id", "$1")
	_ = db.QueryRow(ctx, "select count(*) from reviews where status='open' and "+min, p.Name).Scan(&s.OpenReviews)
	_ = db.QueryRow(ctx, "select count(*) from agent_tasks where status in ('open','claimed') and "+min, p.Name).Scan(&s.OpenTasks)
	if gs, err := f.Gaps(ctx, "open", p.Name, ""); err == nil {
		s.OpenGaps = len(gs)
	}
	if s.LastActive == nil {
		t := p.CreatedAt
		s.LastActive = &t
	}
	return s
}

// Projects lists the projects, oldest first.
func (f *Factory) Projects(ctx context.Context) ([]ProjectSummary, error) {
	ps, err := f.Env.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectSummary, 0, len(ps))
	for _, p := range ps {
		out = append(out, f.summarize(ctx, p))
	}
	return out, nil
}

// PackView is one of a project's datapacks as its page shows it.
type PackView struct {
	Folder string `json:"folder"`
	Name   string `json:"name"`
	ID     string `json:"id"`
	Fleet  string `json:"fleet,omitempty"`
	Holds  string `json:"holds"`
}

// FleetView is a fleet as the fleet board and a project's page show it.
type FleetView struct {
	Name      string         `json:"name"`
	Project   string         `json:"project"`
	Count     int            `json:"migrations"`
	Classes   map[string]int `json:"classes"`
	Statuses  map[string]int `json:"statuses"`
	Finished  int            `json:"finished"` // databases with nothing left to do (Finished)
	Held      int            `json:"held"`
	HardReady bool           `json:"hard_ready"`
	Left      int            `json:"easy_medium_left"`
	HitRate   float64        `json:"hit_rate"`   // mean rule hit rate of its assessed databases
	Rules     int            `json:"rules"`      // live private and fleet rules learned in it
	Private   int            `json:"private"`    // of them, still private (not promoted to the fleet)
	Promoted  int            `json:"promoted"`   // rules it promoted to global
	Pack      string         `json:"pack"`       // its datapack's name
	PackID    string         `json:"pack_id"`    // and id
	Override  int            `json:"override_v"` // version of its policy override; 0 for none
	Open      int            `json:"open_reviews"`
	// Clusters are the target clusters the fleet's databases are in: one, named db-migrate-<fleet>, plus
	// the cluster of each database tested before clusters were per fleet.
	Clusters []FleetCluster `json:"clusters,omitempty"`
}

// FleetCluster is a target cluster of a fleet and the databases in it.
type FleetCluster struct {
	Name      string   `json:"name"`
	Cores     float64  `json:"cores,omitempty"` // what its endpoint holds of the account's cores
	Databases []string `json:"databases"`       // migration ids
}

// Fleets lists a project's fleets ("" for every project's), oldest first.
func (f *Factory) Fleets(ctx context.Context, project string) ([]FleetView, error) {
	db := f.Env.Store.DB
	rows, err := db.Query(ctx, "select name, project from fleets where ($1='' or project=$1) order by created_at, name", project)
	if err != nil {
		return nil, err
	}
	out := []FleetView{}
	for rows.Next() {
		v := FleetView{Classes: map[string]int{}, Statuses: map[string]int{}}
		if err := rows.Scan(&v.Name, &v.Project); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, v)
	}
	rows.Close()
	ms, err := f.Migrations(ctx, project, "")
	if err != nil {
		return nil, err
	}
	for i := range out {
		v := &out[i]
		var hit float64
		var assessed int
		for _, m := range ms {
			if m.Fleet != v.Name {
				continue
			}
			v.Count++
			v.Statuses[m.Status]++
			if t := m.Target; t != nil && !t.Deleted && t.Address != "" {
				at := -1
				for i := range v.Clusters {
					if v.Clusters[i].Name == t.Cluster {
						at = i
					}
				}
				if at < 0 {
					v.Clusters = append(v.Clusters, FleetCluster{Name: t.Cluster, Cores: t.Cores})
					at = len(v.Clusters) - 1
				}
				v.Clusters[at].Databases = append(v.Clusters[at].Databases, m.ID)
			}
			if m.Finished {
				v.Finished++
			}
			v.Open += m.OpenReviews
			if m.Class != "" {
				v.Classes[m.Class]++
				hit += m.HitRate
				assessed++
			}
			if m.Status == "HELD" {
				v.Held++
			}
		}
		if assessed > 0 {
			v.HitRate = hit / float64(assessed)
		}
		v.HardReady, v.Left = orchestrator.HardReady(ctx, f.Env, v.Name)
		v.Pack = f.Env.FleetPackIn(v.Project, v.Name)
		if p, err := f.Env.Pack(ctx, v.Pack); err == nil {
			v.PackID = p.ID
		}
		_ = db.QueryRow(ctx, "select count(*), coalesce(sum(case when scope='private' then 1 else 0 end),0) from rules where fleet=$1 and scope in ('private','fleet') and superseded_by is null", v.Name).Scan(&v.Rules, &v.Private)
		_ = db.QueryRow(ctx, "select count(*) from rules where fleet=$1 and scope='global' and superseded_by is null and source <> 'seed'", v.Name).Scan(&v.Promoted)
	}
	return out, nil
}

// ProjectDetail is one project: its summary, its policy version, its fleets and what it holds in Meko.
type ProjectDetail struct {
	ProjectSummary
	PolicyVersion int                  `json:"policy_version"`
	FleetList     []FleetView          `json:"fleet_list"`
	Packs         []PackView           `json:"packs"`
	Connections   []mf.SavedConnection `json:"connections"`
	GlobalRules   int                  `json:"global_rules"`
}

func (f *Factory) Project(ctx context.Context, name string) (*ProjectDetail, error) {
	p, err := f.Env.GetProject(ctx, name)
	if err != nil {
		return nil, err
	}
	d := &ProjectDetail{ProjectSummary: f.summarize(ctx, *p)}
	if d.FleetList, err = f.Fleets(ctx, name); err != nil {
		return nil, err
	}
	if res, err := f.Env.ResolveContext(mf.WithProject(ctx, name), "", "", "context"); err == nil {
		d.PolicyVersion = res.OrgVersion
	}
	if d.Connections, err = f.Env.Connections(ctx, name); err != nil {
		return nil, err
	}
	db := f.Env.Store.DB
	_ = db.QueryRow(ctx, "select count(*) from rules where scope='global' and superseded_by is null").Scan(&d.GlobalRules)
	id := func(pack string) string {
		pk, err := f.Env.Pack(ctx, pack)
		if err != nil {
			return ""
		}
		return pk.ID
	}
	pol := f.Env.PolicyPack(name)
	d.Packs = append(d.Packs, PackView{Folder: mf.FolderPolicy, Name: pol, ID: id(pol), Holds: fmt.Sprintf("run context v%d", d.PolicyVersion)})
	for _, fl := range d.FleetList {
		holds := fmt.Sprintf("%d fleet rule%s", fl.Rules, plural(fl.Rules))
		d.Packs = append(d.Packs, PackView{Folder: mf.FolderFleets, Name: fl.Pack, ID: fl.PackID, Fleet: fl.Name, Holds: holds})
	}
	gaps := f.Env.GapsPack(name)
	d.Packs = append(d.Packs, PackView{Folder: mf.FolderGaps, Name: gaps, ID: id(gaps), Holds: fmt.Sprintf("%d open gap%s", d.OpenGaps, plural(d.OpenGaps))})
	return d, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
