// Package factory is DB Migrate's operations: everything the UI, the CLI and the factory
// MCP can do goes through here, so the three agree. Writes record who acted (mf.Actor): a person
// decides (review_decide, rule_promote, migration_release, policy_set); agents read, test on
// sandbox branches, answer agent tasks and propose.
//
// Adapted from an earlier prototype's commands (seed, reset, review, promote, context, gaps,
// kpis, retry), which became calls instead of commands.
package factory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/kpi"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/orchestrator"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/review"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/rules"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/target"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tsql"
)

type Factory struct {
	Env   *mf.Env
	Tasks *tasks.Store
	Orch  *orchestrator.Orchestrator

	// setup keeps what makes or deletes datapacks (init, reset, a project's creation and
	// deletion) one at a time: the server's own init at start must not race a command's.
	setup sync.Mutex
}

// ErrPersonOnly refuses a decision an agent tried to make.
type ErrPersonOnly struct{ Action, Actor string }

func (e ErrPersonOnly) Error() string {
	return fmt.Sprintf("%s is a person's decision; %s may propose but not decide", e.Action, e.Actor)
}

func personOnly(ctx context.Context, action string) error {
	if a := mf.Actor(ctx); !mf.IsPerson(a) {
		return ErrPersonOnly{action, a}
	}
	return nil
}

// ---- run label ----

// SetLabel names the run that searches, reviews and model usage are recorded under from now on (a
// fleet, a week, a pilot phase), so the KPIs can compare runs.
func (f *Factory) SetLabel(ctx context.Context, label string) error {
	if label == "" {
		return fmt.Errorf("label is empty")
	}
	f.Env.RunLabel = label
	_, _ = f.Env.Store.DB.Exec(ctx, "insert into runs(label, kind) values($1, 'run') on conflict do nothing", label)
	_, err := f.Env.Store.DB.Exec(ctx, "insert into settings(key, value) values('run_label', $1) on conflict(key) do update set value=excluded.value", label)
	f.Env.Store.Emit(ctx, "label", "", "run label "+label)
	return err
}

// LoadLabel restores the run label at start.
func (f *Factory) LoadLabel(ctx context.Context) {
	var l string
	if f.Env.Store.DB.QueryRow(ctx, "select value from settings where key='run_label'").Scan(&l) == nil {
		f.Env.RunLabel = l
	}
}

// ---- init, seed and reset ----

// Init makes what every project shares: the global translations datapack, with the built-in
// translation rules that are not in it yet. Projects make their own datapacks (CreateProject).
func (f *Factory) Init(ctx context.Context) (string, error) {
	if err := personOnly(ctx, "init"); err != nil {
		return "", err
	}
	f.setup.Lock()
	defer f.setup.Unlock()
	return f.init(ctx)
}

func (f *Factory) init(ctx context.Context) (string, error) {
	e := f.Env
	var out strings.Builder
	created, err := e.EnsurePacks(ctx, true)
	if err != nil {
		return "", err
	}
	for _, c := range created {
		fmt.Fprintln(&out, "created datapack", c)
	}
	s, err := f.seedRules(ctx)
	out.WriteString(s)
	return out.String(), err
}

// seedRules writes the built-in translation rules into db-migrate/translations/sqlserver (those not there yet).
func (f *Factory) seedRules(ctx context.Context) (string, error) {
	e := f.Env
	existing, err := rules.ListLearned(ctx, e, "source='seed'")
	if err != nil {
		return "", err
	}
	have := map[string]bool{}
	for _, l := range existing {
		have[l.Sig] = true
	}
	var added []string
	for _, r := range rules.Seed() {
		if have[r.Signature] {
			continue
		}
		if _, err := rules.Write(ctx, e, e.Cfg.TranslationsPack(), "", r); err != nil {
			return "", fmt.Errorf("seed %s: %w", r.Signature, err)
		}
		added = append(added, r.Signature)
	}
	if len(added) > 0 {
		e.LogOp(ctx, e.Cfg.TranslationsPack(), fmt.Sprintf("Seeded %d built-in translation rules: %s.", len(added), strings.Join(added, ", ")),
			map[string]any{"rules_added": len(added)})
	}
	e.Store.Emit(ctx, "rule", "", fmt.Sprintf("seeded %d rules", len(added)))
	return fmt.Sprintf("wrote %d built-in translation rules to %s (%d already there)\n", len(added), e.Cfg.TranslationsPack(), len(existing)),
		e.Monitor.Flush(ctx, nil)
}

