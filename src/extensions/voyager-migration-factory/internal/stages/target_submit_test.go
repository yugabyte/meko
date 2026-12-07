package stages

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/amp"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/meko"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/mf"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/runctx"
	"github.com/yugabyte/meko/src/extensions/voyager-migration-factory/internal/testdb"
)

func targetEnv(t *testing.T) (*mf.Env, *meko.Fake) {
	t.Helper()
	t.Setenv("MF_ALLOWED_CIDRS", "203.0.113.4/32")
	cfg, st, rdb := testdb.Open(t)
	f, err := meko.NewFake(filepath.Join(cfg.Home, "meko-fake.json"))
	if err != nil {
		t.Fatal(err)
	}
	f.SetCloud(true, true, 2)
	e := mf.NewEnv(cfg, st, f, nil)
	e.Rules = rdb
	e.Ready = func(context.Context, string, time.Duration) error { return nil }
	e.Poll = 10 * time.Millisecond
	if _, _, err := e.CreateProject(context.Background(), "acme", ""); err != nil {
		t.Fatal(err)
	}
	return e, f
}

const sample = "../../demo/fleet/inventory"

// Submit takes no target and needs no link to Meko Cloud: it records the factory's own target and
// queues the database on a Meko that isn't linked, or whose Meko Cloud has no Postgres. Nothing is
// made in Meko Cloud at submit.
func TestSubmitNeedsNoMekoCloud(t *testing.T) {
	ctx := context.Background()
	e, f := targetEnv(t)
	queued := func() (n int) {
		_ = e.Store.DB.QueryRow(ctx, "select count(*) from migrations").Scan(&n)
		return n
	}

	f.SetCloud(false, true, 2)
	m, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample})
	if err != nil {
		t.Fatalf("unlinked: %v", err)
	}
	f.SetCloud(true, false, 2)
	if _, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: "../../demo/fleet/hr_lite"}); err != nil {
		t.Fatalf("no AMP: %v", err)
	}
	if queued() != 2 {
		t.Fatalf("queued %d migration(s), want 2", queued())
	}
	got, err := LoadMigration(ctx, e, m.ID)
	if err != nil || got.Target.Kind != amp.Kind || got.Target.Provisioned() {
		t.Fatalf("stored target %+v %v", got.Target, err)
	}
	for _, c := range f.Calls() {
		if strings.HasPrefix(c.Tool, "amp_") {
			t.Fatalf("submit called %s", c.Tool)
		}
	}
}

// Test's provisioning puts the cluster in the fleet's targets datapack, which it makes, and records
// it on the migration. The fleet's own datapack, made before the link, is on this computer, where
// Meko Cloud would make no cluster.
func TestProvisionTargetInTargetsDatapack(t *testing.T) {
	ctx := context.Background()
	e, f := targetEnv(t)
	writePolicy(t, e)
	f.SetCloud(false, true, 2)
	m, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample})
	if err != nil {
		t.Fatal(err)
	}
	if err := provisionTarget(ctx, e, m); err == nil || !strings.Contains(err.Error(), "isn't linked to Meko Cloud") {
		t.Fatalf("provision on an unlinked Meko: %v", err)
	}
	f.SetCloud(true, true, 2)
	e.ForgetLink()
	if err := provisionTarget(ctx, e, m); err != nil {
		t.Fatal(err)
	}
	fp, _ := e.Pack(ctx, e.FleetPack("demo"))
	tp, err := e.Pack(ctx, e.TargetsPackIn("acme", "demo"))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := LoadMigration(ctx, e, m.ID)
	if !got.Target.Provisioned() || got.Target.Space != tp.ID || got.Target.Cluster != "mf-demo" || got.Target.Cores != 0.25 {
		t.Fatalf("stored target %+v (targets datapack %s)", got.Target, tp.ID)
	}
	var where string
	for _, c := range f.Calls() {
		if c.Tool == "amp_cluster_create" {
			where, _ = c.Args["datapack_id"].(string)
		}
	}
	if where != tp.ID || where == fp.ID {
		t.Fatalf("cluster created in %q, want the targets datapack %q (the fleet's is %q)", where, tp.ID, fp.ID)
	}
	// A second database of the fleet lands in the same cluster: none is made for it.
	m2, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: "../../demo/fleet/billing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := provisionTarget(ctx, e, m2); err != nil {
		t.Fatal(err)
	}
	creates := 0
	for _, c := range f.Calls() {
		if c.Tool == "amp_cluster_create" {
			creates++
			if c.Args["cpu"] != "250m" {
				t.Fatalf("cluster asked for with cpu %v, want 250m", c.Args["cpu"])
			}
		}
	}
	if got2, _ := LoadMigration(ctx, e, m2.ID); creates != 1 || got2.Target.ClusterID != got.Target.ClusterID {
		t.Fatalf("%d cluster(s) made for two databases of one fleet; targets %+v and %+v", creates, got.Target, got2.Target)
	}
	if b, _ := e.TargetBudget(ctx); b.Used != 0.25 {
		t.Fatalf("a fleet's cluster should hold 0.25 cores: %+v", b)
	}
}

