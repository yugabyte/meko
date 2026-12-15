package factory

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/amp"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/meko"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/stages"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/testdb"
)

func targetFactory(t *testing.T) (*Factory, *meko.Fake) {
	t.Helper()
	t.Setenv("DB_MIGRATE_ALLOWED_CIDRS", "203.0.113.4/32")
	cfg, st, rdb := testdb.Open(t)
	f, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.SetCloud(true, true, 2)
	e := mf.NewEnv(cfg, st, f, nil)
	e.Rules = rdb
	e.Ready = func(context.Context, string, time.Duration) error { return nil }
	if _, _, err := e.CreateProject(context.Background(), "acme", ""); err != nil {
		t.Fatal(err)
	}
	return &Factory{Env: e}, f
}

// planned queues the inventory sample and puts it in its fleet's target cluster, as the test stage
// would.
func planned(t *testing.T, f *Factory, status string) string {
	t.Helper()
	return plannedIn(t, f, "inventory", mf.ClusterName("demo"), status)
}

// plannedIn queues a sample database of fleet demo and records it in the cluster called cluster
// (made the first time).
func plannedIn(t *testing.T, f *Factory, sample, cluster, status string) string {
	t.Helper()
	ctx := context.Background()
	m, err := stages.Submit(ctx, f.Env, stages.SubmitReq{Fleet: "demo", Dir: "../../demo/fleet/" + sample})
	if err != nil {
		t.Fatal(err)
	}
	tp, _, err := f.Env.EnsureTargets(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Env.ProvisionTarget(ctx, &m.Target, tp.ID, cluster, 0.25, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m.Target)
	if _, err := f.Env.Store.DB.Exec(ctx, "update migrations set target=$2, target_db=$4, status=$3 where id=$1", m.ID, string(b), status, "db_migrate_demo_"+sample); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func TestTargetStatus(t *testing.T) {
	ctx := context.Background()
	f, fake := targetFactory(t)
	fake.SetCloud(false, true, 2)
	f.Env.ForgetLink()
	if st := f.TargetStatus(ctx, ""); st.Ready || st.Linked || !st.NeedsLink || st.Problem != amp.NotLinked {
		t.Fatalf("unlinked: %+v", st)
	}
	f2, _ := targetFactory(t)
	planned(t, f2, stages.Tested)
	if st := f2.TargetStatus(ctx, ""); !st.Ready || !st.Linked || st.NeedsLink || st.CoresUsed != 0.25 || st.CoresMax != 2 || !st.Capped {
		t.Fatalf("linked with one cluster: %+v", st)
	}
}

// The board counts what waits for the link and what waits for cores apart, and, once Meko is
// linked, names the project's datapacks still on this computer when Meko can move them.
func TestTargetStatusWaitsAndLocalPacks(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DB_MIGRATE_ALLOWED_CIDRS", "203.0.113.4/32")
	cfg, st, rdb := testdb.Open(t)
	fake, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	fake.SetCloud(false, true, 2)
	e := mf.NewEnv(cfg, st, fake, nil)
	e.Rules = rdb
	if _, _, err := e.CreateProject(ctx, "acme", ""); err != nil {
		t.Fatal(err)
	}
	f := &Factory{Env: e}
	var ids []string
	for _, db := range []string{"inventory", "hr_lite"} {
		m, err := stages.Submit(ctx, e, stages.SubmitReq{Fleet: "demo", Dir: "../../demo/fleet/" + db})
		if err != nil {
			t.Fatalf("submit on an unlinked Meko: %v", err)
		}
		ids = append(ids, m.ID)
	}
	e.SetWaiting(ctx, ids[0], amp.NotLinked)
	e.SetWaiting(ctx, ids[1], "waiting for Postgres cores: 2 of 2 in use in the Meko Cloud account")
	if _, err := e.Store.DB.Exec(ctx, "update migrations set status=$1", stages.Translated); err != nil {
		t.Fatal(err)
	}
	got := f.TargetStatus(ctx, "acme")
	if got.Linked || got.WaitingLink != 1 || got.Waiting != 1 || len(got.LocalPacks) != 0 {
		t.Fatalf("unlinked: %+v", got)
	}
	ms, _ := f.Migrations(ctx, "acme", "")
	for _, m := range ms {
		want := map[string]string{ids[0]: "link", ids[1]: "cores"}[m.ID]
		if m.WaitsFor != want || m.Pips[3] != "waiting" || m.Pips[2] != "done" {
			t.Fatalf("%s waits for %q (want %q), pips %v", m.ID, m.WaitsFor, want, m.Pips)
		}
	}

	fake.SetCloud(true, true, 2)
	e.ForgetLink()
	got = f.TargetStatus(ctx, "acme")
	// The project's policy, context-gaps and fleet datapacks were made before the link.
	if !got.Linked || !got.Ready || len(got.LocalPacks) != 3 {
		t.Fatalf("linked: %+v", got)
	}
	for _, p := range got.LocalPacks {
		fake.SyncToCloud(p.ID)
	}
	e.ForgetLink()
	if got = f.TargetStatus(ctx, "acme"); len(got.LocalPacks) != 0 {
		t.Fatalf("after the move: %+v", got.LocalPacks)
	}
}

func TestPips(t *testing.T) {
	for _, c := range []struct {
		status, detail, waiting, origin string
		want                            string
	}{
		{"SUBMITTED", "", "", "live", "todo todo todo todo todo todo todo"},
		{"TRANSLATING", "translate running", "", "live", "done done running todo todo todo todo"},
		{"WAITING", "translate done", "", "live", "done done waiting todo todo todo todo"},
		{"TRANSLATED", "translate done", "", "live", "done done done todo todo todo todo"},
		{"TRANSLATED", "translate done", amp.NotLinked, "live", "done done done waiting todo todo todo"},
		{"TESTING", "test running", "", "live", "done done done running todo todo todo"},
		{"WAITING", "test done", "", "live", "done done done waiting todo todo todo"},
		{"NEEDS_REVIEW", "test done", "", "live", "done done done waiting todo todo todo"},
		{"FAILED", "test failed", "", "live", "done done done failed todo todo todo"},
		{"TESTED", "test done", "", "live", "done done done done todo todo todo"},
		{"TESTED", "apply waiting", amp.NotLinked, "live", "done done done done waiting todo todo"},
		{"APPLIED", "apply done", "", "live", "done done done done done todo todo"},
		{"VERIFIED", "verify done", "", "live", "done done done done done done done"},
		// Read from schema files: migrate and verify never run, from the start.
		{"SUBMITTED", "", "", "export", "todo todo todo todo todo skipped skipped"},
		{"TRANSLATED", "translate done", amp.NotLinked, "export", "done done done waiting todo skipped skipped"},
		{"APPLYING", "apply running", "", "export", "done done done done running skipped skipped"},
		{"APPLIED", "apply done", "", "export", "done done done done done skipped skipped"},
	} {
		if got := strings.Join(pips(c.status, c.detail, c.waiting, c.origin), " "); got != c.want {
			t.Errorf("pips(%s, %q, waiting %v, %s) = %s, want %s", c.status, c.detail, c.waiting != "", c.origin, got, c.want)
		}
	}
}

func TestFinished(t *testing.T) {
	for _, c := range []struct {
		status, origin string
		want           bool
	}{
		{stages.Verified, "live", true},
		{stages.Applied, "live", false},
		{stages.Applied, "export", true},
		{stages.Tested, "export", false},
		{stages.Failed, "export", false},
	} {
		if got := Finished(c.status, c.origin); got != c.want {
			t.Errorf("Finished(%s, %s) = %v, want %v", c.status, c.origin, got, c.want)
		}
	}
}

func TestConnectionIsAPersonsOnly(t *testing.T) {
	f, _ := targetFactory(t)
	id := planned(t, f, stages.Verified)
	agent := mf.WithActor(context.Background(), "agent:claude-code")
	var po ErrPersonOnly
	if _, err := f.Connection(agent, id); !errors.As(err, &po) {
		t.Fatalf("an agent got the connection: %v", err)
	}
	c, err := f.Connection(mf.WithActor(context.Background(), "person:alice"), id)
	if err != nil || c.Database != "db_migrate_demo_inventory" || c.Password == "" || c.User != "admin" {
		t.Fatalf("connection %+v %v", c, err)
	}
	// Listings name the cluster and its address, never the password.
	ms, _ := f.Migrations(context.Background(), "", "")
	b, _ := json.Marshal(ms)
	if strings.Contains(string(b), c.Password) || ms[0].Target == nil || ms[0].Target.Cluster != "db-migrate-demo" || ms[0].Target.Cores != 0.25 {
		t.Fatalf("listing: %s", b)
	}
}

// Deleting a fleet's cluster is one action for the whole fleet: every database in the cluster goes,
// the cores come back, and each migration is marked. One that wasn't finished goes back to
// translated; a finished one keeps its status.
func TestDeleteCluster(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	f, _ := targetFactory(t)
	tested := plannedIn(t, f, "inventory", "db-migrate-demo", stages.Tested)
	verified := plannedIn(t, f, "billing", "db-migrate-demo", stages.Verified)
	// Read from schema files and applied: finished there.
	applied := plannedIn(t, f, "hr_lite", "db-migrate-demo", stages.Applied)
	// A database tested before clusters were per fleet has a cluster of its own.
	old := plannedIn(t, f, "shipping", "db-migrate-demo-shipping", stages.Migrated)
	if st := f.TargetStatus(ctx, ""); st.CoresUsed != 0.5 {
		t.Fatalf("two clusters should hold 0.5 cores: %+v", st)
	}
	// The fleet's view names its clusters and the databases in each.
	fleets, err := f.Fleets(ctx, "")
	if err != nil || len(fleets) != 1 || len(fleets[0].Clusters) != 2 {
		t.Fatalf("fleets %+v %v", fleets, err)
	}
	for _, c := range fleets[0].Clusters {
		if want := map[string]int{"db-migrate-demo": 3, "db-migrate-demo-shipping": 1}[c.Name]; len(c.Databases) != want || c.Cores != 0.25 {
			t.Fatalf("cluster %+v, want %d databases", c, want)
		}
	}

	if _, err := f.DeleteCluster(mf.WithActor(ctx, "agent:claude-code"), "demo"); err == nil {
		t.Fatal("an agent deleted a target cluster")
	}
	if _, err := f.DeleteCluster(ctx, "nosuch"); err == nil || !strings.Contains(err.Error(), "no target cluster") {
		t.Fatalf("a fleet without a cluster: %v", err)
	}
	msg, err := f.DeleteCluster(ctx, "demo")
	if err != nil || msg != "Deleted target cluster db-migrate-demo, db-migrate-demo-shipping of fleet demo, with 4 database(s)" {
		t.Fatalf("%q %v", msg, err)
	}
	for id, want := range map[string]string{tested: stages.Translated, old: stages.Translated, verified: stages.Verified, applied: stages.Applied} {
		m, _ := stages.LoadMigration(ctx, f.Env, id)
		if !m.Target.Deleted || m.Target.Provisioned() || m.TargetDB != "" || m.Status != want {
			t.Fatalf("%s after delete: status %s (want %s) target %+v db %q", id, m.Status, want, m.Target, m.TargetDB)
		}
		if _, err := f.Connection(ctx, id); err == nil {
			t.Fatalf("connection of %s, whose cluster is deleted", id)
		}
	}
	if st := f.TargetStatus(ctx, ""); st.CoresUsed != 0 {
		t.Fatalf("cores not freed: %+v", st)
	}
	// The fleet's stages may start again: the hold on them ends with the delete.
	if f.Env.Deleting("demo") {
		t.Fatal("the fleet is still marked as being deleted")
	}
	// One cluster, one delete call each: the fleet's three databases didn't ask three times.
	deletes := 0
	for _, c := range f.Env.Meko.(*meko.Fake).Calls() {
		if c.Tool == "amp_cluster_delete" {
			deletes++
		}
	}
	if deletes != 2 {
		t.Fatalf("%d cluster deletes, want 2", deletes)
	}
	if fleets, _ := f.Fleets(ctx, ""); len(fleets[0].Clusters) != 0 {
		t.Fatalf("clusters still listed: %+v", fleets[0].Clusters)
	}
	if _, err := f.DeleteCluster(ctx, "demo"); err == nil || !strings.Contains(err.Error(), "no target cluster") {
		t.Fatalf("second delete: %v", err)
	}
}

// Deleting a project (or a reset) deletes a fleet's shared cluster once.
func TestDeleteTargetsOncePerCluster(t *testing.T) {
	ctx := mf.WithActor(context.Background(), "person:alice")
	f, fake := targetFactory(t)
	plannedIn(t, f, "inventory", "db-migrate-demo", stages.Tested)
	plannedIn(t, f, "billing", "db-migrate-demo", stages.Verified)
	var out strings.Builder
	if err := f.deleteTargets(ctx, "", &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), "deleted target cluster db-migrate-demo"); got != 1 {
		t.Fatalf("output %q", out.String())
	}
	deletes := 0
	for _, c := range fake.Calls() {
		if c.Tool == "amp_cluster_delete" {
			deletes++
		}
	}
	if deletes != 1 {
		t.Fatalf("%d cluster deletes, want 1", deletes)
	}
	if st := f.TargetStatus(ctx, ""); st.CoresUsed != 0 {
		t.Fatalf("cores not freed: %+v", st)
	}
}