// Reset deletes every project: the target clusters its migrations hold, every datapack the factory
// manages with everything in them (memories, conversations, artifacts, knowledge), its rule
// index, queue, reviews, agent tasks and context requests. Then it runs Init, which makes the
// shared translations datapack again. A person's act. The sources are not touched.
func (f *Factory) Reset(ctx context.Context) (string, error) {
	if err := personOnly(ctx, "reset"); err != nil {
		return "", err
	}
	f.setup.Lock()
	defer f.setup.Unlock()
	e := f.Env
	// From here to the end no stage starts anywhere (as DeleteCluster keeps a fleet's from starting).
	if f.Orch != nil {
		defer f.Orch.Block("")()
	}
	if f.Orch != nil && len(f.Orch.Snapshot(ctx, "").Active) > 0 {
		return "", fmt.Errorf("stages are still running; wait for them (or cancel the migrations) before a reset")
	}
	var out strings.Builder
	// The clusters first: they live in the fleet datapacks, and they hold the account's cores.
	if err := f.deleteTargets(ctx, "", &out); err != nil {
		return out.String(), err
	}
	deleted, err := e.DeletePacks(ctx)
	for _, name := range deleted {
		fmt.Fprintln(&out, "deleted datapack", name)
	}
	if err != nil {
		return out.String(), err
	}
	if err := e.Store.Reset(ctx, false); err != nil {
		return "", err
	}
	_, _ = e.Store.DB.Exec(ctx, "delete from settings where key='run_label' or key like 'objtest:%'")
	e.RunLabel = ""
	_ = os.RemoveAll(e.Cfg.Path("context"))
	_ = os.RemoveAll(e.Cfg.Path("out"))
	_ = os.RemoveAll(e.Cfg.Path("sources"))
	fmt.Fprintln(&out, "cleared the queue, reviews, agent tasks and search logs")
	s, err := f.init(ctx)
	out.WriteString(s)
	e.Store.Emit(ctx, "reset", "", "reset by "+mf.Name(mf.Actor(ctx)))
	return out.String(), err
}

// ---- migrations ----

// Submit queues migrations. Every one is checked first (stages.CheckSubmit: its fleet's name and
// project, its name, its source and, for schema files, what the folder holds), so a batch with one
// bad item queues nothing. Only a failure while queuing (Meko refusing a datapack or a
// conversation) can leave a batch half queued; the ids queued so far come back with the error.
func (f *Factory) Submit(ctx context.Context, reqs []stages.SubmitReq) ([]string, error) {
	for _, r := range reqs {
		if err := stages.CheckSubmit(ctx, f.Env, r); err != nil {
			return nil, fmt.Errorf("%w. Nothing was submitted.", err)
		}
	}
	var ids []string
	for _, r := range reqs {
		m, err := stages.Submit(ctx, f.Env, r)
		if err != nil {
			return ids, err
		}
		ids = append(ids, m.ID)
	}
	f.Env.Store.Emit(ctx, "submit", "", fmt.Sprintf("%d migration(s) submitted", len(ids)))
	return ids, nil
}

