package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/factory"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/llm"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/orchestrator"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/stages"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/target"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/tasks"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/testdb"
)

// answer gives every open agent task a well-formed answer, as an agent would.
func answer(ctx context.Context, t *testing.T, ts *tasks.Store) {
	open, err := ts.List(ctx, tasks.Open, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range open {
		text := `{"sql": "CREATE OR REPLACE VIEW sales.v AS SELECT 1", "tests": [{"name": "runs", "sql": "SELECT 1"}], "notes": "drafted", "confidence": "medium"}`
		if task.Kind == llm.KindDraftDDL {
			text = `{"pg": "text", "samples": ["'a'"], "test_sql": "SELECT 1", "guidance": "use text", "summary": "maps to text"}`
		}
		if err := ts.Answer(ctx, task.ID, tasks.Answer{Text: text, By: "session", Identity: "agent:test"}); err != nil {
			t.Fatal(err)
		}
	}
}

// A fleet submitted on a Meko that isn't linked to Meko Cloud is assessed, planned and translated:
// every database's schema is written and nothing is tested, saved or sent to review. Each then
// waits at test for the link. One link lets all of them go on, with no restart, and each one's
// cluster is made in the fleet's targets datapack. When the link goes away during a later stage,
// the database waits again instead of failing.
func TestFleetTranslatesUnlinkedThenWaitsForTheLink(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	t.Setenv("MF_ALLOWED_CIDRS", "203.0.113.4/32")
	cfg, st, rdb := testdb.Open(t)
	fake, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	fake.SetCloud(false, true, 2)
	ts := &tasks.Store{St: st}
	e := mf.NewEnv(cfg, st, fake, &llm.Client{Backend: ts})
	e.Rules, e.Tasks, e.Poll = rdb, ts, 10*time.Millisecond
	// Postgres never answers at the fake's addresses. The first cluster is "ready"; the stage then
	// fails where it would connect, which is as far as a test without a Postgres goes.
	var unlinkOnReady bool
	e.Ready = func(context.Context, string, time.Duration) error {
		if unlinkOnReady {
			fake.SetCloud(false, true, 2)
			return errors.New("the endpoint stopped answering")
		}
		return nil
	}
	o := &orchestrator.Orchestrator{Env: e, Tasks: ts, LinkPoll: 20 * time.Millisecond}
	f := &factory.Factory{Env: e, Tasks: ts, Orch: o}
	if _, err := f.Init(ctx); err != nil {
		t.Fatalf("init on an unlinked Meko: %v", err)
	}
	if _, err := f.CreateProject(ctx, "acme", "", ""); err != nil {
		t.Fatalf("a project on an unlinked Meko: %v", err)
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go o.Run(rctx) //nolint:errcheck

	dbs := []string{"orders_core", "hr_lite", "inventory"}
	for _, db := range dbs {
		if _, err := stages.Submit(ctx, e, stages.SubmitReq{Project: "acme", Fleet: "demo", Dir: "../../demo/fleet/" + db}); err != nil {
			t.Fatalf("submit %s on an unlinked Meko: %v", db, err)
		}
	}
	o.Wake()
	rows := func() map[string][2]string {
		out := map[string][2]string{}
		r, err := st.DB.Query(ctx, "select name, status, coalesce(waiting_for,'')||'|'||coalesce(last_error,'') from migrations")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		for r.Next() {
			var n, s, w string
			_ = r.Scan(&n, &s, &w)
			out[n] = [2]string{s, w}
		}
		return out
	}
	wait := func(what string, done func(map[string][2]string) bool) map[string][2]string {
		t.Helper()
		for i := 0; i < 400; i++ {
			answer(ctx, t, ts)
			got := rows()
			if done(got) {
				return got
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("%s never happened: %v", what, rows())
		return nil
	}
	all := func(want func(st [2]string) bool) func(map[string][2]string) bool {
		return func(m map[string][2]string) bool {
			for _, db := range dbs {
				if !want(m[db]) {
					return false
				}
			}
			return true
		}
	}

	wait("every database translated and waiting for the link", all(func(s [2]string) bool {
		return s[0] == stages.Translated && strings.HasPrefix(s[1], target.NotLinked)
	}))
	for _, c := range fake.Calls() {
		if strings.HasPrefix(c.Tool, "amp_") {
			t.Fatalf("%s was called before the link", c.Tool)
		}
	}
	var reviews, rulesLearned int
	_ = st.DB.QueryRow(ctx, "select count(*) from reviews").Scan(&reviews)
	_ = st.DB.QueryRow(ctx, "select count(*) from rules where scope <> 'global'").Scan(&rulesLearned)
	if reviews != 0 || rulesLearned != 0 {
		t.Fatalf("translate opened %d review(s) and saved %d rule(s): both are the test stage's", reviews, rulesLearned)
	}
	out := cfg.Path("out", "demo", "orders_core")
	draft, err := os.ReadFile(filepath.Join(out, "schema.draft.pg.sql"))
	if err != nil || !strings.Contains(string(draft), "DRAFT") || !strings.Contains(string(draft), "CREATE TABLE") {
		t.Fatalf("the draft schema: %v\n%s", err, draft)
	}
	if _, err := os.Stat(filepath.Join(out, "schema.pg.sql")); err == nil {
		t.Fatal("translate wrote schema.pg.sql, which apply reads: only test writes it")
	}
	var view stages.View
	b, _ := os.ReadFile(filepath.Join(out, "translate.json"))
	if err := json.Unmarshal(b, &view); err != nil || view.Stage != "translate" || len(view.Tables) == 0 || len(view.Objects) == 0 {
		t.Fatalf("translate.json: %v %+v", err, view)
	}
	for _, ob := range view.Objects {
		if ob.Status != stages.ObjDrafted && ob.Status != stages.ObjNeedsPerson {
			t.Fatalf("%s is %s after translate, want drafted", ob.Object, ob.Status)
		}
		if ob.TestResult != "" {
			t.Fatalf("%s has a test result after translate: %s", ob.Object, ob.TestResult)
		}
	}
	d, err := f.Migration(ctx, "demo/orders_core")
	if err != nil || d.WaitsFor != "link" || strings.Join(d.Pips, " ") != "done done done waiting todo skipped skipped" || d.Files["translate.json"] == "" {
		t.Fatalf("the database page: %v waits for %q, pips %v", err, d.WaitsFor, d.Pips)
	}
	if tst := f.TargetStatus(ctx, "acme"); tst.Linked || tst.WaitingLink != 3 {
		t.Fatalf("the board: %+v", tst)
	}

	// The person links Meko Cloud once: every database goes on by itself. The account is a free
	// one, 0.5 cores: the fleet's three databases share one cluster, so all of them are admitted.
	unlinkOnReady = false
	fake.SetCloud(true, true, 0.5)
	wait("a cluster for a database", func(map[string][2]string) bool {
		for _, c := range fake.Calls() {
			if c.Tool == "amp_cluster_create" {
				return true
			}
		}
		return false
	})
	tp, err := e.Pack(ctx, e.TargetsPackIn("acme", "demo"))
	if err != nil {
		t.Fatalf("the targets datapack: %v", err)
	}
	fp, _ := e.Pack(ctx, e.FleetPack("demo"))
	for _, c := range fake.Calls() {
		if c.Tool == "amp_cluster_create" && c.Args["datapack_id"] != tp.ID {
			t.Fatalf("a cluster was made in %v, want the targets datapack %s (the fleet's, on this computer, is %s)", c.Args["datapack_id"], tp.ID, fp.ID)
		}
	}
	// With no Postgres behind the fake, test fails where it connects. It failed as a linked stage
	// does: FAILED, with its error. All three got that far: none waited for cores.
	got := wait("test to stop for every database", all(func(s [2]string) bool { return s[0] == stages.Failed }))
	creates := 0
	for _, c := range fake.Calls() {
		if c.Tool == "amp_cluster_create" {
			creates++
			if c.Args["cpu"] != "250m" {
				t.Fatalf("the cluster was asked for with cpu %v, want 250m", c.Args["cpu"])
			}
		}
	}
	if creates != 1 || len(fakeClusters(fake)) != 1 {
		t.Fatalf("%d cluster create(s) and %d cluster(s) for a fleet of three, want one", creates, len(fakeClusters(fake)))
	}
	for _, db := range dbs {
		m, err := stages.LoadMigration(ctx, e, "demo/"+db)
		if err != nil || m.Target.Cluster != "mf-demo" || !m.Target.Provisioned() {
			t.Fatalf("%s's target: %+v %v (rows %v)", db, m.Target, err, got)
		}
	}
	if tst := f.TargetStatus(ctx, "acme"); tst.CoresUsed != 0.25 || tst.CoresMax != 0.5 {
		t.Fatalf("a fleet's cluster should hold 0.25 of the 0.5 cores: %+v", tst)
	}
	var failed string
	for _, db := range dbs {
		if got[db][0] == stages.Failed {
			failed = db
		}
	}
	// The link goes away while a stage runs: the database waits at that stage; it doesn't fail.
	unlinkOnReady = true
	if _, err := st.DB.Exec(ctx, "update migrations set target='{}', target_db=null where name=$1", failed); err != nil {
		t.Fatal(err)
	}
	for _, c := range fakeClusters(fake) {
		_, _ = fake.Call(ctx, "amp_cluster_delete", map[string]any{"datapack_id": tp.ID, "cluster_id": c, "conversation_id": "x"})
	}
	if _, err := f.Retry(ctx, "demo/"+failed); err != nil {
		t.Fatal(err)
	}
	got = wait("the retried database to wait for the link", func(m map[string][2]string) bool {
		return m[failed][0] == stages.Translated && strings.HasPrefix(m[failed][1], target.NotLinked)
	})
	if d, _ := f.Migration(ctx, "demo/"+failed); d.Pips[3] != "waiting" || d.LastError != "" {
		t.Fatalf("after the link went: pips %v, error %q", d.Pips, d.LastError)
	}
}

// fakeClusters are the ids of the clusters the fake holds, from the calls that made them.
func fakeClusters(f *meko.Fake) []string {
	var ids []string
	for _, c := range f.Calls() {
		if c.Tool == "amp_cluster_create" {
			if raw, err := f.Call(context.Background(), "amp_cluster_list", map[string]any{"datapack_id": c.Args["datapack_id"], "conversation_id": "x"}); err == nil {
				var list []struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(raw, &list)
				for _, x := range list {
					ids = append(ids, x.ID)
				}
			}
			break
		}
	}
	return ids
}

// A fleet's own policy sizes its endpoints, at admission as at test: a fleet that overrides
// target.cluster_cores to 0.5 needs 0.75 cores with its test branch, which a 0.5-core account
// doesn't have. It waits with that reason and no cluster is made. Admitted on the project's sizes
// (0.25 + 0.25), its 0.5 cluster would take every core and leave nothing to test on.
func TestAdmissionUsesTheFleetsOwnSizes(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	t.Setenv("MF_ALLOWED_CIDRS", "203.0.113.4/32")
	cfg, st, rdb := testdb.Open(t)
	fake, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	fake.SetCloud(true, true, 0.5)
	ts := &tasks.Store{St: st}
	e := mf.NewEnv(cfg, st, fake, &llm.Client{Backend: ts})
	e.Rules, e.Tasks, e.Poll = rdb, ts, 10*time.Millisecond
	e.Ready = func(context.Context, string, time.Duration) error { return nil }
	o := &orchestrator.Orchestrator{Env: e, Tasks: ts, LinkPoll: 20 * time.Millisecond}
	f := &factory.Factory{Env: e, Tasks: ts, Orch: o}
	if _, err := f.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateProject(ctx, "acme", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := stages.Submit(ctx, e, stages.SubmitReq{Project: "acme", Fleet: "big", Dir: "../../demo/fleet/inventory"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetPolicy(ctx, "fleet", "acme", "big", "target.cluster_cores", "0.5"); err != nil {
		t.Fatalf("set the fleet's cluster size: %v", err)
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go o.Run(rctx) //nolint:errcheck
	o.Wake()
	var status, why string
	for i := 0; i < 400; i++ {
		answer(ctx, t, ts)
		_ = st.DB.QueryRow(ctx, "select status, coalesce(waiting_for,'') from migrations where id='big/inventory'").Scan(&status, &why)
		if status == stages.Translated && why != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if status != stages.Translated || !strings.Contains(why, "a fleet needs 0.75") {
		t.Fatalf("the fleet should wait for 0.75 cores: status %s, waiting for %q", status, why)
	}
	// A few more cycles: it keeps waiting, and no cluster is asked for.
	time.Sleep(200 * time.Millisecond)
	for _, c := range fake.Calls() {
		if c.Tool == "amp_cluster_create" {
			t.Fatalf("a cluster was made (cpu %v) for a fleet that doesn't fit", c.Args["cpu"])
		}
	}
}