// Policy sizes the cluster: target.cluster_cores is what the factory asks Meko Cloud for.
func TestProvisionTargetSizeFromPolicy(t *testing.T) {
	ctx := mf.WithProject(context.Background(), "acme")
	e, f := targetEnv(t)
	pol, err := e.Pack(ctx, e.PolicyPack("acme"))
	if err != nil {
		t.Fatal(err)
	}
	rc := runctx.Default()
	rc.Version, rc.Target.ClusterCores = 1, 1
	if _, _, err := e.WritePointer(ctx, pol, "", meko.Marker{Kind: "run_context", Attrs: map[string]string{"v": "1", "scope": "org"}, Summary: "run context v1"}, "run_context.json", rc); err != nil {
		t.Fatal(err)
	}
	m, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample})
	if err != nil {
		t.Fatal(err)
	}
	if err := provisionTarget(ctx, e, m); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Calls() {
		if c.Tool == "amp_cluster_create" && c.Args["cpu"] != "1000m" {
			t.Fatalf("cluster asked for with cpu %v, want 1000m", c.Args["cpu"])
		}
	}
	if b, _ := e.TargetBudget(ctx); b.Used != 1 {
		t.Fatalf("budget %+v", b)
	}
}

// Two databases of a fleet whose names come to the same database name get different databases:
// the second one's carries its hash, and so do its scratch databases. Neither can drop the other's.
func TestDatabaseNamesAreUniqueInAFleet(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	add := func(name, db string) *Migration {
		m := &Migration{ID: "demo/" + name, Fleet: "demo", Name: name}
		if _, err := e.Store.DB.Exec(ctx, `insert into migrations(id, fleet, name, path, status, target_db) values($1,'demo',$2,'','TRANSLATED',nullif($3,''))`, m.ID, name, db); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b := add("sales-eu", ""), add("sales_eu", "")
	if TargetDBName(a) != TargetDBName(b) {
		t.Fatalf("the two names should clash: %s %s", TargetDBName(a), TargetDBName(b))
	}
	first, err := freeTargetDB(ctx, e, a)
	if err != nil || first != "mf_demo_sales_eu" {
		t.Fatalf("first %q %v", first, err)
	}
	_, _ = e.Store.DB.Exec(ctx, "update migrations set target_db=$2 where id=$1", a.ID, first)
	a.TargetDB = first
	second, err := freeTargetDB(ctx, e, b)
	if err != nil || second == first || second != "mf_demo_sales_eu_"+idHash(b.ID) {
		t.Fatalf("second %q %v", second, err)
	}
	b.TargetDB = second
	// Asked again (a retry), each keeps its own name.
	if again, _ := freeTargetDB(ctx, e, a); again != first {
		t.Fatalf("the first one's name changed to %q", again)
	}
	for _, kind := range []string{"scratch", "gate", "ddl"} {
		if x, y := scratchDBName(kind, a), scratchDBName(kind, b); x == y || x != kind+"_demo_sales_eu" {
			t.Fatalf("%s databases %q and %q", kind, x, y)
		}
	}
	// Long names stay within Postgres's limit and stay apart.
	long := strings.Repeat("x", 80)
	l1, l2 := add(long+"1", ""), add(long+"2", "")
	n1, _ := freeTargetDB(ctx, e, l1)
	_, _ = e.Store.DB.Exec(ctx, "update migrations set target_db=$2 where id=$1", l1.ID, n1)
	n2, _ := freeTargetDB(ctx, e, l2)
	l1.TargetDB, l2.TargetDB = n1, n2
	if n1 == n2 || len(n1) > 63 || len(n2) > 63 {
		t.Fatalf("long names %q %q", n1, n2)
	}
	if x, y := scratchDBName("scratch", l1), scratchDBName("scratch", l2); x == y || len(x) > 63 || len(y) > 63 {
		t.Fatalf("long scratch names %q %q", x, y)
	}
}

// A database submitted again keeps the cluster it is in and gets a new, empty database: with the
// cluster forgotten it would stay in Meko Cloud holding cores nothing in the factory could name,
// wait for or delete. One whose cluster was deleted starts without one.
func TestResubmitKeepsTheCluster(t *testing.T) {
	ctx := context.Background()
	e, _ := targetEnv(t)
	writePolicy(t, e)
	m, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample})
	if err != nil {
		t.Fatal(err)
	}
	if err := provisionTarget(ctx, e, m); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.DB.Exec(ctx, "update migrations set target_db='mf_demo_inventory', status=$2 where id=$1", m.ID, Verified); err != nil {
		t.Fatal(err)
	}
	again, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := LoadMigration(ctx, e, m.ID)
	if !again.Target.Provisioned() || !got.Target.Provisioned() || got.Target.ClusterID != m.Target.ClusterID || got.TargetDB != "" || got.Status != Submitted {
		t.Fatalf("after a resubmission: status %s target %+v db %q", got.Status, got.Target, got.TargetDB)
	}
	// The fleet still has its cluster as far as admission goes: no cores are asked for.
	if ok, reason := e.AdmitCluster(ctx, m.ID, "demo", got.Target, mf.Sizes{Cluster: 0.25, Branch: 0.25}); !ok {
		t.Fatalf("admission after a resubmission: %s", reason)
	}
	// Deleted, then submitted again: no cluster on record, and test makes one.
	if err := e.DeleteTarget(ctx, &got.Target); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.DB.Exec(ctx, "update migrations set target=$2 where id=$1", m.ID, string(mustJSON(got.Target))); err != nil {
		t.Fatal(err)
	}
	if _, err := Submit(ctx, e, SubmitReq{Fleet: "demo", Dir: sample}); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadMigration(ctx, e, m.ID); got.Target.Provisioned() || got.Target.Deleted || got.Target.Kind != amp.Kind {
		t.Fatalf("resubmitted after its cluster was deleted: %+v", got.Target)
	}
}