// Migration is a row of the fleet board.
type Migration struct {
	ID       string `json:"id"`
	Project  string `json:"project"`
	Fleet    string `json:"fleet"`
	Name     string `json:"name"`
	SourceDB string `json:"source_db"`
	Origin   string `json:"origin"` // live or export
	Status   string `json:"status"`
	// Finished: nothing is left to do. VERIFIED, or APPLIED for a database read from schema files,
	// which has no rows to copy or verify (its migrate and verify pips are skipped).
	Finished    bool        `json:"finished"`
	Class       string      `json:"class"`
	HitRate     float64     `json:"hit_rate"`
	Priority    int         `json:"priority"`
	Released    bool        `json:"released"`
	TargetDB    string      `json:"target_db,omitempty"`
	Target      *TargetView `json:"target,omitempty"`
	StageDetail string      `json:"stage_detail,omitempty"`
	WaitingFor  string      `json:"waiting_for,omitempty"` // why it waits for Meko Cloud or its cores
	// WaitsFor is what WaitingFor is about, for the board: "link" (Meko isn't linked to Meko
	// Cloud), "cores" (the account's Postgres cores are in use) or "target" (anything else).
	WaitsFor    string          `json:"waits_for,omitempty"`
	LastError   string          `json:"last_error,omitempty"`
	Pips        []string        `json:"pips"` // per stage: done, running, waiting, failed, todo, skipped
	OpenReviews int             `json:"open_reviews"`
	OpenTasks   int             `json:"open_tasks"`
	Verify      json.RawMessage `json:"verify,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
	SubmittedAt time.Time       `json:"submitted_at"`
}

// TargetView is a migration's target cluster as the board shows it (no credentials).
type TargetView struct {
	Cluster string  `json:"cluster"`
	Address string  `json:"address,omitempty"`
	Deleted bool    `json:"deleted,omitempty"`
	Cores   float64 `json:"cores,omitempty"`
}

// Stages lists the seven stages in order.
var Stages = []string{"assess", "plan", "translate", "test", "apply", "migrate", "verify"}

// rank is how far a status has come: stages before it are done.
var rank = map[string]int{"SUBMITTED": 0, "ASSESSING": 0, "ASSESSED": 1, "PLANNING": 1, "PLANNED": 2, "HELD": 2, "TRANSLATING": 2,
	"TRANSLATED": 3, "TESTING": 3, "TESTED": 4, "APPLYING": 4, "APPLIED": 5, "MIGRATING": 5, "MIGRATED": 6, "VERIFYING": 6, "VERIFIED": 7}

// liveOnly are the stages that need a live source: a database read from schema files has no rows
// to copy or verify, so they are skipped and it is finished once its schema is applied.
var liveOnly = map[string]bool{"migrate": true, "verify": true}

// Finished says a migration has nothing left to do: verified, or applied when it was read from
// schema files (origin "export").
func Finished(status, origin string) bool {
	return status == stages.Verified || status == stages.Applied && origin == "export"
}

// pips is each stage's state. A migration waiting for agents or a person, or one that failed,
// stands at the stage it last started (its stage_detail says which: translate and test both wait).
// One waiting for Meko Cloud or its cores stands at the stage it can't start. A database read from
// schema files (origin "export") has its migrate and verify pips "skipped": they never run.
func pips(status, detail, waitingFor, origin string) []string {
	out := make([]string, len(Stages))
	r, ok := rank[status]
	if status == "FAILED" || status == "WAITING" || status == "NEEDS_REVIEW" {
		ok = false
		at := stages.StageOf(detail)
		if at == "" && status != "FAILED" {
			at = "translate"
		}
		for i, s := range Stages {
			if s == at {
				r, ok = i, true
			}
		}
	}
	for i, s := range Stages {
		switch {
		case origin == "export" && liveOnly[s]:
			out[i] = "skipped"
		case !ok:
			out[i] = "todo"
		case i < r:
			out[i] = "done"
		case i == r && status == "FAILED":
			out[i] = "failed"
		case i == r && (status == "WAITING" || status == "NEEDS_REVIEW" || status == "HELD" || waitingFor != ""):
			out[i] = "waiting"
		case i == r && strings.HasSuffix(status, "ING"):
			out[i] = "running"
		default:
			out[i] = "todo"
		}
	}
	return out
}

// waitsFor sorts a migration's waiting reason for the board.
func waitsFor(reason string) string {
	switch {
	case reason == "":
		return ""
	case reason == target.NotLinked || strings.Contains(reason, "linked to Meko Cloud"):
		return "link"
	case strings.Contains(reason, "cores"):
		return "cores"
	}
	return "target"
}

// Migrations lists the migrations of a project ("" for every project's) and fleet ("" for every fleet's).
func (f *Factory) Migrations(ctx context.Context, project, fleet string) ([]Migration, error) {
	rows, err := f.Env.Store.DB.Query(ctx, `select id, fleet, name, coalesce(source_db,''), case when coalesce(source_dsn,'')='' then 'export' else 'live' end,
		status, coalesce(class,''), coalesce(hit_rate,0), priority, released, coalesce(target_db,''), coalesce(stage_detail,''), coalesce(waiting_for,''), coalesce(target,'{}'),
		coalesce(last_error,''), coalesce(verify,''), updated_at, submitted_at,
		(select count(*) from reviews r where r.migration_id=m.id and r.status='open'),
		(select count(*) from agent_tasks t where t.migration_id=m.id and t.status in ('open','claimed')),
		coalesce((select project from fleets fl where fl.name=m.fleet),'')
		from migrations m where ($1='' or fleet=$1) and `+mf.InProject("m.id", "$2")+` order by fleet, submitted_at, id`, fleet, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Migration{}
	for rows.Next() {
		var m Migration
		var verify, tgt string
		if err := rows.Scan(&m.ID, &m.Fleet, &m.Name, &m.SourceDB, &m.Origin, &m.Status, &m.Class, &m.HitRate, &m.Priority,
			&m.Released, &m.TargetDB, &m.StageDetail, &m.WaitingFor, &tgt, &m.LastError, &verify, &m.UpdatedAt, &m.SubmittedAt, &m.OpenReviews, &m.OpenTasks, &m.Project); err != nil {
			return nil, err
		}
		if verify != "" {
			m.Verify = json.RawMessage(verify)
		}
		var t mf.Target
		if json.Unmarshal([]byte(tgt), &t) == nil && t.Cluster != "" {
			m.Target = &TargetView{Cluster: t.Cluster, Address: t.Address, Deleted: t.Deleted, Cores: t.Cores}
		}
		m.Pips = pips(m.Status, m.StageDetail, m.WaitingFor, m.Origin)
		m.Finished = Finished(m.Status, m.Origin)
		m.WaitsFor = waitsFor(m.WaitingFor)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Detail is one migration with its stage outputs.
type Detail struct {
	Migration
	Assessment json.RawMessage   `json:"assessment,omitempty"`
	Plan       json.RawMessage   `json:"plan,omitempty"`
	StageRuns  []StageRun        `json:"stage_runs"`
	Objects    []Object          `json:"objects"`
	Reviews    []stages.Review   `json:"reviews"`
	Tasks      []*tasks.Task     `json:"tasks"`
	Files      map[string]string `json:"files"` // local outputs (schema.pg.sql, verify.json…)
	// TestConstructs is the rules the migration taught and the constructs test left without one,
	// as they stand now (stages.LearnedConstructs). Set once test has run.
	TestConstructs []stages.ConstructView `json:"test_constructs,omitempty"`
}

type StageRun struct {
	ID         int64           `json:"id"`
	Stage      string          `json:"stage"`
	RunLabel   string          `json:"run_label"`
	Status     string          `json:"status"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Summary    json.RawMessage `json:"summary,omitempty"`
}

