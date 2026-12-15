package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/tasks"
)

// The orchestrator owns the queue. It never translates anything: every cycle it re-reads the run
// context (policy is context, so a change in Meko applies on the next cycle with no restart), wakes
// migrations whose agent tasks were answered or whose reviews were decided, and hands each runnable
// stage of each migration to a worker within the budgets. A cycle runs every 30 s, or at once when
// something happens (a submission, an answer, a decision, a policy change, a worker finishing).
//
// Stages run as goroutines of the server process; the work-item contract (one stage of one
// migration, done / yielded / failed) is what a separate worker host would take over.
type Orchestrator struct {
	Env   *mf.Env
	Tasks *tasks.Store
	Log   *slog.Logger
	// LinkPoll is how often the orchestrator looks whether Meko's link to Meko Cloud changed
	// (5 s when zero); tests shorten it.
	LinkPoll time.Duration

	mu        sync.Mutex
	active    map[string]work
	blocked   map[string]int // projects no stage may start in ("*": every project), while > 0
	wake      chan struct{}
	lastSweep time.Time
}

type work struct {
	stage   string
	pods    int
	hard    bool
	project string
	cancel  context.CancelFunc // stops the stage (Stop)
}

// Block keeps any stage from starting in project ("" for every project) until the returned
// function is called. A cycle under way is over when Block returns (both hold the lock), so what
// Snapshot reports after it is all that runs.
func (o *Orchestrator) Block(project string) (unblock func()) {
	key := project
	if key == "" {
		key = "*"
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.blocked == nil {
		o.blocked = map[string]int{}
	}
	o.blocked[key]++
	var once sync.Once
	return func() {
		once.Do(func() {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.blocked[key]--; o.blocked[key] <= 0 {
				delete(o.blocked, key)
			}
		})
	}
}

// Stop stops the stage a migration is running, if any. The migration's status is the caller's:
// a stopped stage doesn't mark it failed.
func (o *Orchestrator) Stop(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if w, ok := o.active[id]; ok && w.cancel != nil {
		w.cancel()
	}
}

// Status is the orchestrator's view for the fleet board.
type Status struct {
	Slots     int               `json:"worker_slots"`
	SlotsUsed int               `json:"slots_used"`
	Assessing int               `json:"assessing"`
	AssessCap int               `json:"assessment_slots"`
	Active    map[string]string `json:"active"`         // migration → stage
	CoreCap   float64           `json:"amp_core_cap"`   // sandbox.core_cap: the factory's share for tests
	CoresUsed float64           `json:"amp_cores_used"` // what the factory's live tests hold
	PolicyV   int               `json:"policy_version"`
	FleetV    int               `json:"fleet_version,omitempty"`
	StopAfter string            `json:"stop_after,omitempty"`
	HardStart string            `json:"hard_start_when"`
	ClassCost map[string]int    `json:"per_class_slots"`
	Reserve   float64           `json:"reserve_for_hard"`
	LastCycle time.Time         `json:"last_cycle"`
}

// In-flight statuses and where a restart puts them back.
var resume = map[string]string{
	"ASSESSING": stages.Submitted, "PLANNING": stages.Assessed, stages.Translating: stages.Planned, stages.Testing: stages.Translated,
	stages.Applying: stages.Tested, stages.Migrating: stages.Applied, stages.Verifying: stages.Migrated,
}

// next maps a resting status to the stage that runs next and its in-flight status.
var next = map[string]struct{ stage, running string }{
	stages.Submitted:  {"assess", "ASSESSING"},
	stages.Assessed:   {"plan", "PLANNING"},
	stages.Planned:    {"translate", stages.Translating},
	stages.Translated: {"test", stages.Testing},
	stages.Tested:     {"apply", stages.Applying},
	stages.Applied:    {"migrate", stages.Migrating},
	stages.Migrated:   {"verify", stages.Verifying},
}

// RetryStatus is where migration_retry puts a migration that failed in stage.
var RetryStatus = map[string]string{
	"assess": stages.Submitted, "plan": stages.Assessed, "translate": stages.Planned, "test": stages.Translated,
	"apply": stages.Tested, "migrate": stages.Applied, "verify": stages.Migrated,
}

// needsCloud are the stages that write to the target cluster in Meko Cloud. They start only while
// Meko is linked to it, and one that stops because the link went away waits; it doesn't fail.
var needsCloud = map[string]bool{"test": true, "apply": true, "migrate": true, "verify": true}

func (o *Orchestrator) logf(msg string, args ...any) {
	if o.Log != nil {
		o.Log.Info(fmt.Sprintf(msg, args...))
	}
}

// Wake asks for a cycle now.
func (o *Orchestrator) Wake() {
	o.mu.Lock()
	w := o.wake
	o.mu.Unlock()
	if w == nil {
		return
	}
	select {
	case w <- struct{}{}:
	default:
	}
}

// Recover puts migrations that were mid-stage when the server stopped back to the status they
// resume from: every stage re-runs from its saved progress.
func (o *Orchestrator) Recover(ctx context.Context) error {
	for running, rest := range resume {
		if _, err := o.Env.Store.DB.Exec(ctx, "update migrations set status=$2, updated_at=now() where status=$1", running, rest); err != nil {
			return err
		}
	}
	_, err := o.Env.Store.DB.Exec(ctx, "update stage_runs set status='interrupted', finished_at=now() where status='running'")
	return err
}

// Run cycles until ctx ends.
func (o *Orchestrator) Run(ctx context.Context) error {
	o.mu.Lock()
	o.active = map[string]work{}
	o.wake = make(chan struct{}, 1)
	o.mu.Unlock()
	if err := o.Recover(ctx); err != nil {
		return err
	}
	evs, stop := o.Env.Store.Subscribe()
	defer stop()
	go func() {
		for ev := range evs {
			switch ev.Kind {
			case "task", "review", "policy", "submit", "release", "retry", "rule", "link":
				o.Wake()
			}
		}
	}()
	go o.watchLink(ctx)
	for {
		if err := o.cycle(ctx); err != nil && ctx.Err() == nil {
			o.logf("cycle: %v", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-o.wake:
		case <-time.After(30 * time.Second):
		}
	}
}

// watchLink reports when Meko becomes linked to Meko Cloud, or stops being: the event starts a
// cycle at once, so every database waiting for the link at test goes on within seconds of it, and
// the pages that show the link change with it.
func (o *Orchestrator) watchLink(ctx context.Context) {
	was, err := o.Env.Linked(ctx)
	known := err == nil
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(o.linkPoll()):
		}
		now, err := o.Env.Linked(ctx)
		if err != nil {
			continue
		}
		if known && now == was {
			continue
		}
		changed := known
		was, known = now, true
		if !changed {
			continue
		}
		o.Env.ForgetLink()
		if now {
			o.Env.Store.Emit(ctx, "link", "", "Meko is linked to Meko Cloud: the databases waiting to be tested go on")
		} else {
			o.Env.Store.Emit(ctx, "link", "", "Meko is no longer linked to Meko Cloud: databases wait at test, apply, migrate and verify until it is")
		}
	}
}

func (o *Orchestrator) linkPoll() time.Duration {
	if o.LinkPoll > 0 {
		return o.LinkPoll
	}
	return 5 * time.Second
}

// Snapshot reports a project's budgets and what is running in it. With no project it reports
// what is running in every project, and no budgets: they are each project's policy.
func (o *Orchestrator) Snapshot(ctx context.Context, project string) Status {
	if project == "" {
		st := Status{Active: map[string]string{}, ClassCost: map[string]int{}}
		o.mu.Lock()
		defer o.mu.Unlock()
		for id, w := range o.active {
			st.Active[id] = w.stage
		}
		return st
	}
	res, _ := o.Env.ResolveContext(mf.WithProject(ctx, project), "", "", "status")
	cc := res.RC.Concurrency
	st := Status{Slots: cc.Slots(), Active: map[string]string{}, PolicyV: res.OrgVersion, StopAfter: res.RC.Pipeline.StopAfter,
		HardStart: res.RC.Ordering.HardStartWhen, ClassCost: cc.PerClassPods, Reserve: cc.ReserveForHard, CoreCap: res.RC.Sandbox.CoreCap,
		AssessCap: max(cc.AssessmentSlots, 1)}
	st.CoresUsed = o.Env.SandboxCores()
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, w := range o.active {
		if w.project != project {
			continue
		}
		st.Active[id] = w.stage
		if w.pods > 0 {
			st.SlotsUsed += w.pods
		} else {
			st.Assessing++
		}
	}
	return st
}