type Object struct {
	Object     string          `json:"object"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	SQL        string          `json:"pg_sql,omitempty"`
	TestResult string          `json:"test_result,omitempty"`
	Rules      json.RawMessage `json:"rule_refs,omitempty"`
	Attempts   int             `json:"attempts"`
	ReviewID   int64           `json:"review_id,omitempty"`
}

func (f *Factory) Migration(ctx context.Context, id string) (*Detail, error) {
	all, err := f.Migrations(ctx, "", "")
	if err != nil {
		return nil, err
	}
	d := &Detail{Files: map[string]string{}, StageRuns: []StageRun{}, Objects: []Object{}}
	found := false
	for _, m := range all {
		if m.ID == id {
			d.Migration, found = m, true
		}
	}
	if !found {
		return nil, fmt.Errorf("no migration %s", id)
	}
	var a, p string
	_ = f.Env.Store.DB.QueryRow(ctx, "select coalesce(assessment,''), coalesce(plan,'') from migrations where id=$1", id).Scan(&a, &p)
	if a != "" {
		d.Assessment = json.RawMessage(a)
	}
	if p != "" {
		d.Plan = json.RawMessage(p)
	}
	rows, err := f.Env.Store.DB.Query(ctx, `select id, stage, coalesce(run_label,''), coalesce(status,''), started_at, finished_at, coalesce(summary,'')
		from stage_runs where migration_id=$1 order by id`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var s StageRun
		var sum string
		if err := rows.Scan(&s.ID, &s.Stage, &s.RunLabel, &s.Status, &s.StartedAt, &s.FinishedAt, &sum); err != nil {
			rows.Close()
			return nil, err
		}
		if sum != "" {
			s.Summary = json.RawMessage(sum)
		}
		d.StageRuns = append(d.StageRuns, s)
	}
	rows.Close()
	orows, err := f.Env.Store.DB.Query(ctx, `select object, kind, status, coalesce(pg_sql,''), coalesce(test_result,''), coalesce(rule_refs,'[]'), attempts,
		coalesce(review_id,0) from objects where migration_id=$1 order by seq`, id)
	if err != nil {
		return nil, err
	}
	for orows.Next() {
		var o Object
		var refs string
		if err := orows.Scan(&o.Object, &o.Kind, &o.Status, &o.SQL, &o.TestResult, &refs, &o.Attempts, &o.ReviewID); err != nil {
			orows.Close()
			return nil, err
		}
		o.Rules = json.RawMessage(refs)
		d.Objects = append(d.Objects, o)
	}
	orows.Close()
	if d.Reviews, err = f.Reviews(ctx, "", "", "", id); err != nil {
		return nil, err
	}
	if d.Tasks, err = f.Tasks.List(ctx, "", id, 50); err != nil {
		return nil, err
	}
	dir := f.Env.Cfg.Path("out", d.Fleet, d.Name)
	for _, n := range []string{"assessment.md", "plan.md", "translate.json", "schema.draft.pg.sql", "test.json", "schema.pg.sql", "provenance.json", "copy.json", "verify.json"} {
		if b, err := os.ReadFile(filepath.Join(dir, n)); err == nil {
			d.Files[n] = string(b)
		}
	}
	if raw, ok := d.Files["test.json"]; ok {
		var v stages.View
		if json.Unmarshal([]byte(raw), &v) == nil {
			// Like the files, the list is extra: without it the page shows the last run's own.
			var taught []rules.Taught
			fp, err := f.Env.Pack(ctx, f.Env.FleetPack(d.Fleet))
			if err == nil {
				taught, err = rules.TaughtBy(ctx, f.Env, fp.ID, id)
			}
			if err != nil {
				if f.Env.Warn != nil {
					f.Env.Warn("the rules %s taught couldn't be read: %v", id, err)
				}
				return d, nil
			}
			var as struct {
				Signatures []stages.SigStatus `json:"signatures"`
			}
			_ = json.Unmarshal(d.Assessment, &as)
			uses := map[string]int{}
			for _, s := range as.Signatures {
				uses[s.Sig] = len(s.Objects)
			}
			d.TestConstructs = stages.LearnedConstructs(v.Constructs, taught, uses)
		}
	}
	return d, nil
}

// Trace returns the migration's Meko conversation: its audit record.
func (f *Factory) Trace(ctx context.Context, id string) (*meko.Conversation, error) {
	m, err := stages.LoadMigration(ctx, f.Env, id)
	if err != nil {
		return nil, err
	}
	fp, err := f.Env.Pack(ctx, f.Env.FleetPack(m.Fleet))
	if err != nil {
		return nil, err
	}
	return f.Env.Meko.ConversationGet(ctx, fp.ID, m.Conv)
}

// Retry re-queues a failed migration from the stage that failed.
func (f *Factory) Retry(ctx context.Context, id string) (string, error) {
	var status, detail string
	if err := f.Env.Store.DB.QueryRow(ctx, "select status, coalesce(stage_detail,'') from migrations where id=$1", id).Scan(&status, &detail); err != nil {
		return "", fmt.Errorf("no migration %s", id)
	}
	if status != stages.Failed {
		return "", fmt.Errorf("%s is %s, not FAILED", id, status)
	}
	stage, _, _ := strings.Cut(detail, " ")
	to := orchestrator.RetryStatus[stage]
	if to == "" {
		to = stages.Submitted
	}
	// A deleted target cluster: the stages past test have nothing to write to, so test runs again
	// and makes a new one.
	if m, err := stages.LoadMigration(ctx, f.Env, id); err == nil && m.Target.Deleted && (to == stages.Tested || to == stages.Applied || to == stages.Migrated) {
		to = stages.Translated
	}
	if _, err := f.Env.Store.DB.Exec(ctx, "update migrations set status=$2, last_error=null, updated_at=now() where id=$1", id, to); err != nil {
		return "", err
	}
	_, _ = f.Env.Store.DB.Exec(ctx, "update reviews set status='superseded' where migration_id=$1 and status='open' and kind='ddl_problem' and object like 'apply:%'", id)
	f.Env.Store.Emit(ctx, "retry", id, fmt.Sprintf("retry by %s from %s", mf.Name(mf.Actor(ctx)), to))
	return fmt.Sprintf("re-queued %s at %s", id, to), nil
}

// running says whether one of the migration's stages is running now.
func (f *Factory) running(ctx context.Context, id string) bool {
	if f.Orch == nil {
		return false
	}
	_, busy := f.Orch.Snapshot(ctx, "").Active[id]
	return busy
}

// Connection is how to connect to a migration's database, password included. Only a person gets
// it (the factory UI or the CLI); it is never written to Meko, a trace or an agent task.
func (f *Factory) Connection(ctx context.Context, id string) (*mf.Connection, error) {
	if err := personOnly(ctx, "reading a target's connection"); err != nil {
		return nil, err
	}
	m, err := stages.LoadMigration(ctx, f.Env, id)
	if err != nil {
		return nil, err
	}
	return f.Env.ConnectionInfo(m.Target, m.TargetDB)
}

// DeleteCluster deletes a fleet's target cluster with every database migrated into it, which frees
// its cores for the fleets waiting behind it. A person's call, and only while none of the fleet's
// stages is running; none starts while the delete is under way (mf.Env.SetDeleting). The fleet's migrations keep their records; one that was past translate and
// hadn't finished goes back to translated, so test makes the fleet a new cluster when it runs. A
// migration tested before clusters were per fleet has a cluster of its own: those go too.
func (f *Factory) DeleteCluster(ctx context.Context, fleet string) (string, error) {
	if err := personOnly(ctx, "deleting a target cluster"); err != nil {
		return "", err
	}
	// From here to the end no stage of the fleet starts: the orchestrator looks at this mark in the
	// cycle that would start one, and a cycle under way is over before the look at what is running
	// below returns (both hold the orchestrator's lock).
	f.Env.SetDeleting(fleet, true)
	defer f.Env.SetDeleting(fleet, false)
	rows, err := f.Env.Store.DB.Query(ctx, "select id from migrations where fleet=$1 order by id", fleet)
	if err != nil {
		return "", err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	var held []*stages.Migration
	for _, id := range ids {
		if f.running(ctx, id) {
			return "", fmt.Errorf("%s is running a stage; wait for it, or cancel the migration, before deleting the target cluster of fleet %s", id, fleet)
		}
		m, err := stages.LoadMigration(ctx, f.Env, id)
		if err != nil {
			return "", err
		}
		if m.Target.ClusterID != "" {
			held = append(held, m)
		}
	}
	if len(held) == 0 {
		return "", fmt.Errorf("fleet %s has no target cluster", fleet)
	}
	gone := map[string]bool{} // cluster ids deleted
	var names []string
	for _, m := range held {
		id, name := m.Target.ClusterID, m.Target.Cluster
		if gone[id] {
			m.Target.MarkDeleted()
		} else {
			if err := f.Env.DeleteTarget(ctx, &m.Target); err != nil {
				return "", fmt.Errorf("delete cluster %s: %w", name, err)
			}
			gone[id] = true
			names = append(names, name)
		}
		b, _ := json.Marshal(m.Target)
		// Past translate and not finished: the stages ahead need a cluster, so test runs again. (A
		// migration waiting in translate has no cluster to delete.) A finished one keeps its status:
		// VERIFIED, or APPLIED when it was read from schema files (Finished), which has no stage ahead.
		to := m.Status
		origin := "export"
		if m.Live() {
			origin = "live"
		}
		switch {
		case Finished(m.Status, origin):
		case m.Status == stages.Tested, m.Status == stages.Applied, m.Status == stages.Migrated, m.Status == stages.Waiting, m.Status == stages.NeedsReview:
			to = stages.Translated
		}
		if _, err := f.Env.Store.DB.Exec(ctx, "update migrations set target=$2, target_db=null, status=$3, updated_at=now() where id=$1", m.ID, string(b), to); err != nil {
			return "", err
		}
		f.Env.Store.Emit(ctx, "target", m.ID, fmt.Sprintf("target cluster %s deleted by %s", name, mf.Name(mf.Actor(ctx))))
	}
	if f.Orch != nil {
		f.Orch.Wake()
	}
	return fmt.Sprintf("Deleted target cluster %s of fleet %s, with %d database(s)", strings.Join(names, ", "), fleet, len(held)), nil
}

// deleteTargets deletes every target cluster the migrations of a project hold ("" for every
// project's). A fleet's migrations hold one cluster between them: it is deleted once.
func (f *Factory) deleteTargets(ctx context.Context, project string, out *strings.Builder) error {
	rows, err := f.Env.Store.DB.Query(ctx, "select id, coalesce(target,'{}') from migrations where "+mf.InProject("id", "$1"), project)
	if err != nil {
		return err
	}
	type row struct {
		id string
		t  mf.Target
	}
	var all []row
	for rows.Next() {
		var r row
		var raw string
		if rows.Scan(&r.id, &raw) == nil && json.Unmarshal([]byte(raw), &r.t) == nil && r.t.ClusterID != "" {
			all = append(all, r)
		}
	}
	rows.Close()
	gone := map[string]bool{}
	for _, r := range all {
		id, name := r.t.ClusterID, r.t.Cluster
		if gone[id] {
			r.t.MarkDeleted()
		} else {
			if err := f.Env.DeleteTarget(ctx, &r.t); err != nil {
				// A cluster somebody already deleted in Meko Cloud must not keep its project, or a
				// reset, from going through.
				if !strings.Contains(strings.ToLower(err.Error()), "not found") {
					return fmt.Errorf("delete target cluster %s: %w", name, err)
				}
				r.t.MarkDeleted()
			}
			gone[id] = true
			fmt.Fprintln(out, "deleted target cluster", name)
		}
		b, _ := json.Marshal(r.t)
		_, _ = f.Env.Store.DB.Exec(ctx, "update migrations set target=$2, target_db=null where id=$1", r.id, string(b))
	}
	return nil
}

// Release starts held hard migrations (a person's call): each is assessed again first, so some drop a
// class with the rules learned since.
func (f *Factory) Release(ctx context.Context, fleet string, ids []string) (string, error) {
	if err := personOnly(ctx, "migration_release"); err != nil {
		return "", err
	}
	if len(ids) == 0 {
		rows, err := f.Env.Store.DB.Query(ctx, "select id from migrations where status='HELD' and ($1='' or fleet=$1) and "+mf.InProject("id", "$2"), fleet, mf.ProjectFrom(ctx))
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			ids = append(ids, id)
		}
		rows.Close()
	}
	if len(ids) == 0 {
		return "no held migrations", nil
	}
	by := mf.Name(mf.Actor(ctx))
	for _, id := range ids {
		res, err := f.Env.Store.DB.Exec(ctx, "update migrations set status='SUBMITTED', released=1, updated_at=now() where id=$1 and status='HELD'", id)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return "", fmt.Errorf("%s is not held", id)
		}
		f.Env.Store.Emit(ctx, "release", id, "released by "+by+": assess again, then translate")
	}
	return fmt.Sprintf("released %s (each is assessed again first)", strings.Join(ids, ", ")), nil
}

// Cancel stops a migration: its open tasks are cancelled, it leaves the queue, and the stage it is
// running is stopped. The status is set first, so the stage's end can't bring the migration back.
func (f *Factory) Cancel(ctx context.Context, id string) error {
	f.Tasks.CancelFor(ctx, id)
	_, err := f.Env.Store.DB.Exec(ctx, "update migrations set status='CANCELLED', updated_at=now() where id=$1", id)
	if err == nil && f.Orch != nil {
		f.Orch.Stop(id)
	}
	f.Env.Store.Emit(ctx, "status", id, "cancelled by "+mf.Name(mf.Actor(ctx)))
	return err
}

// ---- reviews ----

// Reviews lists review items, newest first, with the reviewed object's type and the confidence
// its translation was given.
func (f *Factory) Reviews(ctx context.Context, status, project, fleet, migrationID string) ([]stages.Review, error) {
	rows, err := f.Env.Store.DB.Query(ctx, `select v.id, v.migration_id, v.object, coalesce(v.signature,''), v.kind, v.status, coalesce(v.proposal,'{}'), v.created_at,
		coalesce(o.kind,''), coalesce(o.confidence,'')
		from reviews v join migrations m on m.id=v.migration_id left join objects o on o.migration_id=v.migration_id and o.object=v.object
		where ($1='' or v.status=$1) and ($2='' or m.fleet=$2) and ($3='' or v.migration_id=$3) and `+mf.InProject("v.migration_id", "$4")+`
		order by v.id desc`, status, fleet, migrationID, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []stages.Review{}
	for rows.Next() {
		var r stages.Review
		var prop string
		if err := rows.Scan(&r.ID, &r.MigrationID, &r.Object, &r.Signature, &r.Kind, &r.Status, &prop, &r.CreatedAt, &r.ObjectKind, &r.Confidence); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(prop), &r.Proposal)
		if c, ok := r.Proposal["confidence"].(string); ok && c != "" {
			r.Confidence = c
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (f *Factory) Review(ctx context.Context, id int64) (*stages.Review, error) {
	rs, err := f.Reviews(ctx, "", "", "", "")
	if err != nil {
		return nil, err
	}
	for i := range rs {
		if rs[i].ID == id {
			return &rs[i], nil
		}
	}
	return nil, fmt.Errorf("no review #%d", id)
}

// Decide accepts, edits or rejects a review item (a person's decision).
func (f *Factory) Decide(ctx context.Context, d review.Decision) (string, error) {
	if err := personOnly(ctx, "review_decide"); err != nil {
		return "", err
	}
	return review.Decide(ctx, f.Env, d)
}

// ---- rules ----

// Rules lists the rules a project can use: its fleets' private and fleet rules (one fleet's with
// fleet set) and the global ones, the built-in seed rules among them when seeds is set.
func (f *Factory) Rules(ctx context.Context, project, fleet string, seeds bool) ([]rules.Learned, error) {
	where := "(scope='global' or (($1='' or fleet=$1) and ($2='' or fleet in (select name from fleets where project=$2))))"
	if !seeds {
		where += " and source <> 'seed'"
	}
	return rules.ListLearned(ctx, f.Env, where, fleet, project)
}

// Rule returns one rule with its payload.
func (f *Factory) Rule(ctx context.Context, idOrSig string) (map[string]any, error) {
	var memID, pack, payload, scope, sig string
	var v int
	err := f.Env.Store.DB.QueryRow(ctx, `select memory_id, pack, payload, scope, sig, v from rules where (memory_id=$1 or sig=$1)
		and superseded_by is null order by case scope when 'private' then 0 when 'fleet' then 1 else 2 end, v desc limit 1`, idOrSig).
		Scan(&memID, &pack, &payload, &scope, &sig, &v)
	if err != nil {
		return nil, fmt.Errorf("no rule %s", idOrSig)
	}
	var p map[string]any
	_ = json.Unmarshal([]byte(payload), &p)
	return map[string]any{"memory_id": memID, "pack": pack, "scope": scope, "signature": sig, "version": v, "payload": p}, nil
}

// Promote raises rules one scope (private → fleet, fleet → global, anonymized). A person's act.
func (f *Factory) Promote(ctx context.Context, to, fleet string, ids []string, all bool) (string, error) {
	if err := personOnly(ctx, "rule_promote"); err != nil {
		return "", err
	}
	e := f.Env
	from := map[string]string{"fleet": "private", "global": "fleet"}[to]
	if from == "" {
		return "", fmt.Errorf("to must be fleet or global")
	}
	if all {
		ls, err := rules.ListLearned(ctx, e, "scope=$1 and fleet=$2 and superseded_by is null", from, fleet)
		if err != nil {
			return "", err
		}
		for _, l := range ls {
			ids = append(ids, l.MemoryID)
		}
	}
	if len(ids) == 0 {
		return "", fmt.Errorf("nothing to promote (no %s rules in fleet %s)", from, fleet)
	}
	idents := f.fleetIdentifiers(ctx, fleet)
	target := e.FleetPack(fleet)
	if to == "global" {
		target = e.Cfg.TranslationsPack()
	}
	done := map[string]string{}
	if existing, err := rules.ListLearned(ctx, e, "scope=$1 and pack=$2 and superseded_by is null", to, target); err == nil {
		for _, l := range existing {
			done[l.Sig] = l.MemoryID
		}
	}
	// Every rule must be a rule of the fleet at the scope below to, checked before any is promoted.
	sigs := map[string]string{}
	for _, id := range ids {
		ls, err := rules.ListLearned(ctx, e, "memory_id=$1", id)
		if err != nil || len(ls) == 0 {
			return "", fmt.Errorf("no learned rule %s", id)
		}
		if ls[0].Scope != from || ls[0].Fleet != fleet {
			return "", fmt.Errorf("rule %s is a %s rule, not a %s rule of fleet %s: only those are promoted to %s", id, ls[0].Scope, from, fleet, to)
		}
		sigs[id] = ls[0].Sig
	}
	var lines, promoted []string
	for _, id := range ids {
		sig := sigs[id]
		if prev, ok := done[sig]; ok {
			if prev != id {
				_ = rules.Supersede(ctx, e, id, prev)
			}
			lines = append(lines, fmt.Sprintf("%s (%s): already at %s scope as %s", id, sig, to, prev))
			continue
		}
		newID, err := rules.Promote(ctx, e, id, to, idents)
		if err != nil {
			return "", err
		}
		done[sig] = newID
		lines = append(lines, fmt.Sprintf("promoted %s → %s %s (%s)", id, to, newID, sig))
		promoted = append(promoted, fmt.Sprintf("%s (%s → %s)", sig, id, newID))
	}
	if len(promoted) > 0 {
		e.LogOp(ctx, target, fmt.Sprintf("Promoted %d rule(s) from %s to %s scope (fleet %s): %s.", len(promoted), from, to, fleet, strings.Join(promoted, "; ")),
			map[string]any{"from_scope": from, "to_scope": to, "fleet": fleet})
	}
	e.Store.Emit(ctx, "rule", "", fmt.Sprintf("%d rule(s) promoted to %s by %s", len(promoted), to, mf.Name(mf.Actor(ctx))))
	return strings.Join(lines, "\n"), e.Monitor.Flush(ctx, nil)
}

// fleetIdentifiers lists schema-specific names (stripped from rules promoted to global).
func (f *Factory) fleetIdentifiers(ctx context.Context, fleet string) []string {
	rows, err := f.Env.Store.DB.Query(ctx, "select path from migrations where fleet=$1", fleet)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(p, "schema.sql"))
		if err != nil {
			continue
		}
		s := tsql.Parse(string(b))
		out = append(out, s.Database)
		out = append(out, s.Schemas...)
		for _, t := range s.Tables {
			out = append(out, t.Name.Object)
			for _, c := range t.Columns {
				out = append(out, c.Name)
			}
			for _, c := range t.Constraints {
				out = append(out, c.Name)
			}
		}
		for _, ix := range s.Indexes {
			out = append(out, ix.Name)
		}
		for _, o := range s.Code {
			out = append(out, o.Name.Object)
		}
	}
	return out
}

// ---- run context (policy) ----

// Policy is the run context in effect for a fleet, with where it came from.
type Policy struct {
	RC             runctx.RunContext `json:"run_context"`
	OrgVersion     int               `json:"org_version"`
	FleetVersion   int               `json:"fleet_version,omitempty"`
	OverrideFields json.RawMessage   `json:"override_fields,omitempty"`
	EstVersion     int               `json:"estimators_version"`
	Estimators     runctx.Estimators `json:"estimators"`
	Sources        []string          `json:"context_sources"`
}

// Policy is the run context of a project, with a fleet's override applied when fleet is set.
func (f *Factory) Policy(ctx context.Context, project, fleet string) (*Policy, error) {
	res, err := f.Env.ResolveContext(mf.WithProject(ctx, project), fleet, "", "context")
	if err != nil {
		return nil, err
	}
	return &Policy{RC: res.RC, OrgVersion: res.OrgVersion, FleetVersion: res.FleetVersion, OverrideFields: res.OverrideFields,
		EstVersion: res.EstVersion, Estimators: res.Est, Sources: res.Sources}, nil
}

// SetPolicy sets one setting in a project's run context or a fleet's override (a person's decision).
func (f *Factory) SetPolicy(ctx context.Context, scope, project, fleet, path, value string) (string, error) {
	if err := personOnly(ctx, "policy_set"); err != nil {
		return "", err
	}
	if scope == "" || scope == "org" {
		scope = "project"
	}
	ctx = mf.WithProject(ctx, project)
	project, err := f.Env.ProjectFor(ctx, fleet)
	if err != nil {
		return "", err
	}
	ctx = mf.WithProject(ctx, project)
	if scope == "fleet" && fleet == "" {
		return "", fmt.Errorf("a fleet override needs the fleet")
	}
	v, err := f.Env.SetContext(ctx, scope, fleet, strings.Split(path, "."), value)
	if err != nil {
		return "", err
	}
	pack := f.Env.PolicyPack(project)
	if scope == "fleet" {
		pack = f.Env.FleetPack(fleet)
	}
	f.Env.LogOp(ctx, pack, fmt.Sprintf("Set %s = %s in the %s run context (now v%d).", path, value, scope, v),
		map[string]any{"setting": path, "value": value, "version": v})
	msg := fmt.Sprintf("%s run context v%d: %s = %s (by %s)", scope, v, path, value, mf.Name(mf.Actor(ctx)))
	f.Env.Store.Emit(ctx, "policy", "", msg)
	return msg, nil
}

// ---- context gaps ----

// Gaps lists context requests: a project's are the ones its migrations met.
func (f *Factory) Gaps(ctx context.Context, status, project, fleet string) ([]mf.Gap, error) {
	if status == "" {
		status = "open"
	}
	return f.Env.Monitor.Gaps(ctx, `where ($1='all' or status=$1) and ($2='' or exists (select 1 from json_each(migrations) m where substr(m.value,1,length($2)+1) = $2||'/'))
		and ($3='' or project=$3 or exists (select 1 from json_each(migrations) m, fleets fl where fl.project=$3 and substr(m.value,1,length(fl.name)+1) = fl.name||'/'))
		order by case status when 'open' then 0 else 1 end, count desc, key`, status, fleet, project)
}

// GapReport is the self-learning loop's summary: search quality by run and open requests by impact.
func (f *Factory) GapReport(ctx context.Context, fleet string) (string, error) {
	gs, err := f.Gaps(ctx, "all", mf.ProjectFrom(ctx), fleet)
	if err != nil {
		return "", err
	}
	ks, err := kpi.ByRun(ctx, f.Env, fleet)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Context requests (self-learning loop)\n\n## Search quality by run\n\n")
	b.WriteString("| Run | Searches | Poor-match rate | Meko tokens saved | Requests opened | Requests resolved |\n|---|---|---|---|---|---|\n")
	for _, k := range ks {
		fmt.Fprintf(&b, "| %s | %d | %.0f%% | %d | %d | %d |\n", k.Run, k.Searches, k.PoorMatchRate*100, k.MekoTokensSaved, k.GapsOpened, k.GapsResolved)
	}
	b.WriteString("\n## Open requests, by impact\n\n")
	sort.SliceStable(gs, func(i, j int) bool {
		return gs[i].Impact["unknown_constructs"]+gs[i].Impact["objects_affected"] > gs[j].Impact["unknown_constructs"]+gs[j].Impact["objects_affected"]
	})
	n := 0
	for _, g := range gs {
		if g.Status != "open" {
			continue
		}
		n++
		fmt.Fprintf(&b, "- **%s** — seen %d× in %s\n  %s\n", g.LookupKey, g.Count, strings.Join(g.Migrations, ", "), g.Suggestion)
	}
	if n == 0 {
		b.WriteString("None open.\n")
	}
	return b.String(), nil
}

// ResolveGap closes a context request by hand (resolve with a memory id, or dismiss with a reason).
func (f *Factory) ResolveGap(ctx context.Context, key, action, memory, reason string) error {
	var q, arg string
	if action == "resolve" {
		q, arg = "update gaps set status='resolved', resolved_by=$2, resolved_run=$3 where key=$1", memory
	} else {
		q, arg = "update gaps set status='dismissed', dismissed_reason=$2, resolved_run=$3 where key=$1", reason
	}
	res, err := f.Env.Store.DB.Exec(ctx, q, key, arg, f.Env.RunLabel)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no context request %q", key)
	}
	f.Env.Monitor.MarkDirty(key)
	f.Env.Store.Emit(ctx, "gap", "", action+"d "+key)
	return f.Env.Monitor.Flush(ctx, nil)
}

// KPIs by run label.
func (f *Factory) KPIs(ctx context.Context, fleet string) ([]kpi.Row, error) {
	return kpi.ByRun(ctx, f.Env, fleet)
}