// cycle runs one pass over every project. Each project is scheduled by its own policy: its slots,
// its ordering and how far its pipeline goes. What projects share is the account's Postgres cores,
// which admitCluster and the sandbox budget count across all of them.
func (o *Orchestrator) cycle(ctx context.Context) error {
	// Housekeeping: claims whose lease ran out go back to open.
	o.Tasks.Expire(ctx)
	ps, err := o.Env.ListProjects(ctx)
	if err != nil {
		return err
	}
	var first error
	for _, p := range ps {
		if err := o.cycleProject(mf.WithProject(ctx, p.Name), p.Name); err != nil {
			o.logf("cycle of project %s: %v", p.Name, err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}

func (o *Orchestrator) cycleProject(ctx context.Context, project string) error {
	res, err := o.Env.ResolveContext(ctx, "", "", "dispatch")
	if err != nil {
		return err
	}
	rc := res.RC
	cc, ord := rc.Concurrency, rc.Ordering

	// Housekeeping: orphan sandbox branches are dropped.
	if time.Since(o.lastSweep) > 5*time.Minute {
		o.lastSweep = time.Now()
		// Every provisioned target cluster: drop sandbox branches a crashed worker left behind.
		if rc.Sandbox.BranchTTLMinutes > 0 {
			rows, err := o.Env.Store.DB.Query(ctx, "select distinct target from migrations where coalesce(target,'') <> ''")
			if err == nil {
				var targets []mf.Target
				for rows.Next() {
					var raw string
					var t mf.Target
					if rows.Scan(&raw) == nil && json.Unmarshal([]byte(raw), &t) == nil && t.Provisioned() {
						targets = append(targets, t)
					}
				}
				rows.Close()
				for _, t := range targets {
					if amp, err := o.Env.Sandbox(t, rc.Sandbox); err == nil {
						if n, err := amp.Sweep(ctx, time.Duration(rc.Sandbox.BranchTTLMinutes)*time.Minute); err == nil && n > 0 {
							o.logf("swept %d orphan sandbox branch(es) on %s", n, t.Describe())
						}
					}
				}
			}
		}
	}

	// Wake-ups: answered tasks and decided reviews put a migration back in the queue of the stage
	// that waited for them, translate or test.
	ids, err := o.ids(ctx, stages.Waiting, stages.NeedsReview)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if o.Tasks.Pending(ctx, id) > 0 {
			continue
		}
		// WAITING wakes once its tasks are answered (the answers need testing, even with reviews
		// open); NEEDS_REVIEW wakes once its reviews are decided.
		var status, detail string
		var open int
		_ = o.Env.Store.DB.QueryRow(ctx, "select status, coalesce(stage_detail,''), (select count(*) from reviews r where r.migration_id=m.id and r.status='open') from migrations m where id=$1", id).Scan(&status, &detail, &open)
		if status == stages.NeedsReview && open > 0 {
			continue
		}
		stage := "translate"
		if stages.StageOf(detail) == "test" {
			stage = "test"
		}
		_ = stages.SetStatus(ctx, o.Env, id, RetryStatus[stage], "")
		o.Env.Store.Emit(ctx, "status", id, "answers and decisions are in: back in the "+stage+" queue")
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if o.blocked[project] > 0 || o.blocked["*"] > 0 {
		return nil // the project is being deleted, or the factory reset
	}

	// Assess and plan: cheap, their own small pool.
	assessing := 0
	for _, w := range o.active {
		if w.pods == 0 && w.project == project {
			assessing++
		}
	}
	for _, status := range []string{stages.Submitted, stages.Assessed} {
		n := next[status]
		if status == stages.Assessed && rc.Pipeline.Stops("assess") {
			continue
		}
		ids, err := o.ids(ctx, status)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, busy := o.active[id]; busy || assessing >= max(cc.AssessmentSlots, 1) {
				continue
			}
			assessing++
			o.start(ctx, id, n.stage, n.running, work{stage: n.stage})
		}
	}

	// Hard migrations wait for a person's release once planned.
	if ord.HardStartWhen == "easy_medium_done_then_release" {
		if _, err := o.Env.Store.DB.Exec(ctx, `update migrations set status='HELD', updated_at=now()
			where status='PLANNED' and class='hard' and released=0 and `+mf.InProject("id", "$1"), project); err != nil {
			return err
		}
	}

	// Slots in use by running stages.
	used, usedHard, nrun := 0, 0, 0
	for _, w := range o.active {
		if w.pods > 0 && w.project == project {
			used += w.pods
			nrun++
			if w.hard {
				usedHard += w.pods
			}
		}
	}
	slots := cc.Slots()

	// Translate writes the schema and needs no target: one slot each, as they come.
	if !rc.Pipeline.Stops("plan") {
		ids, err := o.ids(ctx, stages.Planned)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, busy := o.active[id]; busy || used+1 > slots {
				continue
			}
			used++
			nrun++
			o.start(ctx, id, "translate", stages.Translating, work{stage: "translate", pods: 1})
		}
	}

	// Test: simple first within the slot budget, a share kept for hard migrations. Test makes the
	// fleet's target cluster, so it starts only while Meko is linked to Meko Cloud, and, for a fleet
	// whose cluster isn't made yet, once it fits the account's cores with a test endpoint to spare.
	// Until then the migration stays translated, and the board says what it waits for.
	if !rc.Pipeline.Stops("translate") {
		cands, err := o.candidates(ctx, stages.Translated)
		if err != nil {
			return err
		}
		var fit []Candidate
		sizes := map[string]mf.Sizes{}
		for _, c := range cands {
			ok, reason := o.admitCluster(ctx, c.ID, sizes, mf.SizesOf(rc))
			o.Env.SetWaiting(ctx, c.ID, reason)
			if ok {
				fit = append(fit, c)
			}
		}
		admitted := Admit(fit, cc, ord, used, usedHard, nrun)
		started := map[string]bool{}
		for _, c := range admitted {
			pods := min(cc.Pods(c.Class), slots)
			o.logf("%s admit test class=%s slots=%d (budget %d, %d in use)", c.ID, c.Class, pods, slots, used)
			used += pods
			nrun++
			started[c.ID] = true
			o.start(ctx, c.ID, "test", stages.Testing, work{stage: "test", pods: pods, hard: c.Class == "hard"})
		}
		for _, c := range fit {
			if !started[c.ID] {
				o.Env.ReleaseCluster(c.ID) // no slot yet: it doesn't hold cores while it waits for one
			}
		}
	}

	// Apply, migrate, verify: one slot each. They write to the target cluster, so they wait while
	// Meko isn't linked to Meko Cloud.
	for _, status := range []string{stages.Tested, stages.Applied, stages.Migrated} {
		n := next[status]
		prev := map[string]string{stages.Tested: "test", stages.Applied: "apply", stages.Migrated: "migrate"}[status]
		if rc.Pipeline.Stops(prev) {
			continue
		}
		ids, err := o.ids(ctx, status)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, busy := o.active[id]; busy || used+1 > slots {
				continue
			}
			if status != stages.Tested && !o.live(ctx, id) {
				continue // an export has no live source to copy from or verify against
			}
			why := o.Env.LinkWait(ctx)
			if fleet, _, _ := strings.Cut(id, "/"); why == "" && o.Env.Deleting(fleet) {
				why = "waiting for the target cluster of fleet " + fleet + " to be deleted"
			}
			o.Env.SetWaiting(ctx, id, why)
			if why != "" {
				continue
			}
			used++
			o.start(ctx, id, n.stage, n.running, work{stage: n.stage, pods: 1})
		}
	}
	return nil
}

// admitCluster asks whether a migration may start test now: its fleet's target cluster is there, or
// fits (mf.Env.AdmitCluster). The sizes are the fleet's own policy, as the test stage reads it: a
// fleet's override of target.cluster_cores or sandbox.branch_cores counts here too. sizes
// remembers each fleet's for the cycle, and project is the project's, used if the fleet's can't be
// read.
func (o *Orchestrator) admitCluster(ctx context.Context, id string, sizes map[string]mf.Sizes, project mf.Sizes) (bool, string) {
	var raw, fleet string
	var t mf.Target
	_ = o.Env.Store.DB.QueryRow(ctx, "select coalesce(target,'{}'), fleet from migrations where id=$1", id).Scan(&raw, &fleet)
	_ = json.Unmarshal([]byte(raw), &t)
	sz, ok := sizes[fleet]
	if !ok {
		sz = project
		if res, err := o.Env.ResolveContext(ctx, fleet, "", "dispatch"); err == nil {
			sz = mf.SizesOf(res.RC)
		}
		sizes[fleet] = sz
	}
	return o.Env.AdmitCluster(ctx, id, fleet, t, sz)
}

func (o *Orchestrator) live(ctx context.Context, id string) bool {
	var ref string
	_ = o.Env.Store.DB.QueryRow(ctx, "select coalesce(source_dsn,'') from migrations where id=$1", id).Scan(&ref)
	return ref != ""
}

// start runs one stage of one migration on a worker. o.mu is held.
func (o *Orchestrator) start(ctx context.Context, id, stage, running string, w work) {
	w.project = mf.ProjectFrom(ctx)
	stageCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	o.active[id] = w
	_, _ = o.Env.Store.DB.Exec(ctx, "update migrations set status=$2, stage_detail=$3, updated_at=now() where id=$1 and status <> 'CANCELLED'", id, running, stage+" running")
	o.Env.Store.Emit(ctx, "stage", id, stage+" started")
	go func() {
		defer o.Wake()
		defer cancel()
		err := o.runStage(stageCtx, id, stage)
		if stage == "test" {
			o.Env.ReleaseCluster(id)
		}
		o.Env.SetWaiting(context.WithoutCancel(ctx), id, "")
		o.mu.Lock()
		delete(o.active, id)
		o.mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return // shutting down: Recover resumes it
			}
			if stageCtx.Err() != nil {
				_, _ = o.Env.Store.DB.Exec(ctx, "update stage_runs set status='interrupted', finished_at=now() where migration_id=$1 and status='running'", id)
				o.logf("%s: %s stopped (cancelled)", id, stage)
				return // cancelled (Stop): it stays as Cancel left it
			}
			// A stage that needs Meko Cloud and stopped while Meko isn't linked to it didn't fail:
			// it goes back to where it started and waits for the link, as before the first one.
			if needsCloud[stage] {
				o.Env.ForgetLink()
				if why := o.Env.LinkWait(ctx); why != "" {
					_, _ = o.Env.Store.DB.Exec(ctx, "update migrations set status=$2, stage_detail=$3, updated_at=now() where id=$1 and status <> 'CANCELLED'", id, RetryStatus[stage], stage+" waiting")
					_, _ = o.Env.Store.DB.Exec(ctx, "update stage_runs set status='interrupted', finished_at=now() where migration_id=$1 and status='running'", id)
					o.Env.SetWaiting(ctx, id, why)
					o.Env.Store.Emit(ctx, "status", id, fmt.Sprintf("%s stopped, waiting for Meko Cloud: %v", stage, err))
					o.logf("%s waits in %s for Meko Cloud: %v", id, stage, err)
					return
				}
			}
			_, _ = o.Env.Store.DB.Exec(ctx, "update migrations set status='FAILED', last_error=$2, stage_detail=$3, updated_at=now() where id=$1 and status <> 'CANCELLED'",
				id, err.Error(), stage+" failed")
			o.Env.Store.Emit(ctx, "status", id, fmt.Sprintf("%s FAILED: %v", stage, err))
			o.logf("%s FAILED in %s: %v", id, stage, err)
			return
		}
		var status string
		_ = o.Env.Store.DB.QueryRow(ctx, "select status from migrations where id=$1", id).Scan(&status)
		_, _ = o.Env.Store.DB.Exec(ctx, "update migrations set stage_detail=$2 where id=$1", id, stage+" done")
		o.Env.Store.Emit(ctx, "status", id, fmt.Sprintf("%s done → %s", stage, status))
		_ = o.Env.Monitor.Flush(context.Background(), nil)
	}()
}

func (o *Orchestrator) runStage(ctx context.Context, id, stage string) error {
	m, err := stages.LoadMigration(ctx, o.Env, id)
	if err != nil {
		return err
	}
	switch stage {
	case "assess":
		return stages.Assess(ctx, o.Env, m)
	case "plan":
		return stages.PlanStage(ctx, o.Env, m)
	case "translate":
		_, err := stages.Translate(ctx, o.Env, m)
		return err
	case "test":
		_, err := stages.Test(ctx, o.Env, m)
		return err
	case "apply":
		return stages.Apply(ctx, o.Env, m)
	case "migrate":
		return stages.MigrateData(ctx, o.Env, m)
	case "verify":
		return stages.Verify(ctx, o.Env, m)
	}
	return fmt.Errorf("unknown stage %s", stage)
}

func (o *Orchestrator) ids(ctx context.Context, statuses ...string) ([]string, error) {
	var out []string
	for _, st := range statuses {
		rows, err := o.Env.Store.DB.Query(ctx, `select id from migrations where status=$1 and `+mf.InProject("id", "$2")+` order by priority desc, submitted_at, id`, st, mf.ProjectFrom(ctx))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, id)
		}
		rows.Close()
	}
	return out, nil
}

// candidates are a project's migrations resting at status, for Admit.
func (o *Orchestrator) candidates(ctx context.Context, status string) ([]Candidate, error) {
	rows, err := o.Env.Store.DB.Query(ctx, `select id, fleet, coalesce(class,'hard'), priority,
		coalesce(cast(plan->>'est_duration_hours' as real), 0), pods,
		(julianday('now') - julianday(submitted_at)) * 1440 from migrations where status=$2 and `+mf.InProject("id", "$1"), mf.ProjectFrom(ctx), status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.ID, &c.Fleet, &c.Class, &c.Priority, &c.EstDuration, &c.Pods, &c.WaitedMin); err != nil {
			return nil, err
		}
		if _, busy := o.active[c.ID]; !busy {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// HardReady says whether every easy and medium migration of a fleet has been tested, which is when
// what they teach is saved (the readiness shown next to migration_release; the release itself is
// always a person's call).
func HardReady(ctx context.Context, env *mf.Env, fleet string) (bool, int) {
	var left int
	_ = env.Store.DB.QueryRow(ctx, `select count(*) from migrations where fleet=$1 and coalesce(class,'') in ('easy','medium')
		and status in ('SUBMITTED','ASSESSING','ASSESSED','PLANNING','PLANNED','TRANSLATING','TRANSLATED','TESTING','WAITING','NEEDS_REVIEW')`, fleet).Scan(&left)
	return left == 0, left
}

var _ = runctx.Default
